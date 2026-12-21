package agent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectPlatformWindows(t *testing.T) {
	tests := []struct {
		name   string
		marker string
		want   string
	}{
		{name: "vz windows disk", marker: "windows-disk.img", want: PlatformWindows},
		{name: "qemu windows disk", marker: "windows.qcow2", want: PlatformWindows},
		{name: "qemu metadata", marker: filepath.Join("qemu", "metadata.json"), want: PlatformWindows},
		{name: "linux disk", marker: "linux-disk.img", want: PlatformLinux},
		{name: "macos default", marker: "disk.img", want: PlatformMacOS},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, tt.marker)
			if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
			if got := DetectPlatform(dir); got != tt.want {
				t.Fatalf("DetectPlatform() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsWindowsUserPath(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "user desktop backslash", input: `C:\Users\alice\Desktop\app.log`, want: true},
		{name: "user profile slash", input: `/C:/Users/alice/Documents/test.txt`, want: true},
		{name: "user profile lower drive", input: `/c/users/bob/Downloads/a.bin`, want: true},
		{name: "public profile", input: `C:\Users\Public\Desktop\x.txt`, want: false},
		{name: "default profile", input: `C:\Users\Default\NTUSER.DAT`, want: false},
		{name: "all users", input: `C:\Users\All Users\test`, want: false},
		{name: "system32", input: `C:\Windows\System32\cmd.exe`, want: false},
		{name: "programdata", input: `C:\ProgramData\cove\vz-agent.exe`, want: false},
		{name: "program files", input: `/C:/Program Files/Cove/agent.exe`, want: false},
		{name: "empty", input: "", want: false},
		{name: "unix path", input: "/Users/alice/Desktop/a.txt", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsWindowsUserPath(tt.input); got != tt.want {
				t.Fatalf("IsWindowsUserPath(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestRouteForPlatformWindows(t *testing.T) {
	tests := []struct {
		name string
		op   string
		path string
		want Route
	}{
		{name: "ping stays daemon", op: "ping", want: RouteDaemon},
		{name: "shutdown stays daemon", op: "shutdown", want: RouteDaemon},
		{name: "reboot stays daemon", op: "reboot", want: RouteDaemon},
		{name: "explicit user exec", op: "user-exec", want: RouteUser},
		{name: "clipboard push", op: "clipboard-push", want: RouteUser},
		{name: "clipboard pull", op: "clipboard-pull", want: RouteUser},
		{name: "cp user desktop", op: "cp", path: `/C:/Users/alice/Desktop/a.txt`, want: RouteUser},
		{name: "cp programdata", op: "cp", path: `/C:/ProgramData/cove/config.json`, want: RouteDaemon},
		{name: "exec system path", op: "exec", path: `C:\Windows\System32\sc.exe`, want: RouteDaemon},
		{name: "exec user path", op: "exec", path: `C:\Users\alice\AppData\Local\tool.exe`, want: RouteUser},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := RouteForPlatform(tt.op, tt.path, PlatformWindows); got != tt.want {
				t.Fatalf("RouteForPlatform(%q, %q, windows) = %v, want %v", tt.op, tt.path, got, tt.want)
			}
		})
	}
}
