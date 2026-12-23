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
	"sync"
	"testing"
	"time"

	"github.com/tmc/cove/internal/winqa"
	"github.com/tmc/cove/internal/wintransport"
)

func TestSoakResult(t *testing.T) {
	const day = 24 * time.Hour
	for _, tt := range []struct {
		requested, elapsed time.Duration
		err                error
		want               winqa.GateStatus
	}{
		{day, day, nil, winqa.GatePass},
		{day, day - time.Nanosecond, nil, winqa.GateBlocked},
		{time.Second, day, nil, winqa.GateBlocked},
		{2 * day, day, nil, winqa.GateBlocked},
		{day, day, context.Canceled, winqa.GateFail},
	} {
		got := soakResult(tt.requested, tt.elapsed, tt.err)
		if got.Status != tt.want {
			t.Errorf("soakResult(%s, %s, %v) = %s, want %s", tt.requested, tt.elapsed, tt.err, got.Status, tt.want)
		}
	}
}

func TestSoakProgress(t *testing.T) {
	prev := desktopStatus{Frames: 10, Session: "desktop"}
	prev.Metrics.Full = 4
	prev.Metrics.Input.Count = 7
	last := time.Now()
	for _, tt := range []struct {
		name   string
		modify func(*desktopStatus)
		gap    time.Duration
		want   string
	}{
		{"progress", nil, 5 * time.Second, ""},
		{"stale", func(s *desktopStatus) { s.Frames = 10 }, time.Second, "keyframes stalled"},
		{"heartbeat only", func(s *desktopStatus) { s.Metrics.Full = 4 }, time.Second, "keyframes stalled"},
		{"session replaced", func(s *desktopStatus) { s.Session = "replacement" }, time.Second, "session changed"},
		{"reconnected", func(s *desktopStatus) { s.Metrics.Reconnects++ }, time.Second, "session changed"},
		{"input stalled", func(s *desktopStatus) { s.Metrics.Input.Count = 7 }, time.Second, "input delivery stalled"},
		{"missed command", func(s *desktopStatus) { s.Metrics.Input.Count = 8 }, time.Second, "input delivery stalled"},
		{"monitor suspended", nil, time.Hour, "monitoring gap"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			next := prev
			next.Frames++
			next.Metrics.Full++
			next.Metrics.Input.Count += 2
			if tt.modify != nil {
				tt.modify(&next)
			}
			err := next.checkProgress(prev, last, last.Add(tt.gap))
			if (tt.want == "" && err != nil) || (tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want))) {
				t.Fatalf("checkProgress = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSoakPinnedDisplay(t *testing.T) {
	dir := t.TempDir()
	ep, cert, key, err := wintransport.EnsureDisplayEndpoint(dir, "https://192.168.64.1:49191")
	if err != nil {
		t.Fatal(err)
	}
	sess, err := winqa.NewSession(t.TempDir(), winqa.HostInfo{})
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var payload []byte
	var delivered int
	var corrupt bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/file/") && r.URL.Query().Get("path") != `C:\Cove\files\`+sess.ID+".bin" {
			http.Error(w, "bad path", 400)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /status":
			fmt.Fprintf(w, `{"state":"connected","frames":%d,"width":1920,"height":1080,"session":"a","metrics":{"full_frames":%d,"input_delivery":{"count":%d}}}`, delivered+1, delivered+1, delivered)
		case "POST /input":
			body, _ := io.ReadAll(r.Body)
			if string(body) != "pointer:1,1,1\nkeyframe" {
				t.Errorf("input = %q", body)
			}
			delivered += 2
		case "POST /file/push":
			payload, _ = io.ReadAll(r.Body)
		case "GET /file/pull":
			if corrupt {
				payload[0] ^= 1
			}
			w.Write(payload)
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

	if err := os.WriteFile(filepath.Join(dir, "runtime.json"), fmt.Appendf(nil, `{"pid":%d}`, os.Getpid()), 0600); err != nil {
		t.Fatal(err)
	}
	ep.URL = strings.Replace(srv.URL, "127.0.0.1", "192.168.64.1", 1)
	cfg, err := parseFlags([]string{"-soak-vm-dir", dir, "-soak-duration", "1s"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(ctx context.Context, endpoint wintransport.EndpointConfig) winqa.GateResult {
		t.Helper()
		if err := wintransport.WriteEndpointConfig(wintransport.DisplayEndpointPath(dir), endpoint); err != nil {
			t.Fatal(err)
		}
		report := winqa.NewBaselineReport(sess.ID, winqa.HostInfo{})
		runner := harnessRunner{cfg: cfg, sess: sess, report: &report}
		runner.runSustainedDesktop(ctx)
		for _, gate := range report.Gates {
			if gate.ID == winqa.GateSoak24h {
				return gate
			}
		}
		t.Fatal("missing soak result")
		return winqa.GateResult{}
	}
	stale := ep
	stale.Token, err = wintransport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	if g := run(t.Context(), stale); g.Status != winqa.GateFail || !strings.Contains(g.Detail, "401") || strings.Contains(g.Detail, stale.Token) {
		t.Errorf("stale token result: %s", g.Status)
	}
	stale = ep
	stale.CertSHA256 = strings.Repeat("a", 64)
	if g := run(t.Context(), stale); g.Status != winqa.GateFail {
		t.Errorf("wrong pin result: %s", g.Status)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if g := run(ctx, ep); g.Status != winqa.GateFail {
		t.Errorf("cancelled result: %s", g.Status)
	}
	if g := run(t.Context(), ep); g.Status != winqa.GateBlocked || !strings.Contains(g.Detail, "short soak") {
		t.Fatalf("short run = %+v", g)
	}
	data, err := os.ReadFile(filepath.Join(sess.ArtifactDir, "timings.jsonl"))
	if err != nil || !strings.Contains(string(data), "runner_rss_kib=") || strings.Contains(string(data), ep.Token) {
		t.Fatalf("invalid RSS sample: %v", err)
	}
	mu.Lock()
	corrupt = true
	mu.Unlock()
	client, err := ep.NewHTTPClient(nil)
	if err != nil {
		t.Fatal(err)
	}
	probe := desktopProbe{client, srv.URL}
	if err := probe.transfer(t.Context(), sess.ID); err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Errorf("corrupt file result = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(payload) != 32 {
		t.Errorf("guest probe size = %d, want 32", len(payload))
	}
}
