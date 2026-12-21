package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestValidateModeServiceSeparation(t *testing.T) {
	tests := []struct {
		name      string
		mode      string
		asService bool
		wantErr   bool
	}{
		{name: "daemon as service allowed", mode: "daemon", asService: true, wantErr: false},
		{name: "daemon foreground allowed", mode: "daemon", asService: false, wantErr: false},
		{name: "agent foreground allowed", mode: "agent", asService: false, wantErr: false},
		{name: "agent as service rejected", mode: "agent", asService: true, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateModeServiceSeparation(tt.mode, tt.asService)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateModeServiceSeparation(%q, %v) = %v, wantErr %v", tt.mode, tt.asService, err, tt.wantErr)
			}
		})
	}
}

func TestValidateProtectedFilePath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		wantErr bool
	}{
		{name: "windows absolute", path: `C:\ProgramData\cove\agent-daemon.token`, wantErr: false},
		{name: "unix absolute", path: `/var/lib/cove/agent.token`, wantErr: false},
		{name: "empty", path: "", wantErr: true},
		{name: "traversal", path: `C:\ProgramData\cove\..\secret.token`, wantErr: true},
		{name: "ads stream", path: `C:\ProgramData\cove\agent.token:hidden`, wantErr: true},
		{name: "newline injection", path: "C:\\ProgramData\\cove\\a\nb", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateProtectedFilePath(tt.path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateProtectedFilePath(%q) = %v, wantErr %v", tt.path, err, tt.wantErr)
			}
		})
	}
}

func TestValidateServiceInstallConfigAndArgs(t *testing.T) {
	cfg := ServiceInstallConfig{
		ServiceName: defaultWindowsServiceName,
		Mode:        "daemon",
		BinaryPath:  `C:\ProgramData\cove\vz-agent.exe`,
		TokenFile:   `C:\ProgramData\cove\agent-daemon.token`,
		TCPListen:   ":1024",
		Port:        1024,
	}
	if err := validateServiceInstallConfig(cfg); err != nil {
		t.Fatalf("validateServiceInstallConfig valid: %v", err)
	}
	gotArgs := buildServiceArgs(cfg)
	wantArgs := []string{"-mode", "daemon", "-service", "-tcp-listen", ":1024", "-auth-token-file", `C:\ProgramData\cove\agent-daemon.token`}
	if !reflect.DeepEqual(gotArgs, wantArgs) {
		t.Fatalf("buildServiceArgs = %v, want %v", gotArgs, wantArgs)
	}

	bad := cfg
	bad.Mode = "agent"
	if err := validateServiceInstallConfig(bad); err == nil || !strings.Contains(err.Error(), "interactive user agent") {
		t.Fatalf("expected separation error, got %v", err)
	}
}

func TestServiceCleanupPaths(t *testing.T) {
	dir := t.TempDir()
	keep := serviceCleanupPaths(dir, false)
	if len(keep) != 3 {
		t.Fatalf("keep cleanup paths = %v, want 3 runtime files", keep)
	}
	for _, p := range keep {
		if strings.HasSuffix(p, ".token") {
			t.Fatalf("unexpected protected token in non-purge cleanup: %s", p)
		}
	}
	purge := serviceCleanupPaths(dir, true)
	if len(purge) != 5 {
		t.Fatalf("purge cleanup paths = %v, want 5 files", purge)
	}
	wantToken := filepath.Join(dir, "agent-daemon.token")
	found := false
	for _, p := range purge {
		if p == wantToken {
			found = true
		}
	}
	if !found {
		t.Fatalf("purge paths %v missing %s", purge, wantToken)
	}
}
