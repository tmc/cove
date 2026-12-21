package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestVZDisplayPasteClipboard(t *testing.T) {
	for _, tt := range []struct {
		name      string
		text      string
		connected bool
		readErr   bool
		wantErr   bool
	}{
		{"unicode", "Cove — こんにちは 🙂\nsecond line", true, false, false},
		{"empty", "", true, false, false},
		{"disconnected", "text", false, false, true},
		{"read failure", "", true, true, true},
		{"too large", strings.Repeat("x", vzMaxClipboard+1), true, false, true},
		{"nul", "before\x00after", true, false, true},
		{"invalid utf8", "\xff", true, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newVZDisplayServer(testVZDisplayToken)
			s.allowClipboard = true
			if tt.connected {
				s.session = "guest"
			}
			reads := 0
			s.getHostClipboard = func() (string, error) {
				reads++
				if tt.readErr {
					return "", fmt.Errorf("unavailable")
				}
				return tt.text, nil
			}
			err := s.pasteHostClipboard()
			if (err != nil) != tt.wantErr {
				t.Fatalf("paste error = %v", err)
			}
			if reads != 1 {
				t.Fatalf("clipboard reads = %d", reads)
			}
			if tt.wantErr {
				if len(s.queuedCommands()) != 0 || s.clipboardSeq != 0 {
					t.Fatal("failed paste mutated state")
				}
				return
			}
			if s.clipboardText != tt.text || s.clipboardSeq != 1 {
				t.Fatal("clipboard not staged exactly")
			}
			if q := s.queuedCommands(); len(q) != 1 || q[0] != "paste:1" {
				t.Fatalf("queue = %q", q)
			}
		})
	}
}

func TestVZDisplayCopyClipboardOptIn(t *testing.T) {
	s := newVZDisplayServer(testVZDisplayToken)
	if err := s.pasteHostClipboard(); err == nil {
		t.Fatal("paste accepted without clipboard opt-in")
	}
	if err := s.copyGuestClipboard(); err == nil || len(s.queuedCommands()) != 0 {
		t.Fatal("copy accepted without opt-in")
	}
	s.allowClipboard = true
	s.allowGuestClipboardHost = true
	if err := s.copyGuestClipboard(); err == nil {
		t.Fatal("copy accepted without a guest session")
	}
	s.session = "guest"
	if err := s.copyGuestClipboard(); err != nil {
		t.Fatal(err)
	}
	if q := s.queuedCommands(); len(q) != 1 || q[0] != "clipboard:copy" {
		t.Fatalf("queue = %q", q)
	}
}

func TestVZDisplayCopyUnchangedGuestClipboard(t *testing.T) {
	s := newVZDisplayServer(testVZDisplayToken)
	s.allowClipboard = true
	s.allowGuestClipboardHost = true
	s.clipboardText = "guest text"
	var copied string
	s.setHostClipboard = func(text string) error { copied = text; return nil }
	r := httptest.NewRequest("POST", "/clipboard", strings.NewReader("guest text"))
	r.RemoteAddr = "192.168.64.2:1234"
	r.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	if w.Code != 200 || copied != "guest text" {
		t.Fatalf("status = %d, copied = %q", w.Code, copied)
	}
}

func TestVZDisplayClipboardPostWakesControlWait(t *testing.T) {
	s := newVZDisplayServer(testVZDisplayToken)
	s.allowClipboard = true
	s.session = "sess-clip-wake"
	s.needKeyframe.Store(false)
	s.setHostClipboard = func(string) error { return nil }
	handler := s.handler()

	done := make(chan struct{})
	var elapsed time.Duration
	var body string
	go func() {
		defer close(done)
		req := httptest.NewRequest(http.MethodGet, "/control?wait=1", nil)
		req.RemoteAddr = "192.168.64.2:54321"
		req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
		req.Header.Set("X-Session", "sess-clip-wake")
		rr := httptest.NewRecorder()
		t0 := time.Now()
		handler.ServeHTTP(rr, req)
		elapsed = time.Since(t0)
		body = rr.Body.String()
	}()

	time.Sleep(10 * time.Millisecond)
	post := httptest.NewRequest(http.MethodPost, "/clipboard", strings.NewReader("wake-me"))
	post.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
	post.RemoteAddr = "127.0.0.1:12345"
	rrPost := httptest.NewRecorder()
	handler.ServeHTTP(rrPost, post)
	if rrPost.Code != http.StatusOK {
		t.Fatalf("POST /clipboard code = %d", rrPost.Code)
	}

	select {
	case <-done:
		if !strings.Contains(body, "clip:") {
			t.Fatalf("control response = %q, want clip: command", body)
		}
		if elapsed > 60*time.Millisecond {
			t.Fatalf("control wait took %v, expected immediate wakeup", elapsed)
		}
	case <-time.After(time.Second):
		t.Fatal("control wait did not wake on clipboard POST")
	}
}
