package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmc/cove/internal/wintransport"
	"golang.org/x/sys/unix"
)

func TestPreparedBootFlags(t *testing.T) {
	for _, tt := range []struct {
		flags string
		ok    bool
	}{
		{"-boot-vm-dir clone", false},
		{"-boot-vm-disposable", false},
		{"-boot-vm-dir clone -boot-vm-disposable", true},
		{"-boot-vm-dir clone -boot-vm-disposable -source-disk base", false},
		{"-boot-vm-dir clone -boot-vm-disposable -fresh-efi-per-cycle", false},
		{"-boot-vm-dir clone -boot-vm-disposable -shutdown-timeout 0", false},
		{"-source-disk base -fresh-efi-per-cycle", true},
	} {
		if _, err := parseFlags(strings.Fields(tt.flags)); (err == nil) != tt.ok {
			t.Errorf("%q: err = %v, want success %t", tt.flags, err, tt.ok)
		}
	}
}

func TestPreparedBootOffline(t *testing.T) {
	dir := t.TempDir()
	disk := filepath.Join(dir, "windows-disk.img")
	if err := os.WriteFile(disk, []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	lock, err := os.Create(filepath.Join(dir, "run.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if err := checkPreparedOffline(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "lock unavailable") {
		t.Errorf("locked VM: %v", err)
	}
	if err := os.Symlink(disk, filepath.Join(dir, "efi.nvram")); err != nil {
		t.Fatal(err)
	}
	if err := checkPreparedOffline(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "unshared file") {
		t.Errorf("linked EFI: %v", err)
	}
	if err := os.Link(disk, filepath.Join(dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := checkPreparedOffline(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "windows-disk.img") {
		t.Errorf("linked disk: %v", err)
	}
}

func TestFreshDesktop(t *testing.T) {
	before := desktopStatus{Session: "old", Frames: 10}
	before.Metrics.Full = 5
	for _, tt := range []struct {
		name   string
		change func(*desktopStatus)
	}{
		{"connected", nil},
		{"cached", func(s *desktopStatus) { s.Session = before.Session }},
		{"empty", func(s *desktopStatus) { s.Session = "" }},
		{"disconnected", func(s *desktopStatus) { s.State = "stalled" }},
		{"wrong size", func(s *desktopStatus) { s.Width = 1024 }},
		{"no frame", func(s *desktopStatus) { s.Frames = before.Frames }},
		{"dirty rect", func(s *desktopStatus) { s.Metrics.Full = before.Metrics.Full }},
	} {
		next := desktopStatus{Session: "new", Frames: 11, State: "connected", Width: 1920, Height: 1080}
		next.Metrics.Full = 6
		if tt.change != nil {
			tt.change(&next)
		}
		if freshDesktop(before, next) != (tt.change == nil) {
			t.Errorf("%s: unexpected freshness", tt.name)
		}
	}
}

func TestPreparedBootChallenge(t *testing.T) {
	dir := t.TempDir()
	ep, cert, key, err := wintransport.EnsureDisplayEndpoint(dir, "https://192.168.64.1:49191")
	if err != nil {
		t.Fatal(err)
	}
	var sent atomic.Bool
	var polls atomic.Int32
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /status":
			delivered := 0
			if sent.Load() {
				delivered = min(int(polls.Add(1)), 2)
			}
			fmt.Fprintf(w, `{"state":"connected","session":"new","width":1920,"height":1080,"frames":%d,"metrics":{"full_frames":%d,"input_delivery":{"count":%d}}}`, delivered+2, delivered+2, delivered)
		case "POST /input":
			body, _ := io.ReadAll(r.Body)
			if string(body) != "pointer:1,1,1\nkeyframe" || sent.Swap(true) {
				t.Error("unexpected input challenge")
			}
		default:
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewUnstartedServer(wintransport.RequireBearerAuth(ep.Token, handler))
	srv.TLS, err = wintransport.ServerTLSConfig(cert, key)
	if err != nil {
		t.Fatal(err)
	}
	srv.StartTLS()
	defer srv.Close()
	ep.URL = strings.Replace(srv.URL, "127.0.0.1", "192.168.64.1", 1)
	cfg, err := parseFlags([]string{"-boot-vm-dir", dir, "-boot-vm-disposable"})
	if err != nil {
		t.Fatal(err)
	}
	probe := func(endpoint wintransport.EndpointConfig) *preparedDesktop {
		t.Helper()
		if err := wintransport.WriteEndpointConfig(wintransport.DisplayEndpointPath(dir), endpoint); err != nil {
			t.Fatal(err)
		}
		d, err := (&harnessRunner{cfg: cfg}).preparedBoot()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	stale := ep
	stale.CertSHA256 = strings.Repeat("a", 64)
	if _, err := probe(stale).snapshot(t.Context()); err == nil {
		t.Fatal("wrong pin accepted")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := probe(ep).waitDesktop(ctx, desktopStatus{Session: "old"}); err != nil {
		t.Fatal(err)
	}
	if polls.Load() < 2 {
		t.Error("accepted incomplete input delivery")
	}
}
