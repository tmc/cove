package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/wintransport"
)

func TestWindowsVZCTLVMDetection(t *testing.T) {
	vzDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(vzDir, "windows-disk.img"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if !windowsVZCTLVM(vzDir) {
		t.Fatal("windowsVZCTLVM(vzDir) = false, want true")
	}

	qemuDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(qemuDir, "windows.qcow2"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	if windowsVZCTLVM(qemuDir) {
		t.Fatal("windowsVZCTLVM(qemuDir) = true, want false")
	}
}

func TestLoadWindowsVZAgentTokenAndCertPin(t *testing.T) {
	dir := t.TempDir()
	if _, err := loadWindowsVZAgentToken(dir, "daemon"); err == nil {
		t.Fatal("missing token should fail closed")
	}
	if err := os.WriteFile(windowsVZAgentTokenPath(dir, "daemon"), []byte("short"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadWindowsVZAgentToken(dir, "daemon"); err == nil {
		t.Fatal("short token should fail closed")
	}
	wantToken := strings.Repeat("a", 64)
	if err := os.WriteFile(windowsVZAgentTokenPath(dir, "daemon"), []byte(wantToken+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	gotToken, err := loadWindowsVZAgentToken(dir, "daemon")
	if err != nil || gotToken != wantToken {
		t.Fatalf("loadWindowsVZAgentToken = (%q, %v), want %q", gotToken, err, wantToken)
	}

	creds, err := wintransport.EnsureAgentCredentials(dir)
	if err != nil {
		t.Fatal(err)
	}
	gotPin, err := wintransport.ReadAgentPin(dir, wintransport.AgentRoleDaemon)
	if err != nil || gotPin != creds.Daemon.CertSHA256 {
		t.Fatalf("ReadAgentPin = (%q, %v), want %q", gotPin, err, creds.Daemon.CertSHA256)
	}
}

func TestWindowsVZAgentClientFailsClosedWithoutTLSPin(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "windows-disk.img"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	daemonTok := strings.Repeat("a", 64)
	userTok := strings.Repeat("b", 64)
	if err := os.WriteFile(windowsVZAgentTokenPath(dir, string(wintransport.AgentRoleDaemon)), []byte(daemonTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(windowsVZAgentTokenPath(dir, string(wintransport.AgentRoleUser)), []byte(userTok+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	s := &ControlServer{vmDir: dir}
	dummyDial := func(ctx context.Context) (net.Conn, error) {
		return nil, net.ErrClosed
	}

	// Missing TLS cert pin must fail closed (never downgrade to plaintext h2c).
	if c, err := s.NewDaemonAgentClient(dummyDial); err == nil {
		c.Close()
		t.Fatal("NewDaemonAgentClient succeeded without TLS cert pin, want fail-closed error")
	}
	if c, err := s.NewUserAgentClient(dummyDial); err == nil {
		c.Close()
		t.Fatal("NewUserAgentClient succeeded without TLS cert pin, want fail-closed error")
	}

	// Provisioning per-VM TLS certs enables pinned client creation.
	if _, err := wintransport.EnsureAgentCredentials(dir); err != nil {
		t.Fatal(err)
	}
	daemonClient, err := s.NewDaemonAgentClient(dummyDial)
	if err != nil {
		t.Fatalf("NewDaemonAgentClient with TLS pin failed: %v", err)
	}
	daemonClient.Close()
	userClient, err := s.NewUserAgentClient(dummyDial)
	if err != nil {
		t.Fatalf("NewUserAgentClient with TLS pin failed: %v", err)
	}
	userClient.Close()
}
