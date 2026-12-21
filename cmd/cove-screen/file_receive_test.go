package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
)

func TestReceiveFile(t *testing.T) {
	for _, tt := range []struct {
		name      string
		data      string
		badHash   bool
		readError bool
	}{
		{"replace", "new", false, false},
		{"empty", "", false, false},
		{"two mib", strings.Repeat("x", 2<<20), false, false},
		{"bad hash", "new", true, false},
		{"interrupted", "partial", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			path := filepath.Join(dir, "document")
			if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			sum := fmt.Sprintf("%x", sha256.Sum256([]byte(tt.data)))
			if tt.badHash {
				sum = strings.Repeat("0", 64)
			}
			var src io.Reader = strings.NewReader(tt.data)
			if tt.readError {
				src = io.MultiReader(src, iotest.ErrReader(io.ErrUnexpectedEOF))
			}
			gotSum, err := receiveFile(root, "document", src, sum)
			wantErr := tt.badHash || tt.readError
			if (err != nil) != wantErr {
				t.Fatalf("receive error = %v", err)
			}
			if !wantErr && gotSum != sum {
				t.Fatalf("digest = %q, want %q", gotSum, sum)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			want := tt.data
			if wantErr {
				want = "original"
			}
			if string(got) != want {
				t.Fatal("destination contents differ")
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 {
				t.Fatalf("temporary files left: %v, %v", entries, err)
			}
		})
	}
}

func TestReceiveFileRenameFailure(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	path := filepath.Join(dir, "destination")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(path, "original")
	if err := os.WriteFile(marker, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	data := "new"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	if _, err := receiveFile(root, "destination", strings.NewReader(data), sum); err == nil {
		t.Fatal("replaced a nonempty directory")
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "keep" {
		t.Fatalf("original = %q, %v", got, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left: %v, %v", entries, err)
	}
}
