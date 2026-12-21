package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	agentstate "github.com/tmc/cove/internal/agent"
	"github.com/tmc/cove/internal/vmconfig"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

const (
	windowsVZAgentDialTimeout = 5 * time.Second
	windowsVZMinTokenLen      = 32
)

func windowsVZCTLVM(vmDir string) bool {
	if strings.TrimSpace(vmDir) == "" {
		return false
	}
	if vmconfig.DetectOSType(vmDir) != "Windows" {
		return false
	}
	if windowsQEMUCTLVM(vmDir) {
		return false
	}
	_, err := os.Stat(filepath.Join(vmDir, "windows-disk.img"))
	return err == nil
}

func windowsVZAgentRoleForPort(port uint32) (string, error) {
	switch port {
	case agentstate.DaemonPort:
		return "daemon", nil
	case agentstate.UserPort:
		return "user", nil
	default:
		return "", fmt.Errorf("unsupported windows vz agent port %d", port)
	}
}

func windowsVZAgentPort(role string) int {
	envName := "COVE_WINDOWS_VZ_AGENT_PORT"
	def := int(agentstate.DaemonPort)
	if role == "user" {
		envName = "COVE_WINDOWS_VZ_USER_AGENT_PORT"
		def = int(agentstate.UserPort)
	}
	if raw := strings.TrimSpace(os.Getenv(envName)); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p > 0 && p <= 65535 {
			return p
		}
	}
	return def
}

func windowsVZAgentTokenPath(vmDir, role string) string {
	return filepath.Join(vmDir, fmt.Sprintf("agent-%s.token", role))
}

func windowsVZAgentCertPath(vmDir, role string) string {
	return filepath.Join(vmDir, "tls", fmt.Sprintf("agent-%s.crt", role))
}

func loadWindowsVZAgentToken(vmDir, role string) (string, error) {
	path := windowsVZAgentTokenPath(vmDir, role)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read windows %s agent token %s: %w", role, path, err)
	}
	token := strings.TrimSpace(string(data))
	if len(token) < windowsVZMinTokenLen {
		return "", fmt.Errorf("windows %s agent token in %s must be at least %d characters", role, path, windowsVZMinTokenLen)
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= 0x20 || token[i] >= 0x7f {
			return "", fmt.Errorf("windows %s agent token in %s contains whitespace or non-ASCII characters", role, path)
		}
	}
	return token, nil
}

func loadWindowsVZAgentCertPin(vmDir, role string) (string, error) {
	path := windowsVZAgentCertPath(vmDir, role)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		return "", fmt.Errorf("invalid PEM certificate in %s", path)
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return "", fmt.Errorf("parse certificate %s: %w", path, err)
	}
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:]), nil
}

func newPinnedTLSConfig(pinHex string) (*tls.Config, error) {
	wantPin, err := hex.DecodeString(strings.ToLower(strings.TrimSpace(pinHex)))
	if err != nil || len(wantPin) != sha256.Size {
		return nil, fmt.Errorf("invalid TLS certificate pin")
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		InsecureSkipVerify: true, // Verified via exact leaf DER SHA-256 pin below.
		NextProtos:         []string{"h2"},
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("windows agent presented no TLS certificate")
			}
			got := sha256.Sum256(rawCerts[0])
			if subtle.ConstantTimeCompare(got[:], wantPin) != 1 {
				return errors.New("windows agent TLS certificate pin mismatch")
			}
			return nil
		},
	}, nil
}

func wrapPinnedTLSDialer(base func(context.Context) (net.Conn, error), pinHex string) (func(context.Context) (net.Conn, error), error) {
	tlsCfg, err := newPinnedTLSConfig(pinHex)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) (net.Conn, error) {
		raw, err := base(ctx)
		if err != nil {
			return nil, err
		}
		conn := tls.Client(raw, tlsCfg.Clone())
		if err := conn.HandshakeContext(ctx); err != nil {
			raw.Close()
			return nil, fmt.Errorf("windows agent TLS handshake: %w", err)
		}
		return conn, nil
	}, nil
}

func (s *ControlServer) Windows() bool {
	if windowsMode {
		return true
	}
	return agentstate.Platform(s.effectiveVMDir()) == agentstate.PlatformWindows
}

func (s *ControlServer) OnAgentDisconnect() {
	s.windowsResolver.Invalidate()
}

func (s *ControlServer) dialWindowsVZAgent(ctx context.Context, port uint32) (net.Conn, error) {
	role, err := windowsVZAgentRoleForPort(port)
	if err != nil {
		return nil, err
	}
	vmDir := s.effectiveVMDir()
	ip, err := s.windowsResolver.Resolve(vmDir)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(ip, strconv.Itoa(windowsVZAgentPort(role)))
	dialer := &net.Dialer{Timeout: windowsVZAgentDialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		s.windowsResolver.Invalidate()
		return nil, fmt.Errorf("dial windows vz %s agent at %s: %w", role, addr, err)
	}
	s.windowsResolver.RecordSuccess(vmDir, ip)
	return conn, nil
}

func (s *ControlServer) NewDaemonAgentClient(dial func(context.Context) (net.Conn, error)) (*agentstate.AgentClient, error) {
	if !s.Windows() {
		return agentstate.NewAgentClientWithDial(dial)
	}
	vmDir := s.effectiveVMDir()
	token, err := loadWindowsVZAgentToken(vmDir, "daemon")
	if err != nil {
		return nil, err
	}
	pin, err := loadWindowsVZAgentCertPin(vmDir, "daemon")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if pin != "" {
		dial, err = wrapPinnedTLSDialer(dial, pin)
		if err != nil {
			return nil, err
		}
	}
	return agentstate.NewAgentClientWithBearerToken(dial, token)
}

func (s *ControlServer) NewUserAgentClient(dial func(context.Context) (net.Conn, error)) (*agentstate.UserAgentClient, error) {
	if !s.Windows() {
		return agentstate.NewUserAgentClientWithDial(dial)
	}
	vmDir := s.effectiveVMDir()
	token, err := loadWindowsVZAgentToken(vmDir, "user")
	if err != nil {
		return nil, err
	}
	pin, err := loadWindowsVZAgentCertPin(vmDir, "user")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if pin != "" {
		dial, err = wrapPinnedTLSDialer(dial, pin)
		if err != nil {
			return nil, err
		}
	}
	return agentstate.NewUserAgentClientWithBearerToken(dial, token)
}

func (s *ControlServer) handleWindowsVZAgentCopy(parent context.Context, cmd *controlpb.AgentCopyCommand) *controlpb.ControlResponse {
	guestPath, err := normalizeWindowsQEMUCopyPath(cmd.GuestPath)
	if err != nil {
		return &controlpb.ControlResponse{Error: strings.Replace(err.Error(), "qemu windows", "windows", 1)}
	}
	a, err := s.getAgent()
	if err != nil {
		return &controlpb.ControlResponse{Error: err.Error()}
	}
	ctx, cancel := context.WithTimeout(parent, 30*time.Minute)
	defer cancel()

	if cmd.ToGuest {
		info, err := os.Stat(cmd.HostPath)
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("stat %s: %v", cmd.HostPath, err)}
		}
		if info.IsDir() {
			return &controlpb.ControlResponse{Error: "cp: copying directories to Windows guests is not supported yet; copy individual files or an archive"}
		}
		stage := guestPath + fmt.Sprintf(".cove-copy-%d", time.Now().UnixNano())
		defer func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = a.Exec(cleanup, []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Remove-Item -LiteralPath '" + psSingleQuote(stage) + "' -Force -ErrorAction SilentlyContinue"}, nil, "")
		}()
		if err := a.CopyToGuest(ctx, cmd.HostPath, stage, 0644); err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("cp stage: %v", err)}
		}
		script := windowsCopyPublishScript(stage, guestPath, cmd.Overwrite)
		result, err := a.Exec(ctx, []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script}, nil, "")
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("cp publish: %v", err)}
		}
		if err := windowsCopyPublishError(cmd.GuestPath, cmd.Overwrite, int(result.ExitCode), result.Stderr); err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}
		}
		msg := fmt.Sprintf("%s -> guest:%s (%d bytes)", cmd.HostPath, guestPath, info.Size())
		return &controlpb.ControlResponse{
			Success: true,
			Data:    msg,
			Result:  &controlpb.ControlResponse_AgentFile{AgentFile: &controlpb.AgentFileResponse{Message: msg}},
		}
	}

	hostPath := resolveCopyHostPath(cmd.HostPath, cmd.GuestPath)
	if err := checkCopyDestination(hostPath, cmd.Overwrite); err != nil {
		return &controlpb.ControlResponse{Error: err.Error()}
	}
	if err := copyFileToHost(ctx, hostPath, cmd.Overwrite, func(dest string) error {
		return a.CopyFromGuest(ctx, guestPath, dest)
	}); err != nil {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("cp: %v", err)}
	}
	info, _ := os.Stat(hostPath)
	var size int64
	if info != nil {
		size = info.Size()
	}
	msg := fmt.Sprintf("guest:%s -> %s (%d bytes)", guestPath, hostPath, size)
	return &controlpb.ControlResponse{
		Success: true,
		Data:    msg,
		Result:  &controlpb.ControlResponse_AgentFile{AgentFile: &controlpb.AgentFileResponse{Message: msg}},
	}
}
