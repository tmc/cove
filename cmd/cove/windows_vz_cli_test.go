package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmc/cove/internal/vmconfig"
)

func setupFakeWindowsVZVM(t *testing.T, name string) (string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	dir := filepath.Join(vmconfig.BaseDir(), name+".covevm")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "windows-disk.img"), []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	resolved, _ := vmconfig.ExistingPath(name)
	sock := GetControlSocketPathForVM(resolved)
	if err := os.MkdirAll(filepath.Dir(sock), 0700); err != nil {
		t.Fatal(err)
	}
	return resolved, sock
}

func TestExecWindowsVZRouting(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		wantType string
		wantArgs []string
	}{
		{
			name:     "default routes to user agent",
			args:     []string{"-vm", "winvz", "whoami"},
			wantType: "agent-user-exec",
			wantArgs: []string{"whoami"},
		},
		{
			name:     "daemon routes to system agent",
			args:     []string{"-vm", "winvz", "--daemon", "sc.exe", "query"},
			wantType: "agent-exec",
			wantArgs: []string{"sc.exe", "query"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldVM := vmName
			vmName = ""
			defer func() { vmName = oldVM }()

			_, sock := setupFakeWindowsVZVM(t, "winvz")
			lis, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			defer lis.Close()

			reqCh := make(chan map[string]any, 1)
			errCh := make(chan error, 1)
			go func() {
				conn, err := lis.Accept()
				if err != nil {
					errCh <- err
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				var req map[string]any
				if err := json.NewDecoder(conn).Decode(&req); err != nil {
					errCh <- err
					return
				}
				reqCh <- req
				_, err = fmt.Fprintln(conn, `{"success":true,"agentExecResult":{"exitCode":0,"stdout":"ok\n"}}`)
				errCh <- err
			}()

			if err := execCommand(tt.args); err != nil {
				t.Fatalf("execCommand(%v): %v", tt.args, err)
			}
			if err := <-errCh; err != nil {
				t.Fatal(err)
			}
			req := <-reqCh
			if req["type"] != tt.wantType {
				t.Fatalf("request type = %v, want %q", req["type"], tt.wantType)
			}
			cmdObj, ok := req["agent_exec"].(map[string]any)
			if !ok {
				t.Fatalf("missing agent_exec payload: %v", req)
			}
			rawArgs := cmdObj["args"].([]any)
			got := make([]string, len(rawArgs))
			for i, v := range rawArgs {
				got[i] = v.(string)
			}
			if !reflect.DeepEqual(got, tt.wantArgs) {
				t.Fatalf("args = %v, want %v", got, tt.wantArgs)
			}
		})
	}
}

func TestShellWindowsVZRouting(t *testing.T) {
	t.Run("default opens ConPTY cmd.exe", func(t *testing.T) {
		oldVM, oldStdin := vmName, os.Stdin
		vmName = ""
		devnull, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin = devnull
		defer func() { vmName, os.Stdin = oldVM, oldStdin; devnull.Close() }()

		_, sock := setupFakeWindowsVZVM(t, "winvz")
		lis, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer lis.Close()

		reqCh := make(chan map[string]any, 1)
		errCh := make(chan error, 1)
		go func() {
			conn, err := lis.Accept()
			if err != nil {
				errCh <- err
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			var req map[string]any
			if err := json.NewDecoder(conn).Decode(&req); err != nil {
				errCh <- err
				return
			}
			reqCh <- req
			_, err = fmt.Fprintln(conn, `{"success":true,"data":"{\"attached\":true,\"exec_id\":\"test\",\"stdin\":false}"}`)
			if err == nil {
				_, err = fmt.Fprintln(conn, `{"success":true,"data":"{\"done\":true,\"exitCode\":0}"}`)
			}
			errCh <- err
		}()

		if err := shellCommand([]string{"winvz"}); err != nil {
			t.Fatalf("shellCommand: %v", err)
		}
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
		req := <-reqCh
		if req["type"] != "agent-exec-attach" || req["tty"] != true {
			t.Fatalf("request = %v", req)
		}
		rawArgs := req["args"].([]any)
		if len(rawArgs) != 1 || rawArgs[0] != "cmd.exe" {
			t.Fatalf("args = %v, want [cmd.exe]", rawArgs)
		}
	})

	t.Run("one-shot routes to user agent", func(t *testing.T) {
		oldVM := vmName
		vmName = ""
		defer func() { vmName = oldVM }()

		_, sock := setupFakeWindowsVZVM(t, "winvz")
		lis, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		defer lis.Close()

		reqCh := make(chan map[string]any, 1)
		errCh := make(chan error, 1)
		go func() {
			conn, err := lis.Accept()
			if err != nil {
				errCh <- err
				return
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(5 * time.Second))
			var req map[string]any
			if err := json.NewDecoder(conn).Decode(&req); err != nil {
				errCh <- err
				return
			}
			reqCh <- req
			_, err = fmt.Fprintln(conn, `{"success":true,"agentExecResult":{"exitCode":0,"stdout":"alice\n"}}`)
			errCh <- err
		}()

		if err := shellCommand([]string{"winvz", "--", "whoami"}); err != nil {
			t.Fatalf("shellCommand one-shot: %v", err)
		}
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
		req := <-reqCh
		if req["type"] != "agent-user-exec" {
			t.Fatalf("request type = %v, want agent-user-exec", req["type"])
		}
	})
}

func TestForkWindowsSnapshotRejected(t *testing.T) {
	setupFakeWindowsVZVM(t, "winvz")
	err := ForkVMWithSnapshot(ForkVMOptions{
		Parent:   "winvz",
		Child:    "winvz-child",
		Snapshot: "snap1",
	})
	if err == nil || !strings.Contains(err.Error(), "not supported for Windows VMs") {
		t.Fatalf("ForkVMWithSnapshot err = %v, want unsupported Windows error", err)
	}
}
