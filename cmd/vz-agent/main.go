// vz-agent is a guest agent daemon for VMs managed by cove.
// It runs inside the guest (macOS or Linux) and exposes a connect-go API over vsock.
//
// Two modes:
//   - daemon (default, port 1024): runs as root LaunchDaemon, system ops
//   - agent (port 1025): runs as logged-in user LaunchAgent, inherits TCC/FDA
//
// Platform-specific listeners and system info live in OS-specific files.
package main

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/tmc/cove/internal/winclipboard"
)

// relaySpecs collects -relay flags (vsockPort:tcpAddr).
type relaySpecs []string

func (r *relaySpecs) String() string { return strings.Join(*r, ", ") }
func (r *relaySpecs) Set(v string) error {
	*r = append(*r, v)
	return nil
}

const (
	daemonPort = 1024
	agentPort  = 1025
)

func main() {
	mode := flag.String("mode", "", "run mode: daemon (root, port 1024) or agent (user, port 1025)")
	port := flag.Int("port", 0, "vsock port to listen on (overrides mode default)")
	tcpListen := flag.String("tcp-listen", os.Getenv("VZ_AGENT_TCP_LISTEN"), "TCP address to listen on (windows default :port)")
	authTokenFile := flag.String("auth-token-file", os.Getenv("VZ_AGENT_AUTH_TOKEN_FILE"), "path to file containing Bearer auth token for TCP listeners")
	tlsCertFile := flag.String("tls-cert-file", os.Getenv("VZ_AGENT_TLS_CERT_FILE"), "path to PEM TLS certificate for TCP listeners")
	tlsKeyFile := flag.String("tls-key-file", os.Getenv("VZ_AGENT_TLS_KEY_FILE"), "path to PEM TLS private key for TCP listeners")
	copyPublishCapable := flag.Bool("copy-publish-capable", false, "report atomic copy publication support and exit")
	copyPublish := flag.String("copy-publish", "", "publish a staged copy and exit")
	copyDestination := flag.String("copy-destination", "", "destination for copy-publish")
	copyOverwrite := flag.Bool("copy-overwrite", false, "replace the destination of copy-publish")
	showVersion := flag.Bool("version", false, "print version information")
	clipboardGet := flag.Bool("clipboard-get", false, "print the user clipboard as UTF-8 text and exit")
	clipboardSetBase64 := flag.String("clipboard-set-base64", "", "set the user clipboard from base64 UTF-8 text and exit")
	runService := flag.Bool("service", false, "run as a Windows SCM SYSTEM service (daemon mode only)")
	installService := flag.Bool("install-service", false, "install vz-agent as a Windows SCM SYSTEM service and exit")
	uninstallService := flag.Bool("uninstall-service", false, "uninstall the vz-agent Windows SCM SYSTEM service and exit")
	serviceName := flag.String("service-name", defaultWindowsServiceName, "Windows service name")
	serviceDataDir := flag.String("service-data-dir", "", "data directory for service runtime/cleanup files")
	purgeServiceData := flag.Bool("purge-service-data", false, "remove protected token files during --uninstall-service")
	var relays relaySpecs
	flag.Var(&relays, "relay", "TCP relay: vsockPort:tcpAddr (e.g. 2222:localhost:22)")
	var udpRelays relaySpecs
	flag.Var(&udpRelays, "udp-relay", "UDP relay: vsockPort:udpAddr (e.g. 5353:localhost:53)")
	var reverseRelays relaySpecs
	flag.Var(&reverseRelays, "reverse-relay", "reverse TCP relay: tcpPort:vsockPort (e.g. 8080:22080)")
	var udpReverseRelays relaySpecs
	flag.Var(&udpReverseRelays, "udp-reverse-relay", "reverse UDP relay: udpPort:vsockPort (e.g. 5353:25353)")
	flag.Parse()

	if *copyPublishCapable {
		fmt.Println("true")
		return
	}
	if *copyPublish != "" {
		if err := publishAgentCopy(*copyPublish, *copyDestination, *copyOverwrite); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *showVersion {
		fmt.Println(agentVersionInfo())
		return
	}
	if *clipboardGet {
		text, err := winclipboard.Text()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Print(text)
		return
	}
	clipboardSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "clipboard-set-base64" {
			clipboardSet = true
		}
	})
	if clipboardSet {
		data, err := base64.StdEncoding.DecodeString(*clipboardSetBase64)
		if err != nil {
			fmt.Fprintf(os.Stderr, "decode clipboard text: %v\n", err)
			os.Exit(1)
		}
		if err := winclipboard.SetText(string(data)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	// Auto-detect mode from launchd label if not specified.
	if *mode == "" {
		*mode = detectMode()
	}

	// Resolve port from mode if not explicitly set.
	if *port == 0 {
		switch *mode {
		case "agent":
			*port = agentPort
		default:
			*port = daemonPort
		}
	}

	if *installService {
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintf(os.Stderr, "resolve executable: %v\n", err)
			os.Exit(1)
		}
		if err := installWindowsService(ServiceInstallConfig{
			ServiceName: *serviceName,
			Mode:        *mode,
			BinaryPath:  exe,
			TokenFile:   *authTokenFile,
			TLSCertFile: *tlsCertFile,
			TLSKeyFile:  *tlsKeyFile,
			TCPListen:   *tcpListen,
			Port:        *port,
		}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if *uninstallService {
		if err := validateModeServiceSeparation(*mode, true); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := uninstallWindowsService(*serviceName, *serviceDataDir, *purgeServiceData); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	inService, _ := isWindowsServiceProcess()
	asService := *runService || inService
	if err := validateModeServiceSeparation(*mode, asService); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	component := "vz-agent"
	if *mode == "agent" {
		component = "vz-agent[user]"
	}
	logger := slog.New(slog.NewTextHandler(os.Stderr, nil)).With(slog.String("component", component))
	slog.SetDefault(logger)

	slog.Info("starting",
		slog.String("version", agentVersionInfo()),
		slog.String("mode", *mode),
		slog.Int("port", *port),
		slog.Bool("service", asService),
	)

	authToken, err := resolveAgentAuthToken(*tcpListen, *authTokenFile)
	if err != nil {
		slog.Error("auth", slog.Any("err", err))
		os.Exit(1)
	}

	tlsCfg, err := resolveAgentTLSConfig(*tcpListen, *tlsCertFile, *tlsKeyFile)
	if err != nil {
		slog.Error("tls", slog.Any("err", err))
		os.Exit(1)
	}

	httpHandler, err := newAgentHTTPHandlerWithTLS(*mode, *tcpListen, authToken, tlsCfg != nil)
	if err != nil {
		slog.Error("handler", slog.Any("err", err))
		os.Exit(1)
	}

	lis, err := listenAgent(uint32(*port), *tcpListen)
	if err != nil {
		slog.Error("listen", slog.Any("err", err))
		os.Exit(1)
	}
	defer lis.Close()

	srv := &http.Server{Handler: httpHandler, TLSConfig: tlsCfg}
	if tlsCfg != nil {
		lis = tls.NewListener(lis, tlsCfg)
	}
	tracker := newLifecycleTracker(nil)

	runServer := func(ctx context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		srv.BaseContext = func(net.Listener) context.Context { return ctx }
		stopped := make(chan struct{})
		defer func() { cancel(); <-stopped }()
		go func() {
			defer close(stopped)
			<-ctx.Done()
			slog.Info("shutting down")
			drain, stop := context.WithTimeout(context.Background(), 10*time.Second)
			defer stop()
			if err := srv.Shutdown(drain); err != nil {
				slog.Warn("agent drain failed", slog.Any("err", err))
				srv.Close()
			}
		}()

		startConfiguredRelays(ctx, *mode, relays, udpRelays, reverseRelays, udpReverseRelays)

		slog.Info("listening",
			slog.Int("port", *port),
			slog.String("addr", lis.Addr().String()),
			slog.String("network", lis.Addr().Network()),
		)
		if err := srv.Serve(lis); err != nil && err != http.ErrServerClosed {
			return err
		}
		return nil
	}

	if asService {
		if err := runAsWindowsService(*serviceName, tracker, runServer); err != nil {
			slog.Error("service", slog.Any("err", err))
			os.Exit(1)
		}
		return
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	tracker.MarkRunning()
	if err := runServer(ctx); err != nil {
		slog.Error("serve", slog.Any("err", err))
		os.Exit(1)
	}
	tracker.MarkStopped()
}

func startConfiguredRelays(ctx context.Context, mode string, relays, udpRelays, reverseRelays, udpReverseRelays []string) {
	// iTerm2 relay only runs in agent mode (needs user session for iTerm2).
	if mode == "agent" {
		go startITerm2Relay(ctx)
	}
	for _, spec := range relays {
		vport, addr, err := parseRelaySpec(spec)
		if err != nil {
			slog.Error("invalid relay spec", slog.String("spec", spec), slog.Any("err", err))
			continue
		}
		if _, err := StartTCPRelay(ctx, vport, addr); err != nil {
			slog.Error("start relay", slog.String("spec", spec), slog.Any("err", err))
		}
	}
	for _, spec := range udpRelays {
		vport, addr, err := parseRelaySpec(spec)
		if err != nil {
			slog.Error("invalid udp relay spec", slog.String("spec", spec), slog.Any("err", err))
			continue
		}
		if _, err := StartUDPRelay(ctx, vport, addr); err != nil {
			slog.Error("start udp relay", slog.String("spec", spec), slog.Any("err", err))
		}
	}
	for _, spec := range reverseRelays {
		tcpPort, vport, err := parseReverseRelaySpec(spec)
		if err != nil {
			slog.Error("invalid reverse relay spec", slog.String("spec", spec), slog.Any("err", err))
			continue
		}
		if _, err := StartReverseTCPRelay(ctx, tcpPort, vport); err != nil {
			slog.Error("start reverse relay", slog.String("spec", spec), slog.Any("err", err))
		}
	}
	for _, spec := range udpReverseRelays {
		udpPort, vport, err := parseReverseRelaySpec(spec)
		if err != nil {
			slog.Error("invalid udp reverse relay spec", slog.String("spec", spec), slog.Any("err", err))
			continue
		}
		if _, err := StartReverseUDPRelay(ctx, udpPort, vport); err != nil {
			slog.Error("start udp reverse relay", slog.String("spec", spec), slog.Any("err", err))
		}
	}
}

func parseReverseRelaySpec(spec string) (int, uint32, error) {
	idx := strings.IndexByte(spec, ':')
	if idx < 0 {
		return 0, 0, fmt.Errorf("expected tcpPort:vsockPort")
	}
	tcpStr := spec[:idx]
	vportStr := spec[idx+1:]
	tcpPort, err := strconv.ParseUint(tcpStr, 10, 16)
	if err != nil || tcpPort == 0 {
		return 0, 0, fmt.Errorf("invalid tcp port %q", tcpStr)
	}
	vport, err := strconv.ParseUint(vportStr, 10, 32)
	if err != nil || vport == 0 {
		return 0, 0, fmt.Errorf("invalid vsock port %q", vportStr)
	}
	return int(tcpPort), uint32(vport), nil
}

// detectMode infers the mode from the XPC_SERVICE_NAME environment variable
// set by launchd, or falls back to "daemon".
func detectMode() string {
	label := os.Getenv("XPC_SERVICE_NAME")
	if strings.HasSuffix(label, "-user") || strings.Contains(label, ".user.") {
		return "agent"
	}
	return "daemon"
}

// parseRelaySpec parses "vsockPort:host:port" or "vsockPort:port" into
// a vsock port number and TCP address string.
func parseRelaySpec(spec string) (uint32, string, error) {
	// Split on first colon only to get vsockPort and tcpAddr.
	idx := strings.IndexByte(spec, ':')
	if idx < 0 {
		return 0, "", fmt.Errorf("expected vsockPort:tcpAddr")
	}
	vportStr := spec[:idx]
	addr := spec[idx+1:]

	vport, err := strconv.ParseUint(vportStr, 10, 32)
	if err != nil {
		return 0, "", fmt.Errorf("invalid vsock port %q: %w", vportStr, err)
	}

	// If addr is just a port number, prefix with localhost.
	if _, err := strconv.ParseUint(addr, 10, 16); err == nil {
		addr = "localhost:" + addr
	}

	return uint32(vport), addr, nil
}
