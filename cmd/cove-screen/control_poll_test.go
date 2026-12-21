package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPollInputErrorBackoff(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
	}{
		{name: "unavailable", status: 503},
		{name: "malformed", status: 200, body: "invalid"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := make(chan time.Time, 16)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests <- time.Now()
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}))
			defer server.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() { defer close(done); pollInput(ctx, nil, server.URL, "session", make(chan string)) }()
			var first, second time.Time
			select {
			case first = <-requests:
			case <-time.After(3 * time.Second):
				t.Fatal("no first request")
			}
			select {
			case second = <-requests:
			case <-time.After(3 * time.Second):
				t.Fatal("no retry")
			}
			cancel()
			if delay := second.Sub(first); delay < 200*time.Millisecond {
				t.Fatalf("retry delay = %v, want at least 200ms", delay)
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("poller did not stop")
			}
		})
	}
}

func TestPollInputCommands(t *testing.T) {
	wantCommands := []string{"move:1,2", "clip:" + strings.Repeat("YQ==", 8192), "key:13"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Session") != "session" || r.Header.Get("X-Control-Wait") != "1" {
			t.Error("missing control headers")
		}
		json.NewEncoder(w).Encode(wantCommands)
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	commands := make(chan string)
	done := make(chan struct{})
	go func() { defer close(done); pollInput(ctx, nil, server.URL, "session", commands) }()
	for _, want := range wantCommands {
		select {
		case got := <-commands:
			if got != want {
				t.Fatalf("command = %q, want %q", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("no command")
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("blocked command delivery did not stop")
	}
}
