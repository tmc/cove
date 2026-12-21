package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/vmrun"
	"github.com/tmc/cove/internal/wintransport"
)

func TestWriteInstallerConfiguration(t *testing.T) {
	testEP := wintransport.EndpointConfig{
		Version:    1,
		URL:        "https://192.168.64.1:49191",
		Token:      strings.Repeat("a1", 32),
		CertSHA256: strings.Repeat("b2", 32),
		Generation: 1,
	}
	for _, tt := range []struct{ name, blocked, wantError string }{
		{"success", "", ""},
		{"endpoint write", "ENDPOINT.JSON", "write media endpoint"},
		{"completion tag removal", "APPLIED.TAG", "clear media completion tag"},
		{"install tag write", "INSTALL.TAG", "write media install tag"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.blocked != "" {
				blocked := filepath.Join(dir, tt.blocked)
				if err := os.Mkdir(blocked, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(blocked, "keep"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			} else {
				if err := os.WriteFile(filepath.Join(dir, "APPLIED.TAG"), []byte("old completion"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := writeInstallerConfiguration(dir, testEP)
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("error = %v, want %q", err, tt.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := wintransport.ReadEndpointConfig(filepath.Join(dir, "ENDPOINT.JSON"))
			if err != nil || got != testEP {
				t.Fatalf("endpoint = %+v, %v", got, err)
			}
			if _, err := os.Stat(filepath.Join(dir, "APPLIED.TAG")); !os.IsNotExist(err) {
				t.Fatalf("completion tag remains: %v", err)
			}
			if _, err := os.Stat(filepath.Join(dir, "INSTALL.TAG")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWindowsVZSelectedMediaMissing(t *testing.T) {
	dir := t.TempDir()
	_, err := ensureWindowsVZInstallerMedia(vmrun.RunConfig{ISOPath: filepath.Join(dir, "missing.iso")}, vmrun.HostConfig{VMDir: dir})
	if err == nil || !strings.Contains(err.Error(), "stat selected Windows media") {
		t.Fatalf("missing selected media: %v", err)
	}
}

func TestWindowsVZSelectedShimDoesNotFallBack(t *testing.T) {
	selected := filepath.Join(t.TempDir(), "missing-shim.efi")
	t.Setenv("COVE_WINDOWS_GOP_SHIM", selected)
	if got := defaultWindowsGOPShimPath(); got != selected {
		t.Fatalf("selected shim = %q, want %q", got, selected)
	}
}

func TestWindowsVZWorkingMediaPreservesSource(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "original.dmg")
	if err := os.WriteFile(source, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	working, err := prepareVZInstallerMedia(source, dir)
	if err != nil {
		t.Fatal(err)
	}
	if working == source {
		t.Fatal("source returned as writable working media")
	}
	if err := os.WriteFile(working, []byte("modified"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(source)
	if err != nil || string(got) != "original" {
		t.Fatalf("source = %q, %v", got, err)
	}
	if _, err := prepareVZInstallerMedia(source, dir); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(working)
	if err != nil || string(got) != "original" {
		t.Fatalf("working media = %q, %v", got, err)
	}
	if _, err := prepareVZInstallerMedia(filepath.Join(dir, "missing"), dir); err == nil {
		t.Fatal("missing source accepted")
	}
	got, err = os.ReadFile(working)
	if err != nil || string(got) != "original" {
		t.Fatalf("failed copy changed working media: %q, %v", got, err)
	}
	if _, err := prepareVZInstallerMedia(working, dir); err == nil {
		t.Fatal("working media accepted as immutable source")
	}
}
