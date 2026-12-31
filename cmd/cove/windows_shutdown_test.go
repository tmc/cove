package main

import (
	"bufio"
	"context"
	"crypto/subtle"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	vz "github.com/tmc/apple/virtualization"
	"golang.org/x/net/http2"
	"google.golang.org/protobuf/encoding/protojson"

	agentstate "github.com/tmc/cove/internal/agent"
	"github.com/tmc/cove/internal/wintransport"
	pb "github.com/tmc/cove/proto/agentpb"
	agentpbconnect "github.com/tmc/cove/proto/agentpbconnect"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

func TestRequestStopWindowsVM(t *testing.T) {
	tests := []struct {
		name           string
		state          vz.VZVirtualMachineState
		canRequestStop bool
		queryErr       error
		agentErr       error
		acpiOK         bool
		acpiErr        error
		wantSuccess    bool
		wantAgentCall  bool
		wantACPICall   bool
		wantData       string
		wantErr        string
	}{
		{
			name:     "query state error",
			queryErr: errors.New("VM not configured"),
			wantErr:  "VM not configured",
		},
		{
			name:    "stopped vm rejected without calling agent or acpi",
			state:   vz.VZVirtualMachineStateStopped,
			wantErr: "cannot request stop in state:",
		},
		{
			name:    "paused vm rejected without calling agent or acpi",
			state:   vz.VZVirtualMachineStatePaused,
			wantErr: "cannot request stop in state:",
		},
		{
			name:           "running vm shuts down via agent and acpi",
			state:          vz.VZVirtualMachineStateRunning,
			canRequestStop: true,
			acpiOK:         true,
			wantSuccess:    true,
			wantAgentCall:  true,
			wantACPICall:   true,
			wantData:       "stop requested (guest agent shutdown and ACPI power button sent)",
		},
		{
			name:           "running vm falls back to acpi when agent unavailable",
			state:          vz.VZVirtualMachineStateRunning,
			canRequestStop: true,
			agentErr:       errors.New("dial tcp: connection refused"),
			acpiOK:         true,
			wantSuccess:    true,
			wantAgentCall:  true,
			wantACPICall:   true,
			wantData:       "stop requested (ACPI power button sent; guest agent unavailable)",
		},
		{
			name:           "running vm succeeds via agent when acpi fails",
			state:          vz.VZVirtualMachineStateRunning,
			canRequestStop: true,
			acpiOK:         false,
			acpiErr:        errors.New("acpi rejected"),
			wantSuccess:    true,
			wantAgentCall:  true,
			wantACPICall:   true,
			wantData:       "stop requested (guest agent shutdown initiated)",
		},
		{
			name:           "running vm succeeds via agent when canRequestStop is false",
			state:          vz.VZVirtualMachineStateRunning,
			canRequestStop: false,
			wantSuccess:    true,
			wantAgentCall:  true,
			wantACPICall:   false,
			wantData:       "stop requested (guest agent shutdown initiated)",
		},
		{
			name:           "running vm errors when both agent and acpi fail",
			state:          vz.VZVirtualMachineStateRunning,
			canRequestStop: true,
			agentErr:       errors.New("no dhcp lease"),
			acpiOK:         false,
			acpiErr:        errors.New("vz error"),
			wantAgentCall:  true,
			wantACPICall:   true,
			wantErr:        "request stop failed (acpi: vz error; guest agent: no dhcp lease)",
		},
		{
			name:           "running vm errors when canRequestStop is false and agent fails",
			state:          vz.VZVirtualMachineStateRunning,
			canRequestStop: false,
			agentErr:       errors.New("token missing"),
			wantAgentCall:  true,
			wantACPICall:   false,
			wantErr:        "guest agent: token missing",
		},
		{
			name:           "starting vm skips agent and sends acpi",
			state:          vz.VZVirtualMachineStateStarting,
			canRequestStop: true,
			acpiOK:         true,
			wantSuccess:    true,
			wantAgentCall:  false,
			wantACPICall:   true,
			wantData:       "stop requested (ACPI power button sent; guest agent unavailable)",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &ControlServer{}
			var agentCalled, acpiCalled bool
			resp := s.requestStopWindowsVM(
				func() (vz.VZVirtualMachineState, bool, error) {
					return tt.state, tt.canRequestStop, tt.queryErr
				},
				func() (bool, error) {
					acpiCalled = true
					return tt.acpiOK, tt.acpiErr
				},
				func(ctx context.Context) error {
					agentCalled = true
					if _, hasDeadline := ctx.Deadline(); !hasDeadline {
						t.Error("agent shutdown context has no deadline")
					}
					return tt.agentErr
				},
				50*time.Millisecond,
			)

			if agentCalled != tt.wantAgentCall {
				t.Fatalf("agentCalled = %v, want %v", agentCalled, tt.wantAgentCall)
			}
			if acpiCalled != tt.wantACPICall {
				t.Fatalf("acpiCalled = %v, want %v", acpiCalled, tt.wantACPICall)
			}
			if resp.Success != tt.wantSuccess {
				t.Fatalf("resp.Success = %v (data=%q err=%q), want %v", resp.Success, resp.Data, resp.Error, tt.wantSuccess)
			}
			if tt.wantData != "" && resp.Data != tt.wantData {
				t.Fatalf("resp.Data = %q, want %q", resp.Data, tt.wantData)
			}
			if tt.wantErr != "" && !strings.Contains(resp.Error, tt.wantErr) {
				t.Fatalf("resp.Error = %q, want substring %q", resp.Error, tt.wantErr)
			}
		})
	}
}

func TestRequestStopWindowsVMTimeoutFallsBackToACPI(t *testing.T) {
	s := &ControlServer{}
	start := time.Now()
	var acpiCalled bool
	resp := s.requestStopWindowsVM(
		func() (vz.VZVirtualMachineState, bool, error) {
			return vz.VZVirtualMachineStateRunning, true, nil
		},
		func() (bool, error) {
			acpiCalled = true
			return true, nil
		},
		func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
		30*time.Millisecond,
	)
	elapsed := time.Since(start)
	if !resp.Success {
		t.Fatalf("expected ACPI fallback success, got error: %q", resp.Error)
	}
	if !acpiCalled {
		t.Fatal("expected ACPI power button fallback after agent timeout")
	}
	if !strings.Contains(resp.Data, "ACPI power button sent") {
		t.Fatalf("resp.Data = %q", resp.Data)
	}
	if elapsed > time.Second {
		t.Fatalf("requestStopWindowsVM blocked for %s", elapsed)
	}
}

func TestRequestWindowsAgentShutdownZeroAndNilServerDoNotPanic(t *testing.T) {
	var nilServer *ControlServer
	if err := nilServer.requestWindowsAgentShutdown(context.Background()); err == nil {
		t.Fatal("nil ControlServer succeeded, want error")
	}
	zeroServer := &ControlServer{}
	if err := zeroServer.requestWindowsAgentShutdown(context.Background()); err == nil {
		t.Fatal("zero ControlServer succeeded, want error")
	}
}

type mockWindowsShutdownAgent struct {
	agentpbconnect.UnimplementedAgentHandler
	shutdownCalls atomic.Int32
	lastForce     atomic.Bool
}

func (m *mockWindowsShutdownAgent) Ping(_ context.Context, _ *connect.Request[pb.PingRequest]) (*connect.Response[pb.PingResponse], error) {
	return connect.NewResponse(&pb.PingResponse{Version: "test-win-agent"}), nil
}

func (m *mockWindowsShutdownAgent) Shutdown(_ context.Context, req *connect.Request[pb.ShutdownRequest]) (*connect.Response[pb.ShutdownResponse], error) {
	m.shutdownCalls.Add(1)
	m.lastForce.Store(req.Msg.GetForce())
	return connect.NewResponse(&pb.ShutdownResponse{}), nil
}

func startPinnedWindowsAgentServer(t *testing.T, vmDir, token string, handler agentpbconnect.AgentHandler) (int, func()) {
	t.Helper()
	creds, err := wintransport.EnsureAgentCredentials(vmDir)
	if err != nil {
		t.Fatalf("EnsureAgentCredentials: %v", err)
	}
	if err := os.WriteFile(windowsVZAgentTokenPath(vmDir, string(wintransport.AgentRoleDaemon)), []byte(token+"\n"), 0o600); err != nil {
		t.Fatalf("write daemon token: %v", err)
	}
	cert, err := tls.X509KeyPair(creds.Daemon.CertPEM, creds.Daemon.KeyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}

	mux := http.NewServeMux()
	path, h := agentpbconnect.NewAgentHandler(handler)
	mux.Handle(path, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))

	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		NextProtos:   []string{"h2"},
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", tlsCfg)
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
	}
	srv := &http.Server{Handler: mux}
	if err := http2.ConfigureServer(srv, &http2.Server{}); err != nil {
		ln.Close()
		t.Fatalf("ConfigureServer: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	stop := func() {
		_ = srv.Close()
		_ = ln.Close()
	}
	t.Cleanup(stop)
	return ln.Addr().(*net.TCPAddr).Port, stop
}

func TestRequestStopWindowsVMPinnedTLSAgentIntegration(t *testing.T) {
	vmDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vmDir, "windows-disk.img"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("c", 64)
	agent := &mockWindowsShutdownAgent{}
	port, stopServer := startPinnedWindowsAgentServer(t, vmDir, token, agent)

	t.Setenv(windowsVZGuestIPEnv, "127.0.0.1")
	t.Setenv("COVE_WINDOWS_VZ_AGENT_PORT", strconv.Itoa(port))

	s := NewControlServerWithVMDir(filepath.Join(vmDir, "control.sock"), vmDir)
	s.vmStateOverride = func() (vz.VZVirtualMachineState, error) {
		return vz.VZVirtualMachineStateRunning, nil
	}
	if !s.Windows() {
		t.Fatal("ControlServer.Windows() = false, want true")
	}

	var acpiCount int
	resp := s.requestStopWindowsVM(
		func() (vz.VZVirtualMachineState, bool, error) {
			return vz.VZVirtualMachineStateRunning, true, nil
		},
		func() (bool, error) {
			acpiCount++
			return true, nil
		},
		s.requestWindowsAgentShutdown,
		2*time.Second,
	)
	if !resp.Success {
		t.Fatalf("requestStopWindowsVM failed: %s", resp.Error)
	}
	if resp.Data != "stop requested (guest agent shutdown and ACPI power button sent)" {
		t.Fatalf("resp.Data = %q", resp.Data)
	}
	if agent.shutdownCalls.Load() != 1 {
		t.Fatalf("agent shutdown calls = %d, want 1", agent.shutdownCalls.Load())
	}
	if !agent.lastForce.Load() {
		t.Fatal("agent shutdown Force = false, want true")
	}
	if acpiCount != 1 {
		t.Fatalf("acpiCount = %d, want 1", acpiCount)
	}

	// handleAgentShutdown on Windows also forces apps closed over pinned TLS.
	agentResp := s.handleAgentShutdown(&controlpb.AgentShutdownCommand{Force: false})
	if !agentResp.Success {
		t.Fatalf("handleAgentShutdown failed: %s", agentResp.Error)
	}
	if agent.shutdownCalls.Load() != 2 || !agent.lastForce.Load() {
		t.Fatalf("handleAgentShutdown calls=%d force=%v, want 2 true", agent.shutdownCalls.Load(), agent.lastForce.Load())
	}

	// Stopping the guest agent falls back cleanly to ACPI without error or panic.
	stopServer()
	resp = s.requestStopWindowsVM(
		func() (vz.VZVirtualMachineState, bool, error) {
			return vz.VZVirtualMachineStateRunning, true, nil
		},
		func() (bool, error) {
			acpiCount++
			return true, nil
		},
		s.requestWindowsAgentShutdown,
		500*time.Millisecond,
	)
	if !resp.Success {
		t.Fatalf("requestStopWindowsVM fallback failed: %s", resp.Error)
	}
	if resp.Data != "stop requested (ACPI power button sent; guest agent unavailable)" {
		t.Fatalf("resp.Data = %q", resp.Data)
	}
	if acpiCount != 2 {
		t.Fatalf("acpiCount = %d, want 2", acpiCount)
	}
}

func TestCtlRequestStopWaitSocketUnlinkedAfterRequest(t *testing.T) {
	oldPoll := ctlShutdownPollInterval
	ctlShutdownPollInterval = time.Millisecond
	t.Cleanup(func() { ctlShutdownPollInterval = oldPoll })

	for _, tt := range []struct {
		name           string
		statusBeforeRM bool
		holdLockFor    time.Duration
	}{
		{name: "unlinked before first status poll"},
		{name: "unlinked after running status poll", statusBeforeRM: true},
		{name: "waits until run.lock released after unlink", statusBeforeRM: true, holdLockFor: 20 * time.Millisecond},
	} {
		t.Run(tt.name, func(t *testing.T) {
			vmDir := shortSharedFolderVMDir(t)
			sock := GetControlSocketPathForVM(vmDir)

			lock, err := AcquireRunLock(vmDir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = lock.Release() })

			t.Setenv(controlTokenEnvVar, "token")
			if err := os.WriteFile(GetControlTokenPathForVM(vmDir), []byte("token\n"), 0o600); err != nil {
				t.Fatalf("write control token: %v", err)
			}
			ln, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatalf("listen %q: %v", sock, err)
			}

			responses := []*controlpb.ControlResponse{
				{
					Success: true,
					Data:    "stop requested (guest agent shutdown and ACPI power button sent)",
				},
			}
			if tt.statusBeforeRM {
				responses = append(responses, &controlpb.ControlResponse{
					Success: true,
					Result: &controlpb.ControlResponse_Status{Status: &controlpb.StatusResponse{
						State: "running",
					}},
				})
			}

			serverDone := make(chan struct{})
			go func() {
				defer close(serverDone)
				for _, resp := range responses {
					conn, err := ln.Accept()
					if err != nil {
						t.Errorf("accept: %v", err)
						return
					}
					if _, err := bufio.NewReader(conn).ReadString('\n'); err != nil {
						conn.Close()
						t.Errorf("read request: %v", err)
						return
					}
					data, err := protojson.Marshal(resp)
					if err != nil {
						conn.Close()
						t.Errorf("marshal response: %v", err)
						return
					}
					_, _ = conn.Write(append(data, '\n'))
					conn.Close()
				}
				_ = ln.Close()
				_ = os.Remove(sock)
				time.Sleep(tt.holdLockFor)
				_ = lock.Release()
			}()
			t.Cleanup(func() {
				_ = ln.Close()
				<-serverDone
			})

			start := time.Now()
			out := captureStdout(t, func() error {
				return ctlCommand([]string{"-socket", sock, "request-stop", "--wait=2s"})
			})
			elapsed := time.Since(start)
			if !strings.Contains(out, "stop requested") || !strings.Contains(out, "VM state: stopped") {
				t.Fatalf("output = %q", out)
			}
			if tt.holdLockFor > 0 && elapsed < tt.holdLockFor {
				t.Fatalf("returned in %s before run.lock release (%s)", elapsed, tt.holdLockFor)
			}
			if elapsed >= time.Second {
				t.Fatalf("elapsed = %s, expected immediate stop detection", elapsed)
			}
		})
	}
}

func TestWindowsShutdownAgent(t *testing.T) {
	for _, tt := range []struct {
		name   string
		code   connect.Code
		cancel bool
		calls  int
	}{
		{"starting", connect.CodeDeadlineExceeded, false, 2},
		{"denied", connect.CodeUnauthenticated, false, 1},
		{"canceled", connect.CodeUnavailable, true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			calls := 0
			want := new(agentstate.AgentClient)
			a, err := windowsShutdownAgent(ctx, func(ctx context.Context) (*agentstate.AgentClient, error) {
				calls++
				if calls > 1 {
					return want, nil
				}
				if tt.cancel {
					cancel()
				}
				return nil, connect.NewError(tt.code, errors.New("ping"))
			})
			if calls != tt.calls || (tt.calls == 2 && (a != want || err != nil)) || (tt.calls == 1 && err == nil) {
				t.Fatalf("calls=%d, agent=%p, err=%v", calls, a, err)
			}
		})
	}
}

func TestCtlRequestTimeout(t *testing.T) {
	for _, tt := range []struct {
		args string
		want time.Duration
	}{
		{"status", 10 * time.Second},
		{"request-stop --wait 2m", 20 * time.Second},
		{"-timeout 10s request-stop", 10 * time.Second},
		{"-timeout 1m request-stop", time.Minute},
	} {
		t.Run(tt.args, func(t *testing.T) {
			fs, _, timeout, _, _, _, _ := newCtlFlagSet()
			if err := fs.Parse(strings.Fields(tt.args)); err != nil {
				t.Fatal(err)
			}
			if got := ctlRequestTimeout(fs, *timeout); got != tt.want {
				t.Fatalf("timeout = %v, want %v", got, tt.want)
			}
		})
	}
}
