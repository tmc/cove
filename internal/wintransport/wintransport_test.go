package wintransport

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPinnedTLSAndBearerAuth(t *testing.T) {
	certPEM, keyPEM, pin, err := GenerateSelfSignedCert("cove-test", []string{"127.0.0.1"}, time.Hour)
	if err != nil {
		t.Fatalf("GenerateSelfSignedCert: %v", err)
	}
	srvTLS, err := ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("ServerTLSConfig: %v", err)
	}
	token, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken: %v", err)
	}

	srv := httptest.NewUnstartedServer(RequireBearerAuth(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})))
	srv.TLS = srvTLS
	srv.StartTLS()
	defer srv.Close()

	cfg := EndpointConfig{
		Version:    EndpointConfigVersion,
		URL:        srv.URL,
		Token:      token,
		CertSHA256: pin,
		Generation: 1,
	}
	client, err := cfg.NewHTTPClient(nil)
	if err != nil {
		t.Fatalf("NewHTTPClient: %v", err)
	}
	resp, err := client.Get(cfg.BaseURL() + "/status")
	if err != nil {
		t.Fatalf("pinned GET failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	if resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 {
		t.Fatalf("expected TLS 1.3 connection, got %+v", resp.TLS)
	}

	// Wrong certificate pin must fail closed.
	wrongPin := strings.Repeat("a", CertPinHexLen)
	if wrongPin == pin {
		wrongPin = strings.Repeat("b", CertPinHexLen)
	}
	badPinCfg := cfg
	badPinCfg.CertSHA256 = wrongPin
	badPinClient, err := badPinCfg.NewHTTPClient(nil)
	if err != nil {
		t.Fatalf("NewHTTPClient(badPin): %v", err)
	}
	if resp, err := badPinClient.Get(cfg.BaseURL() + "/status"); err == nil {
		resp.Body.Close()
		t.Fatal("expected wrong pin to fail TLS handshake")
	}

	// Wrong Bearer token must be rejected with 401.
	badTokCfg := cfg
	badTokCfg.Token = strings.Repeat("f", 64)
	badTokClient, err := badTokCfg.NewHTTPClient(nil)
	if err != nil {
		t.Fatalf("NewHTTPClient(badTok): %v", err)
	}
	resp, err = badTokClient.Get(cfg.BaseURL() + "/status")
	if err != nil {
		t.Fatalf("bad token request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("bad token status = %d, want 401", resp.StatusCode)
	}

	// Token in query string must be rejected with 400.
	resp, err = client.Get(cfg.BaseURL() + "/status?token=" + token)
	if err != nil {
		t.Fatalf("query token request failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("query token status = %d, want 400", resp.StatusCode)
	}
}

func TestTLSCertFiles(t *testing.T) {
	dir := t.TempDir()
	crt, key := filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	ensure := func() error { _, _, _, err := EnsureTLSCertFiles(crt, key, "test", nil); return err }
	if err := ensure(); err != nil {
		t.Fatal(err)
	}
	if err := ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	if err := ensure(); err == nil {
		t.Fatal("replaced incomplete keypair")
	}
	if err := os.Mkdir(key, 0700); err != nil {
		t.Fatal(err)
	}
	if err := ensure(); err == nil {
		t.Fatal("ignored key read failure")
	}
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, pin, err := GenerateSelfSignedCert("test", nil, time.Nanosecond)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(crt, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(key, keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := ensure(); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired pair: %v", err)
	}
	cfg, err := ClientTLSConfig(pin)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.VerifyPeerCertificate(pair.Certificate, nil); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired peer: %v", err)
	}
}

func TestInvalidPin(t *testing.T) {
	if _, err := ClientTLSConfig("not-a-pin"); err == nil {
		t.Fatal("expected invalid pin error")
	}
	if _, err := ClientTLSConfig(""); err == nil {
		t.Fatal("expected empty pin error")
	}
}

func TestEndpointConfigValidation(t *testing.T) {
	validToken := strings.Repeat("a1", 32)
	validPin := strings.Repeat("b2", 32)
	tests := []struct {
		name    string
		cfg     EndpointConfig
		wantErr bool
	}{
		{
			name:    "valid",
			cfg:     EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: validToken, CertSHA256: validPin, Generation: 1},
			wantErr: false,
		},
		{
			name:    "plaintext http rejected",
			cfg:     EndpointConfig{Version: 1, URL: "http://192.168.64.1:49191", Token: validToken, CertSHA256: validPin, Generation: 1},
			wantErr: true,
		},
		{
			name:    "token in URL path rejected",
			cfg:     EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191/" + validToken, Token: validToken, CertSHA256: validPin, Generation: 1},
			wantErr: true,
		},
		{
			name:    "short token rejected",
			cfg:     EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: "abcd", CertSHA256: validPin, Generation: 1},
			wantErr: true,
		},
		{
			name:    "bad pin rejected",
			cfg:     EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: validToken, CertSHA256: "short", Generation: 1},
			wantErr: true,
		},
		{
			name:    "zero generation rejected",
			cfg:     EndpointConfig{Version: 1, URL: "https://192.168.64.1:49191", Token: validToken, CertSHA256: validPin, Generation: 0},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDisplayAndAgentRotation(t *testing.T) {
	vmDir := t.TempDir()
	ep1, _, _, err := EnsureDisplayEndpoint(vmDir, "https://192.168.64.1:49191")
	if err != nil {
		t.Fatalf("EnsureDisplayEndpoint: %v", err)
	}
	if ep1.Generation != 1 {
		t.Fatalf("generation = %d, want 1", ep1.Generation)
	}
	ep2, _, _, err := RotateDisplayEndpoint(vmDir, "https://192.168.64.1:49191")
	if err != nil {
		t.Fatalf("RotateDisplayEndpoint: %v", err)
	}
	if ep2.Generation != 2 {
		t.Fatalf("rotated generation = %d, want 2", ep2.Generation)
	}
	if ep2.Token == ep1.Token || ep2.CertSHA256 == ep1.CertSHA256 {
		t.Fatal("rotation did not replace token and certificate pin")
	}

	// Read via os.Root
	root, err := os.OpenRoot(vmDir)
	if err != nil {
		t.Fatalf("OpenRoot: %v", err)
	}
	defer root.Close()
	got, err := ReadEndpointConfigRoot(root, DisplayEndpointFile)
	if err != nil {
		t.Fatalf("ReadEndpointConfigRoot: %v", err)
	}
	if got != ep2 {
		t.Fatalf("ReadEndpointConfigRoot = %+v, want %+v", got, ep2)
	}

	// Agent credentials must be distinct between daemon and user and rotate cleanly.
	creds1, err := EnsureAgentCredentials(vmDir)
	if err != nil {
		t.Fatalf("EnsureAgentCredentials: %v", err)
	}
	if creds1.Daemon.Token == creds1.User.Token || creds1.Daemon.CertSHA256 == creds1.User.CertSHA256 {
		t.Fatal("daemon and user credentials must be distinct")
	}
	creds2, err := RotateAgentCredentials(vmDir)
	if err != nil {
		t.Fatalf("RotateAgentCredentials: %v", err)
	}
	if creds2.Daemon.Token == creds1.Daemon.Token || creds2.Daemon.CertSHA256 == creds1.Daemon.CertSHA256 {
		t.Fatal("daemon credentials did not rotate")
	}
	if creds2.User.Token == creds1.User.Token || creds2.User.CertSHA256 == creds1.User.CertSHA256 {
		t.Fatal("user credentials did not rotate")
	}

	// Rotation required marker roundtrip.
	if err := WriteRotationRequired(vmDir, RotationRequired{ParentVM: "win-parent", Reason: "clone"}); err != nil {
		t.Fatalf("WriteRotationRequired: %v", err)
	}
	state, err := ReadRotationRequired(vmDir)
	if err != nil || state == nil || state.ParentVM != "win-parent" {
		t.Fatalf("ReadRotationRequired = %+v, %v", state, err)
	}
	if err := ClearRotationRequired(vmDir); err != nil {
		t.Fatalf("ClearRotationRequired: %v", err)
	}
	if state, err := ReadRotationRequired(vmDir); err != nil || state != nil {
		t.Fatalf("after clear: state = %+v, err = %v", state, err)
	}

	// Check file permissions are 0600.
	for _, p := range []string{
		DisplayEndpointPath(vmDir),
		AgentTokenPath(vmDir, AgentRoleDaemon),
		AgentTokenPath(vmDir, AgentRoleUser),
		filepath.Join(vmDir, "tls", "display.key"),
	} {
		info, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", p, info.Mode().Perm())
		}
	}
}

func TestRedactTextAndError(t *testing.T) {
	tok := strings.Repeat("ab", 32)
	raw := "Authorization: Bearer " + tok +
		" url=https://192.168.64.1:49191/" + tok +
		" q=https://host/p?token=" + tok +
		" DefaultPassword=MySecret123!" +
		" -----BEGIN EC PRIVATE KEY-----\nSUPERSECRETKEY\n-----END EC PRIVATE KEY-----"
	got := RedactText(raw, "ExtraSecretVal")
	for _, leak := range []string{tok, "MySecret123!", "SUPERSECRETKEY"} {
		if strings.Contains(got, leak) {
			t.Fatalf("redacted text leaked %q:\n%s", leak, got)
		}
	}
	err := RedactError(errors.New("failed with Bearer "+tok), tok)
	if strings.Contains(err.Error(), tok) {
		t.Fatalf("RedactError leaked token: %v", err)
	}
}

func TestRedactCancellation(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		err := RedactError(errors.Join(errors.New("Bearer x!@#$%&*,secret"), cause))
		if !errors.Is(err, cause) || strings.Contains(err.Error(), "secret") {
			t.Errorf("redaction = %v", err)
		}
	}
}
