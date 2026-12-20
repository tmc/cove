package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestStageAgent(t *testing.T) {
	data := "new agent bytes"
	sum := sha256.Sum256([]byte(data))
	digest := hex.EncodeToString(sum[:])
	for _, tt := range []struct{ name, want string }{
		{"success", ""},
		{"wrong version", "manifest does not match"},
		{"wrong arch", "manifest does not match"},
		{"wrong digest", "digest mismatch"},
		{"wrong size", "size mismatch"},
		{"oversized", "manifest does not match"},
		{"redirect", "status 302"},
		{"http error", "status 503"},
		{"canceled", "request agent artifact failed"},
		{"existing", "already staged"},
		{"truncated", "receive file"},
		{"large manifest", "manifest failed or exceeded limit"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			live := filepath.Join(dir, "screen.exe")
			if err := os.WriteFile(live, []byte("old agent"), 0o600); err != nil {
				t.Fatal(err)
			}
			if tt.name == "existing" {
				if err := os.MkdirAll(filepath.Join(dir, "agents", digest), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.name == "redirect" {
					http.Redirect(w, r, "/secret-token/other", http.StatusFound)
					return
				}
				if tt.name == "http error" {
					w.WriteHeader(503)
					return
				}
				switch r.URL.Path {
				case "/secret-token/agent.json":
					if tt.name == "large manifest" {
						w.Write([]byte(strings.Repeat(" ", 4097)))
						return
					}
					m := agentManifest{Version: "test", OS: "windows", Arch: "arm64", Size: int64(len(data)), SHA256: digest}
					switch tt.name {
					case "wrong version":
						m.Version = "other"
					case "wrong arch":
						m.Arch = "amd64"
					case "wrong size":
						m.Size++
					case "oversized":
						m.Size = maxAgentArtifact + 1
					}
					json.NewEncoder(w).Encode(m)
				case "/secret-token/screen.exe":
					body := data
					if tt.name == "truncated" {
						w.Header().Set("Content-Length", strconv.Itoa(len(data)))
						body = body[:len(body)/2]
					}
					if tt.name == "wrong digest" {
						body = strings.Repeat("x", len(data))
					}
					w.Write([]byte(body))
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer srv.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.name == "canceled" {
				cancel()
			}
			path, err := stageAgent(ctx, srv.Client(), root, srv.URL+"/secret-token", "test", digest)
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("error = %v, want %q", err, tt.want)
				}
				if strings.Contains(err.Error(), "secret-token") {
					t.Fatal("endpoint token leaked in error")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(dir, path))
				if err != nil || string(got) != data {
					t.Fatalf("staged data = %q, %v", got, err)
				}
				var m agentManifest
				b, err := os.ReadFile(filepath.Join(dir, filepath.Dir(path), "agent.json"))
				if err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(b, &m); err != nil || m.SHA256 != digest {
					t.Fatalf("manifest = %+v, %v", m, err)
				}
			}
			got, err := os.ReadFile(live)
			if err != nil || string(got) != "old agent" {
				t.Fatalf("live agent changed: %q, %v", got, err)
			}
			entries, err := os.ReadDir(filepath.Join(dir, "agents"))
			if err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".stage-") {
					t.Fatal("failed staging left temporary directory")
				}
				if tt.want != "" && tt.name != "existing" {
					t.Fatal("failed staging published an artifact")
				}
			}
		})
	}
}
