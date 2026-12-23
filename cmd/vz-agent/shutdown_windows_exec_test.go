package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	pb "github.com/tmc/cove/proto/agentpb"
)

func TestWindowsShutdownBinaryPath(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "standard system root", input: `C:\Windows`, want: `C:\Windows\System32\shutdown.exe`},
		{name: "trailing backslash", input: `C:\Windows\`, want: `C:\Windows\System32\shutdown.exe`},
		{name: "whitespace trimmed", input: `  D:\Win  `, want: `D:\Win\System32\shutdown.exe`},
		{name: "empty fallback", input: "", want: "shutdown.exe"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := windowsShutdownBinaryPath(tt.input); got != tt.want {
				t.Fatalf("windowsShutdownBinaryPath(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestWindowsShutdownArgs(t *testing.T) {
	tests := []struct {
		name   string
		reboot bool
		want   []string
	}{
		{name: "shutdown forces apps closed", reboot: false, want: []string{"/s", "/t", "0", "/f"}},
		{name: "reboot forces apps closed", reboot: true, want: []string{"/r", "/t", "0", "/f"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := windowsShutdownArgs(tt.reboot); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("windowsShutdownArgs(%v) = %q, want %q", tt.reboot, got, tt.want)
			}
		})
	}
}

func TestExecuteWindowsShutdown(t *testing.T) {
	errAlreadyActive := errors.New("shutdown in progress")

	tests := []struct {
		name         string
		reboot       bool
		privErr      error
		apiErr       error
		fbOut        []byte
		fbErr        error
		wantAPI      bool
		wantForceApp bool
		wantFallback bool
		wantBin      string
		wantArgs     []string
		wantErr      string
	}{
		{
			name:         "native api succeeds for shutdown",
			reboot:       false,
			wantAPI:      true,
			wantForceApp: true,
		},
		{
			name:         "native api succeeds for reboot",
			reboot:       true,
			wantAPI:      true,
			wantForceApp: true,
		},
		{
			name:         "native api already in progress treated as success",
			apiErr:       errAlreadyActive,
			wantAPI:      true,
			wantForceApp: true,
		},
		{
			name:         "privilege error falls back to shutdown.exe",
			privErr:      errors.New("access denied"),
			wantFallback: true,
			wantBin:      `C:\Windows\System32\shutdown.exe`,
			wantArgs:     []string{"/s", "/t", "0", "/f"},
		},
		{
			name:         "native api error falls back to shutdown.exe reboot",
			reboot:       true,
			apiErr:       errors.New("privilege not held"),
			wantAPI:      true,
			wantForceApp: true,
			wantFallback: true,
			wantBin:      `C:\Windows\System32\shutdown.exe`,
			wantArgs:     []string{"/r", "/t", "0", "/f"},
		},
		{
			name:         "both native api and fallback fail",
			apiErr:       errors.New("privilege not held"),
			fbOut:        []byte("Access is denied.\r\n"),
			fbErr:        errors.New("exit status 5"),
			wantAPI:      true,
			wantForceApp: true,
			wantFallback: true,
			wantBin:      `C:\Windows\System32\shutdown.exe`,
			wantArgs:     []string{"/s", "/t", "0", "/f"},
			wantErr:      "Access is denied.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calledAPI, gotReboot, gotForce, calledFallback bool
			var gotBin string
			var gotArgs []string

			ops := windowsShutdownOps{
				systemRoot: `C:\Windows`,
				enablePrivilege: func() error {
					return tt.privErr
				},
				initiateAPI: func(reboot, forceAppsClosed bool) error {
					calledAPI = true
					gotReboot = reboot
					gotForce = forceAppsClosed
					return tt.apiErr
				},
				isAlreadyActive: func(err error) bool {
					return errors.Is(err, errAlreadyActive)
				},
				runFallback: func(path string, args []string) ([]byte, error) {
					calledFallback = true
					gotBin = path
					gotArgs = args
					return tt.fbOut, tt.fbErr
				},
			}

			err := executeWindowsShutdown(ops, tt.reboot)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want substring %q", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if calledAPI != tt.wantAPI {
				t.Fatalf("calledAPI = %v, want %v", calledAPI, tt.wantAPI)
			}
			if calledAPI {
				if gotReboot != tt.reboot || gotForce != tt.wantForceApp {
					t.Fatalf("initiateAPI(%v, %v), want (%v, %v)", gotReboot, gotForce, tt.reboot, tt.wantForceApp)
				}
			}
			if calledFallback != tt.wantFallback {
				t.Fatalf("calledFallback = %v, want %v", calledFallback, tt.wantFallback)
			}
			if calledFallback {
				if gotBin != tt.wantBin {
					t.Fatalf("fallback bin = %q, want %q", gotBin, tt.wantBin)
				}
				if !reflect.DeepEqual(gotArgs, tt.wantArgs) {
					t.Fatalf("fallback args = %q, want %q", gotArgs, tt.wantArgs)
				}
			}
		})
	}
}

func TestAgentServerShutdownAndRebootDispatch(t *testing.T) {
	prevFn := systemShutdownFunc
	prevDelay := shutdownDelay
	t.Cleanup(func() {
		systemShutdownFunc = prevFn
		shutdownDelay = prevDelay
	})
	shutdownDelay = 0

	type call struct {
		reboot bool
		force  bool
	}
	calls := make(chan call, 2)
	systemShutdownFunc = func(reboot, force bool) error {
		calls <- call{reboot: reboot, force: force}
		return nil
	}

	s := newAgentServer()
	if _, err := s.Shutdown(context.Background(), connect.NewRequest(&pb.ShutdownRequest{Force: true})); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	select {
	case got := <-calls:
		if got.reboot || !got.force {
			t.Fatalf("Shutdown dispatched %+v, want {reboot:false force:true}", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Shutdown dispatch")
	}

	if _, err := s.Reboot(context.Background(), connect.NewRequest(&pb.RebootRequest{})); err != nil {
		t.Fatalf("Reboot: %v", err)
	}
	select {
	case got := <-calls:
		if !got.reboot || got.force {
			t.Fatalf("Reboot dispatched %+v, want {reboot:true force:false}", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Reboot dispatch")
	}
}
