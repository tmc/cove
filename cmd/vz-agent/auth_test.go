package main

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"

	"github.com/tmc/cove/internal/wintransport"
	pb "github.com/tmc/cove/proto/agentpb"
	"github.com/tmc/cove/proto/agentpbconnect"
)

func TestLoadAuthTokenFile(t *testing.T) {
	valid := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tests := []struct {
		name    string
		content string
		missing bool
		want    string
		wantErr bool
	}{
		{name: "valid hex with newline", content: valid + "\n", want: valid},
		{name: "missing file", missing: true, wantErr: true},
		{name: "empty file", content: "\n", wantErr: true},
		{name: "too short", content: "shorttoken", wantErr: true},
		{name: "internal space", content: valid[:16] + " " + valid[16:], wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token")
			if !tt.missing {
				if err := os.WriteFile(path, []byte(tt.content), 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := loadAuthTokenFile(path)
			if (err != nil) != tt.wantErr {
				t.Fatalf("loadAuthTokenFile() err = %v, wantErr %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("loadAuthTokenFile() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestResolveAgentAuthTokenPolicy(t *testing.T) {
	valid := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	tokenPath := filepath.Join(t.TempDir(), "agent.token")
	if err := os.WriteFile(tokenPath, []byte(valid+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS == "windows" {
		if _, err := resolveAgentAuthToken("", ""); err == nil {
			t.Fatal("expected windows default TCP listener to fail closed without token file")
		}
	} else {
		got, err := resolveAgentAuthToken("", "")
		if err != nil || got != "" {
			t.Fatalf("unix vsock resolveAgentAuthToken(\"\", \"\") = (%q, %v), want (\"\", nil)", got, err)
		}
	}

	if _, err := resolveAgentAuthToken("127.0.0.1:1024", ""); err == nil {
		t.Fatal("expected TCP listener to fail closed without token file")
	}

	got, err := resolveAgentAuthToken("127.0.0.1:1024", tokenPath)
	if err != nil || got != valid {
		t.Fatalf("resolveAgentAuthToken(tcp, file) = (%q, %v), want (%q, nil)", got, err, valid)
	}
}

func TestRequireBearerAuth(t *testing.T) {
	const token = "0123456789abcdef0123456789abcdef"
	okHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	tests := []struct {
		name       string
		configured string
		header     string
		wantCode   int
	}{
		{name: "empty configured fails closed", configured: "", header: "Bearer " + token, wantCode: http.StatusUnauthorized},
		{name: "missing header", configured: token, header: "", wantCode: http.StatusUnauthorized},
		{name: "wrong scheme", configured: token, header: "Basic " + token, wantCode: http.StatusUnauthorized},
		{name: "wrong token", configured: token, header: "Bearer wrong", wantCode: http.StatusUnauthorized},
		{name: "valid token", configured: token, header: "Bearer " + token, wantCode: http.StatusOK},
		{name: "case insensitive scheme", configured: token, header: "bearer " + token, wantCode: http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := requireBearerAuth(tt.configured, okHandler)
			req := httptest.NewRequest(http.MethodPost, "/", nil)
			if tt.header != "" {
				req.Header.Set("Authorization", tt.header)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != tt.wantCode {
				t.Fatalf("status = %d, want %d", rec.Code, tt.wantCode)
			}
		})
	}
}

func TestAgentHTTPHandlerBearerAuthGRPC(t *testing.T) {
	const token = "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	handler, err := newAgentHTTPHandler("daemon", "127.0.0.1:0", token)
	if err != nil {
		t.Fatalf("newAgentHTTPHandler: %v", err)
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go srv.Serve(lis)
	t.Cleanup(func() { srv.Close() })

	newTransport := func(authHeader string) http.RoundTripper {
		base := &http2.Transport{
			AllowHTTP: true,
			DialTLSContext: func(ctx context.Context, network, addr string, _ *tls.Config) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, addr)
			},
		}
		t.Cleanup(base.CloseIdleConnections)
		if authHeader == "" {
			return base
		}
		return roundTripFunc(func(req *http.Request) (*http.Response, error) {
			clone := req.Clone(req.Context())
			clone.Header.Set("Authorization", authHeader)
			return base.RoundTrip(clone)
		})
	}

	url := "http://" + lis.Addr().String()
	unauth := agentpbconnect.NewAgentClient(&http.Client{Transport: newTransport("")}, url, connect.WithGRPC())
	if _, err := unauth.Ping(context.Background(), connect.NewRequest(&pb.PingRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated Ping err = %v (code %v), want unauthenticated", err, connect.CodeOf(err))
	}

	wrong := agentpbconnect.NewAgentClient(&http.Client{Transport: newTransport("Bearer wrong")}, url, connect.WithGRPC())
	if _, err := wrong.Ping(context.Background(), connect.NewRequest(&pb.PingRequest{})); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("wrong-token Ping err = %v (code %v), want unauthenticated", err, connect.CodeOf(err))
	}

	authed := agentpbconnect.NewAgentClient(&http.Client{Transport: newTransport("Bearer " + token)}, url, connect.WithGRPC())
	resp, err := authed.Ping(context.Background(), connect.NewRequest(&pb.PingRequest{}))
	if err != nil {
		t.Fatalf("authenticated Ping: %v", err)
	}
	if resp.Msg.GetTimestamp() == nil {
		t.Fatal("missing timestamp")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAgentPinnedTLSAndBearerAuth(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "agent.crt")
	keyPath := filepath.Join(dir, "agent.key")
	_, _, pin, err := wintransport.RotateTLSCertFiles(certPath, keyPath, "cove-vz-agent-test", []string{"127.0.0.1"})
	if err != nil {
		t.Fatalf("RotateTLSCertFiles: %v", err)
	}
	tlsCfg, err := resolveAgentTLSConfig("127.0.0.1:0", certPath, keyPath)
	if err != nil {
		t.Fatalf("resolveAgentTLSConfig: %v", err)
	}
	const token = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	handler, err := newAgentHTTPHandlerWithTLS("daemon", "127.0.0.1:0", token, true)
	if err != nil {
		t.Fatalf("newAgentHTTPHandlerWithTLS: %v", err)
	}
	rawLis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	lis := tls.NewListener(rawLis, tlsCfg)
	srv := &http.Server{Handler: handler, TLSConfig: tlsCfg}
	go srv.Serve(lis)
	t.Cleanup(func() { srv.Close() })

	// Valid pinned TLS 1.3 + Bearer token succeeds.
	clientTLS, err := wintransport.ClientTLSConfig(pin)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS.NextProtos = []string{"h2"}
	tr := &http2.Transport{TLSClientConfig: clientTLS}
	t.Cleanup(tr.CloseIdleConnections)
	authed := agentpbconnect.NewAgentClient(&http.Client{Transport: wintransport.BearerTransport(tr, token)}, "https://"+rawLis.Addr().String(), connect.WithGRPC())
	if _, err := authed.Ping(context.Background(), connect.NewRequest(&pb.PingRequest{})); err != nil {
		t.Fatalf("pinned TLS Ping failed: %v", err)
	}

	// Wrong certificate pin must fail TLS handshake.
	badPinTLS, err := wintransport.ClientTLSConfig("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if err != nil {
		t.Fatal(err)
	}
	badPinTLS.NextProtos = []string{"h2"}
	badTr := &http2.Transport{TLSClientConfig: badPinTLS}
	t.Cleanup(badTr.CloseIdleConnections)
	badPinClient := agentpbconnect.NewAgentClient(&http.Client{Transport: wintransport.BearerTransport(badTr, token)}, "https://"+rawLis.Addr().String(), connect.WithGRPC())
	if _, err := badPinClient.Ping(context.Background(), connect.NewRequest(&pb.PingRequest{})); err == nil {
		t.Fatal("expected wrong pin Ping to fail")
	}

	// Missing key file fails closed when cert is provided.
	if _, err := resolveAgentTLSConfig("127.0.0.1:0", certPath, ""); err == nil {
		t.Fatal("expected missing key file to fail closed")
	}
}
