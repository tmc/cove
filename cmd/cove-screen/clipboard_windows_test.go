package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClipboardFetchValidation(t *testing.T) {
	for _, tt := range []struct {
		name    string
		status  int
		seq     string
		text    string
		wantErr bool
	}{
		{"unicode", 200, "7", "こんにちは 🙂", false},
		{"empty", 200, "7", "", false},
		{"missing sequence", 200, "", "text", true},
		{"bad sequence", 200, "invalid", "text", true},
		{"denied", 403, "7", "text", true},
		{"oversized", 200, "7", strings.Repeat("x", (10<<20)+1), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("X-Session") != session {
					t.Error("missing session identity")
				}
				w.Header().Set("X-Clipboard-Seq", tt.seq)
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.text)
			}))
			defer s.Close()
			text, seq, err := fetchHostClipboard(context.Background(), s.Client(), s.URL)
			if (err != nil) != tt.wantErr {
				t.Fatalf("fetch error = %v", err)
			}
			if !tt.wantErr && (text != tt.text || seq != 7) {
				t.Fatalf("fetch = %q, %d", text, seq)
			}
		})
	}
}

func TestClipboardPasteRejectsChangedSequence(t *testing.T) {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Clipboard-Seq", "8")
		io.WriteString(w, "must not paste")
	}))
	defer s.Close()
	if err := applyInput(context.Background(), s.Client(), s.URL, nil, "paste:7"); err == nil || err.Error() != "clipboard changed before paste" {
		t.Fatalf("paste error = %v", err)
	}
}
