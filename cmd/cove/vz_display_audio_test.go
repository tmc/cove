package main

import (
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVZDisplayAudio(t *testing.T) {
	s := newVZDisplayServer(testVZDisplayToken)
	defer s.close()
	const pcm = "\x01\x02\x03\x04"
	var played string
	play := func(ctx context.Context, r io.Reader) error {
		if !s.audioActive.Load() {
			t.Error("audio slot not held")
		}
		data, err := io.ReadAll(r)
		played += string(data)
		return err
	}
	for _, tt := range []struct {
		name, method, peer, path, token, typ string
		enabled, busy                        bool
		want                                 int
	}{
		{"disabled", "POST", "127.0.0.1", "/audio", testVZDisplayToken, "application/octet-stream", false, false, 404},
		{"unknown token", "POST", "127.0.0.1", "/audio", "wrong", "application/octet-stream", true, false, 401},
		{"off subnet", "POST", "10.0.0.1", "/audio", testVZDisplayToken, "application/octet-stream", true, false, 403},
		{"method", "GET", "192.168.64.3", "/audio", testVZDisplayToken, "", true, false, 405},
		{"format", "POST", "192.168.64.3", "/audio", testVZDisplayToken, "text/plain", true, false, 415},
		{"busy", "POST", "192.168.64.3", "/audio", testVZDisplayToken, "application/octet-stream", true, true, 409},
		{"guest", "POST", "192.168.64.3", "/audio", testVZDisplayToken, "application/octet-stream", true, false, 204},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.enabled {
				s.playAudio = play
			}
			s.audioActive.Store(tt.busy)
			r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(pcm))
			r.RemoteAddr = tt.peer + ":1234"
			r.Header.Set("Authorization", "Bearer "+tt.token)
			r.Header.Set("Content-Type", tt.typ)
			w := httptest.NewRecorder()
			s.handler().ServeHTTP(w, r)
			if w.Code != tt.want || s.audioActive.Load() != tt.busy {
				t.Fatalf("status %d, active %v", w.Code, s.audioActive.Load())
			}
		})
	}
	if played != pcm {
		t.Fatalf("played %q", played)
	}
}
