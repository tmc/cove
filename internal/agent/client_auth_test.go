package agent

import (
	"context"
	"crypto/subtle"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"connectrpc.com/connect"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/h2c"

	pb "github.com/tmc/cove/proto/agentpb"
	"github.com/tmc/cove/proto/agentpbconnect"
)

type authTestAgentServer struct {
	agentpbconnect.UnimplementedAgentHandler
	agentpbconnect.UnimplementedUserAgentHandler
}

func (authTestAgentServer) Ping(_ context.Context, _ *connect.Request[pb.PingRequest]) (*connect.Response[pb.PingResponse], error) {
	return connect.NewResponse(&pb.PingResponse{Version: "test-auth"}), nil
}

func (authTestAgentServer) UserExec(_ context.Context, _ *connect.Request[pb.ExecRequest]) (*connect.Response[pb.ExecResponse], error) {
	return connect.NewResponse(&pb.ExecResponse{Stdout: []byte("user-ok")}), nil
}

func startBearerTestServer(t *testing.T, token string) (string, func()) {
	t.Helper()
	mux := http.NewServeMux()
	p1, h1 := agentpbconnect.NewAgentHandler(authTestAgentServer{})
	mux.Handle(p1, h1)
	p2, h2 := agentpbconnect.NewUserAgentHandler(authTestAgentServer{})
	mux.Handle(p2, h2)

	authHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, got, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h2c.NewHandler(authHandler, &http2.Server{})}
	go srv.Serve(lis)
	t.Cleanup(func() { srv.Close() })
	return lis.Addr().String(), func() { srv.Close() }
}

func TestBearerTokenClientFailClosedOnEmptyToken(t *testing.T) {
	dial := func(ctx context.Context) (net.Conn, error) {
		return nil, context.Canceled
	}
	for _, tok := range []string{"", "   ", "\n"} {
		if _, err := NewAgentClientWithBearerToken(dial, tok); err == nil {
			t.Fatalf("NewAgentClientWithBearerToken(%q) succeeded, want error", tok)
		}
		if _, err := NewUserAgentClientWithBearerToken(dial, tok); err == nil {
			t.Fatalf("NewUserAgentClientWithBearerToken(%q) succeeded, want error", tok)
		}
	}
}

func TestBearerTokenClientAuthAndReconnect(t *testing.T) {
	const daemonToken = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	const userToken = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	daemonAddr, _ := startBearerTestServer(t, daemonToken)
	userAddr, _ := startBearerTestServer(t, userToken)

	var dials atomic.Int32
	var lastConn atomic.Pointer[net.Conn]
	dialDaemon := func(ctx context.Context) (net.Conn, error) {
		dials.Add(1)
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", daemonAddr)
		if err == nil {
			lastConn.Store(&conn)
		}
		return conn, err
	}

	// Tokenless client must be rejected.
	unauth, err := NewAgentClientWithDial(dialDaemon)
	if err != nil {
		t.Fatal(err)
	}
	defer unauth.Close()
	if _, err := unauth.Ping(context.Background()); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("unauthenticated Ping err = %v (code %v), want unauthenticated", err, connect.CodeOf(err))
	}

	// Authenticated daemon client succeeds and preserves token across reconnect.
	client, err := NewAgentClientWithBearerToken(dialDaemon, daemonToken)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	v, err := client.Ping(context.Background())
	if err != nil || v != "test-auth" {
		t.Fatalf("Ping #1 = (%q, %v), want (test-auth, nil)", v, err)
	}
	before := dials.Load()
	if c := lastConn.Load(); c != nil {
		_ = (*c).Close()
	}
	client.transport.CloseIdleConnections()
	v, err = client.Ping(context.Background())
	if err != nil || v != "test-auth" {
		t.Fatalf("Ping #2 after reconnect = (%q, %v), want (test-auth, nil)", v, err)
	}
	if dials.Load() <= before {
		t.Fatalf("expected reconnect dial, dials stayed at %d", dials.Load())
	}

	// Wrong token (daemon token against user server) must be rejected.
	wrongUser, err := NewUserAgentClientWithBearerToken(func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", userAddr)
	}, daemonToken)
	if err != nil {
		t.Fatal(err)
	}
	defer wrongUser.Close()
	if _, err := wrongUser.UserExec(context.Background(), []string{"echo"}, nil, ""); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("cross-token UserExec err = %v (code %v), want unauthenticated", err, connect.CodeOf(err))
	}

	// Valid user token succeeds.
	userClient, err := NewUserAgentClientWithBearerToken(func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", userAddr)
	}, userToken)
	if err != nil {
		t.Fatal(err)
	}
	defer userClient.Close()
	resp, err := userClient.UserExec(context.Background(), []string{"echo"}, nil, "")
	if err != nil || string(resp.GetStdout()) != "user-ok" {
		t.Fatalf("UserExec = (%q, %v), want (user-ok, nil)", string(resp.GetStdout()), err)
	}
}
