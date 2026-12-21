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

	"github.com/tmc/cove/internal/wintransport"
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

func TestLoadAudioEndpoint(t *testing.T) {
	token := strings.Repeat("ab", 32)
	pin := strings.Repeat("cd", 32)
	path := filepath.Join(t.TempDir(), "ENDPOINT.JSON")
	for _, tt := range []struct {
		name  string
		cfg   wintransport.EndpointConfig
		valid bool
	}{
		{"valid pinned https", wintransport.EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: token, CertSHA256: pin, Generation: 1}, true},
		{"plaintext http rejected", wintransport.EndpointConfig{Version: 1, URL: "http://192.168.64.1:49191", Token: token, CertSHA256: pin, Generation: 1}, false},
		{"token in url rejected", wintransport.EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191/" + token, Token: token, CertSHA256: pin, Generation: 1}, false},
		{"short token rejected", wintransport.EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: "short", CertSHA256: pin, Generation: 1}, false},
		{"bad pin rejected", wintransport.EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: token, CertSHA256: "bad", Generation: 1}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.valid {
				if err := wintransport.WriteEndpointConfig(path, tt.cfg); err != nil {
					t.Fatal(err)
				}
				got, err := loadAudioEndpoint(path)
				if err != nil || got.BaseURL() != tt.cfg.URL || got.Token != token {
					t.Fatalf("loadAudioEndpoint = (%+v, %v)", got, err)
				}
				return
			}
			raw := `{"version":1,"url":"` + tt.cfg.URL + `","token":"` + tt.cfg.Token + `","cert_sha256":"` + tt.cfg.CertSHA256 + `","generation":1}`
			if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := loadAudioEndpoint(path); err == nil {
				t.Fatal("expected invalid endpoint to be rejected")
			}
		})
	}
}

func TestStreamPinnedTLS(t *testing.T) {
	token, err := wintransport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, pin, err := wintransport.GenerateSelfSignedCert("cove-audio-test", []string{"127.0.0.1"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	srvTLS, err := wintransport.ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []int{204, 302, 307, 403} {
		srv := httptest.NewUnstartedServer(wintransport.RequireBearerAuth(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "POST" || r.URL.Path != "/audio" || r.Header.Get("Content-Type") != "application/octet-stream" || len(r.TransferEncoding) != 1 || r.TransferEncoding[0] != "chunked" {
				t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != "12345678" {
				t.Errorf("audio = %q, %v", data, err)
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(status)
		})))
		srv.TLS = srvTLS
		srv.StartTLS()
		cfg := wintransport.EndpointConfig{
			Version:    1,
			URL:        srv.URL,
			Token:      token,
			CertSHA256: pin,
			Generation: 1,
		}
		err := stream(t.Context(), cfg, func(ctx context.Context, w io.Writer) error {
			_, err := io.WriteString(w, "12345678")
			return err
		})
		srv.Close()
		if (err == nil) != (status == 204) || err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

func TestStreamCancelAndWrongPin(t *testing.T) {
	token, err := wintransport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, pin, err := wintransport.GenerateSelfSignedCert("cove-audio-test", []string{"127.0.0.1"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	srvTLS, err := wintransport.ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	srv := httptest.NewUnstartedServer(wintransport.RequireBearerAuth(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancel()
		io.Copy(io.Discard, r.Body)
	})))
	srv.TLS = srvTLS
	srv.StartTLS()
	defer srv.Close()

	cfg := wintransport.EndpointConfig{Version: 1, URL: srv.URL, Token: token, CertSHA256: pin, Generation: 1}
	err = stream(ctx, cfg, func(ctx context.Context, w io.Writer) error {
		<-ctx.Done()
		return ctx.Err()
	})
	if err == nil || strings.Contains(err.Error(), token) || ctx.Err() != context.Canceled {
		t.Fatalf("stream: %v, context: %v", err, ctx.Err())
	}

	// Wrong certificate pin must fail closed.
	wrongPinCfg := cfg
	wrongPinCfg.CertSHA256 = strings.Repeat("0", wintransport.CertPinHexLen)
	if wrongPinCfg.CertSHA256 == pin {
		wrongPinCfg.CertSHA256 = strings.Repeat("1", wintransport.CertPinHexLen)
	}
	if err := stream(t.Context(), wrongPinCfg, func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "1234")
		return err
	}); err == nil {
		t.Fatal("expected wrong pin audio stream to fail")
	}
}
