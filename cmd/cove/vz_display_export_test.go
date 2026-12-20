package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVZExportAtomicReplacement(t *testing.T) {
	for _, tt := range []struct {
		name    string
		data    string
		size    int64
		badHash bool
		cancel  bool
		wantErr bool
	}{
		{"valid", "new", 3, false, false, false},
		{"empty", "", 0, false, false, false},
		{"two mib", strings.Repeat("x", 2<<20), 2 << 20, false, false, false},
		{"hash mismatch", "new", 3, true, false, true},
		{"short", "new", 4, false, false, true},
		{"long", "new", 2, false, false, true},
		{"cancelled", "new", 3, false, true, true},
		{"over limit", "", vzMaxFileTransfer + 1, false, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if err := root.WriteFile("document", []byte("original"), 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.cancel {
				cancel()
			}
			digest := fmt.Sprintf("%x", sha256.Sum256([]byte(tt.data)))
			if tt.badHash {
				digest = strings.Repeat("0", 64)
			}
			err = installVZExport(ctx, root, "document", strings.NewReader(tt.data), tt.size, digest)
			if (err != nil) != tt.wantErr {
				t.Fatalf("install error = %v", err)
			}
			got, err := root.ReadFile("document")
			if err != nil {
				t.Fatal(err)
			}
			want := tt.data
			if tt.wantErr {
				want = "original"
			}
			if string(got) != want {
				t.Fatal("destination contents differ")
			}
			entries, err := os.ReadDir(root.Name())
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("temporary files left: %v", entries)
			}
		})
	}
}

func TestVZExportSymlinkEscape(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	outside := t.TempDir()
	if err := root.Symlink(outside, "escape"); err != nil {
		t.Fatal(err)
	}
	data := "must stay inside"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	if err := installVZExport(context.Background(), root, "escape/document", strings.NewReader(data), int64(len(data)), digest); err == nil {
		t.Fatal("symlink escape accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "document")); !os.IsNotExist(err) {
		t.Fatalf("outside file: %v", err)
	}
}

func TestVZExportRootRename(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "export")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	moved := filepath.Join(base, "moved")
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}
	data := "pinned directory"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	if err := installVZExport(context.Background(), root, "document", strings.NewReader(data), int64(len(data)), digest); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(moved, "document"))
	if err != nil || string(got) != data {
		t.Fatalf("pinned file = %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "document")); !os.IsNotExist(err) {
		t.Fatalf("outside file: %v", err)
	}
}

func TestVZExportReplacesSymlinkNotTarget(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	outside := filepath.Join(t.TempDir(), "original")
	if err := os.WriteFile(outside, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(outside, "document"); err != nil {
		t.Fatal(err)
	}
	data := "new"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	if err := installVZExport(context.Background(), root, "document", strings.NewReader(data), int64(len(data)), digest); err != nil {
		t.Fatal(err)
	}
	got, err := root.ReadFile("document")
	if err != nil || string(got) != data {
		t.Fatalf("export = %q, %v", got, err)
	}
	got, err = os.ReadFile(outside)
	if err != nil || string(got) != "original" {
		t.Fatalf("symlink target = %q, %v", got, err)
	}
}

func TestVZExportInterruptedCopy(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("document", []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	data := strings.Repeat("x", 1<<20)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	src := vzCancelExportReader{strings.NewReader(data), cancel}
	if err := installVZExport(ctx, root, "document", src, int64(len(data)), digest); err == nil {
		t.Fatal("interrupted copy succeeded")
	}
	got, err := root.ReadFile("document")
	if err != nil || string(got) != "original" {
		t.Fatalf("destination = %q, %v", got, err)
	}
	entries, err := os.ReadDir(root.Name())
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary files left: %v, %v", entries, err)
	}
}

type vzCancelExportReader struct {
	io.Reader
	cancel context.CancelFunc
}

func (r vzCancelExportReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.cancel()
	return n, err
}
