package main

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmrun"
)

func TestGuestOutputFlags(t *testing.T) {
	tests := []struct {
		name      string
		flags     guestOutputFlags
		want      guestOutput
		wantErr   bool
		sandboxed bool // filter result for a sandboxed VM
		plain     bool // filter result for a VM with no policy
	}{
		{"auto", guestOutputFlags{}, guestOutputAuto, false, true, false},
		{"raw", guestOutputFlags{raw: true}, guestOutputRaw, false, false, false},
		{"sanitize", guestOutputFlags{sanitize: true}, guestOutputSanitize, false, true, true},
		{"both", guestOutputFlags{raw: true, sanitize: true}, 0, true, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.flags.mode()
			if (err != nil) != tt.wantErr {
				t.Fatalf("mode() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				return
			}
			if got != tt.want {
				t.Fatalf("mode() = %v, want %v", got, tt.want)
			}
			if f := got.filter(true); f != tt.sandboxed {
				t.Errorf("filter(true) = %v, want %v", f, tt.sandboxed)
			}
			if f := got.filter(false); f != tt.plain {
				t.Errorf("filter(false) = %v, want %v", f, tt.plain)
			}
		})
	}
}

func TestVMMarkedHardened(t *testing.T) {
	home, err := os.MkdirTemp("", "h")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	for _, name := range []string{"plain", "marked"} {
		if err := os.MkdirAll(filepath.Join(home, ".vz", "vms", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, ".vz", "vms", "marked", hardenedMarkerFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]bool{"plain": false, "marked": true, "missing": false} {
		if got := vmMarkedHardened(name); got != want {
			t.Errorf("vmMarkedHardened(%q) = %v, want %v", name, got, want)
		}
	}
}

// hostileOutput is guest output that tries to set the host clipboard,
// retitle the window, and make the terminal report its state.
const hostileOutput = "a\x1b]52;c;cHduZWQ=\x07b\x1b]0;title\x1b\\c\x1b[6n\x1b[31md\x1b[0m\n"

func TestRunShellSessionFiltersGuestOutput(t *testing.T) {
	const filtered = "abc\x1b[31md\x1b[0m\n"
	tests := []struct {
		name      string
		sandboxed bool // server reports a sandbox policy
		hardened  bool // client found the hardened marker
		output    guestOutput
		want      string
		wantNote  bool
	}{
		{"default vm raw", false, false, guestOutputAuto, hostileOutput, false},
		{"sandboxed vm filtered", true, false, guestOutputAuto, filtered, false},
		{"hardened marker filtered", false, true, guestOutputAuto, filtered, false},
		{"sanitize flag", false, false, guestOutputSanitize, filtered, false},
		{"raw flag on sandboxed vm", true, false, guestOutputRaw, hostileOutput, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "shellsess*")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(dir) })
			sockPath := filepath.Join(dir, "c.sock")
			srv, err := newFakeShellServer(sockPath)
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			srv.sandboxed = tt.sandboxed
			srv.echoData = []byte(hostileOutput)
			srv.warning = "warn\x1b]52;c;eA==\x07ing"

			devnull, err := os.Open(os.DevNull)
			if err != nil {
				t.Fatal(err)
			}
			defer devnull.Close()
			out, outDone := newPipeBuffer()
			errBuf, errDone := newPipeBuffer()
			_, err = runShellSession(context.Background(), sockPath, "", "vm0", []string{"x"}, nil, nil,
				shellSessionOptions{Output: tt.output, Hardened: tt.hardened}, devnull, out.w, errBuf.w)
			if err != nil {
				t.Fatalf("runShellSession: %v", err)
			}
			out.w.Close()
			errBuf.w.Close()
			<-outDone
			<-errDone

			if got := out.buf.String(); got != tt.want {
				t.Errorf("stdout = %q, want %q", got, tt.want)
			}
			stderr := errBuf.buf.String()
			if !strings.Contains(stderr, "cove shell: warning\n") {
				t.Errorf("stderr = %q, want filtered warning", stderr)
			}
			if note := strings.Contains(stderr, "-raw"); note != tt.wantNote {
				t.Errorf("stderr = %q, -raw note = %v, want %v", stderr, note, tt.wantNote)
			}
		})
	}
}

func TestServeAgentExecAttachReportsSandboxed(t *testing.T) {
	tests := []struct {
		name string
		hc   vmrun.HostConfig
		want bool
	}{
		{"default", vmrun.HostConfig{}, false},
		{"minimal", vmrun.HostConfig{SandboxLevel: "minimal"}, true},
		{"hardened", vmrun.HostConfig{Hardened: true}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, client := net.Pipe()
			defer client.Close()
			cs := &ControlServer{}
			cs.SetRunContext(vmrun.RunConfig{}, tt.hc)
			done := make(chan struct{})
			go func() {
				defer close(done)
				raw, _ := json.Marshal(map[string]any{"type": "agent-exec-attach", "args": []string{"echo", "hi"}})
				cs.serveAgentExecAttach(server, raw, &fakeAttachAgent{})
				server.Close()
			}()
			frames := readAttachFrames(t, client, 5*time.Second)
			<-done
			if len(frames) == 0 {
				t.Fatal("no frames")
			}
			var attached map[string]any
			mustJSON(t, frames[0].GetData(), &attached)
			if got, _ := attached["sandboxed"].(bool); got != tt.want {
				t.Errorf("sandboxed = %v, want %v", attached["sandboxed"], tt.want)
			}
		})
	}
}

func TestParseExecArgsOutputFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	writeTreeVM(t, "vm", vmconfig.Config{})
	tests := []struct {
		args     []string
		want     guestOutput
		wantArgv []string
		wantErr  bool
	}{
		{[]string{"-raw", "vm", "ls"}, guestOutputRaw, []string{"ls"}, false},
		{[]string{"--sanitize", "-vm", "vm", "ls"}, guestOutputSanitize, []string{"ls"}, false},
		{[]string{"-it", "-sanitize", "vm", "bash"}, guestOutputSanitize, []string{"bash"}, false},
		// As with docker exec, flags after the VM name belong to the guest command.
		{[]string{"vm", "-raw", "ls"}, guestOutputAuto, []string{"-raw", "ls"}, false},
		{[]string{"-raw", "-sanitize", "vm", "ls"}, 0, nil, true},
	}
	for _, tt := range tests {
		opts, _, argv, err := parseExecArgs(tt.args)
		if err == nil {
			var mode guestOutput
			mode, err = opts.output.mode()
			if err == nil && (mode != tt.want || !slices.Equal(argv, tt.wantArgv)) {
				t.Errorf("parseExecArgs(%q): mode %v argv %q, want %v %q", tt.args, mode, argv, tt.want, tt.wantArgv)
			}
		}
		if (err != nil) != tt.wantErr {
			t.Errorf("parseExecArgs(%q): err = %v, wantErr %v", tt.args, err, tt.wantErr)
		}
	}
}
