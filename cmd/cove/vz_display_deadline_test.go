package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type vzShortReadDeadline struct {
	http.ResponseWriter
	deadline chan time.Duration
}

func (w vzShortReadDeadline) SetReadDeadline(d time.Time) error {
	w.deadline <- time.Until(d)
	return http.NewResponseController(w.ResponseWriter).SetReadDeadline(time.Now().Add(30 * time.Millisecond))
}

func TestVZDisplayFileReadDeadline(t *testing.T) {
	for _, mode := range []string{"push", "pull"} {
		t.Run(mode, func(t *testing.T) {
			s := newVZDisplayServer(testVZDisplayToken)
			defer s.close()
			s.session = "session"
			s.frameTime = time.Now()
			s.stagingDir = t.TempDir()
			path := "/file/push?path=C:%5CCove%5Cfiles%5Ca.bin"
			if mode == "pull" {
				s.transfers["t"] = &vzFileTransfer{id: "t", mode: "pull", session: "session", done: make(chan error, 1)}
				path = "/file/data?id=t"
			}
			deadline := make(chan time.Duration, 1)
			finished := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(finished)
				s.handler().ServeHTTP(vzShortReadDeadline{w, deadline}, r)
			}))
			defer server.Close()
			conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			conn.SetDeadline(time.Now().Add(3 * time.Second))
			if _, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: test\r\nAuthorization: Bearer %s\r\nContent-Length: 10\r\nX-Session: session\r\n\r\nab", path, testVZDisplayToken); err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", resp.StatusCode)
			}
			<-finished
			select {
			case d := <-deadline:
				if d < 64*time.Second || d > 65*time.Second {
					t.Fatalf("read deadline = %v, want 65s", d)
				}
			default:
				t.Fatal("no body read deadline")
			}
			if s.stagedBytes != 0 || s.activeTransfers != 0 {
				t.Fatalf("leaked bytes=%d slots=%d", s.stagedBytes, s.activeTransfers)
			}
			files, err := os.ReadDir(s.stagingDir)
			if err != nil || len(files) != 0 {
				t.Fatalf("staged files = %v, error %v", files, err)
			}
		})
	}
}
