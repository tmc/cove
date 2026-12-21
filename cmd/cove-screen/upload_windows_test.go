package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestFileUploadHTTPStatus(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "data.bin")
			if err := os.WriteFile(path, []byte("payload"), 0600); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			old := transferRoot
			transferRoot = root
			defer func() { transferRoot = old }()
			reports := make(chan string, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/file/data":
					b, err := io.ReadAll(r.Body)
					if err != nil || string(b) != "payload" {
						t.Errorf("payload = %q, %v", b, err)
					}
					w.WriteHeader(status)
				case "/file/status":
					reports <- r.URL.Query().Get("status")
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
					w.WriteHeader(404)
				}
			}))
			defer server.Close()
			uploadFileToHost(context.Background(), server.Client(), server.URL, "t", path)
			select {
			case report := <-reports:
				if status == 200 || report != "err-upload" {
					t.Fatalf("unexpected upload report %q for %d", report, status)
				}
			default:
				if status != 200 {
					t.Fatal("missing failed-upload report")
				}
			}
		})
	}
}
