package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCableOutput(t *testing.T) {
	for _, tt := range []struct {
		name string
		want bool
	}{
		{"CABLE Output (VB-Audio Virtual Cable)", true},
		{"CABLE Output (VB-Audio Virtual ", true},
		{"CABLE Output (VB-Audio Virtual", true},
		{"CABLE Output", false},
		{"Microphone (VB-Audio Virtual Cable)", false},
		{"CABLE Output (USB Microphone)", false},
		{"CABLE Input (VB-Audio Virtual Cable)", false},
		{"", false},
	} {
		if cableOutput(tt.name) != tt.want {
			t.Errorf("cableOutput(%q) != %v", tt.name, tt.want)
		}
	}
}

func TestAudioURL(t *testing.T) {
	token := strings.Repeat("ab", 16)
	path := filepath.Join(t.TempDir(), "PUSH.URL")
	for _, tt := range []struct {
		input string
		valid bool
	}{
		{"http://192.168.64.1:49191/" + token, true},
		{"http://localhost/short", false},
		{"http://user@host/" + token, false},
		{"http://host/" + token + "?x", false},
		{"http://host/" + token + "/audio", false},
		{"http://host/" + strings.Repeat("x", 32), false},
		{"http://host/" + strings.Repeat("a", 4096), false},
	} {
		if err := os.WriteFile(path, []byte(tt.input+"\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := audioURL(path)
		if (err == nil) != tt.valid || tt.valid && got != tt.input+"/audio" {
			t.Errorf("audioURL(%q) = %q, %v", tt.input, got, err)
		}
	}
}

func TestStream(t *testing.T) {
	token := strings.Repeat("ab", 16)
	for _, status := range []int{204, 302, 307, 403} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/"+token+"/audio" || r.Header.Get("Content-Type") != "application/octet-stream" || len(r.TransferEncoding) != 1 || r.TransferEncoding[0] != "chunked" {
				t.Error("unexpected request")
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != "12345678" {
				t.Errorf("audio = %q, %v", data, err)
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(status)
		}))
		err := stream(t.Context(), srv.URL+"/"+token+"/audio", func(ctx context.Context, w io.Writer) error {
			_, err := io.WriteString(w, "12345678")
			return err
		})
		srv.Close()
		if (err == nil) != (status == 204) || err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

func TestStreamCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	err := stream(ctx, srv.URL+"/secret/audio", func(ctx context.Context, w io.Writer) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err == nil || strings.Contains(err.Error(), "secret") || ctx.Err() != context.Canceled {
		t.Fatalf("stream: %v, context: %v", err, ctx.Err())
	}
}
