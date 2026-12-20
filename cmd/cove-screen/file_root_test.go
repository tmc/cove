package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTransferNameValidation(t *testing.T) {
	for _, tt := range []struct {
		name  string
		valid bool
	}{
		{"document.txt", true}, {"sub/document.txt", true}, {"日本語.txt", true},
		{"../escape", false}, {`sub\..\escape`, false}, {".", false},
		{"document:stream", false}, {"name\x00", false}, {"document.", false}, {"document ", false},
		{"NUL", false}, {"con.txt", false}, {"sub/COM1.dat", false}, {"LPT9", false},
		{"CONIN$", false}, {"CONOUT$", false}, {"CLOCK$.dat", false},
		{"con .txt", false}, {"com¹.txt", false}, {"sub/LPT²", false}, {"COM³", false},
		{"sub//file", false}, {`sub\\file`, false}, {"sub/./file", false}, {"sub/", false},
		{"line\nbreak", false}, {"a?b", false}, {"a\xff", false},
		{"COM10.txt", true}, {"sub/.hidden", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := validateTransferName(tt.name); (err == nil) != tt.valid {
				t.Fatalf("validate = %v, valid = %v", err, tt.valid)
			}
		})
	}
}

func TestTransferRootPaths(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, path := range []string{
		filepath.Join(t.TempDir(), "outside"), "relative", root.Name(),
		root.Name() + "/sub/../file", root.Name() + "/./file", root.Name() + "//file",
	} {
		if _, err := transferName(root, path); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	name, err := transferName(root, filepath.Join(root.Name(), "sub", "document"))
	if err != nil || name != filepath.Join("sub", "document") {
		t.Fatalf("name = %q, %v", name, err)
	}
}

func TestTransferRootSymlinkEscape(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "original"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink(outside, "escape"); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlink creation unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if f, err := root.Open("escape/original"); err == nil {
		f.Close()
		t.Fatal("read escaped root")
	}
	data := "new"
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	if _, err := receiveFile(root, "escape/original", strings.NewReader(data), sum); err == nil {
		t.Fatal("write escaped root")
	}
	got, err := os.ReadFile(filepath.Join(outside, "original"))
	if err != nil || string(got) != "keep" {
		t.Fatalf("outside contents = %q, %v", got, err)
	}
}

func TestOpenTransferRootIsolation(t *testing.T) {
	out := t.TempDir()
	tr, err := openTransferRoot(out)
	if err != nil {
		t.Fatal(err)
	}
	defer tr.Close()

	wantDir := filepath.Join(out, "files")
	if tr.Name() != wantDir {
		t.Fatalf("transfer root = %q, want %q", tr.Name(), wantDir)
	}

	for _, forbidden := range []string{
		filepath.Join(out, "PUSH.URL"),
		filepath.Join(out, "screen-20260101T000000.log"),
		filepath.Join(out, "agents", "deadbeef", "screen.exe"),
		filepath.Join(out, "files", "..", "PUSH.URL"),
	} {
		if _, err := transferName(tr, forbidden); err == nil {
			t.Fatalf("transferName accepted forbidden path %q", forbidden)
		}
	}

	name, err := transferName(tr, filepath.Join(out, "files", "nested", "doc.txt"))
	if err != nil || name != filepath.Join("nested", "doc.txt") {
		t.Fatalf("transferName = %q, %v", name, err)
	}
}

func TestReadPushURL(t *testing.T) {
	for _, tt := range []struct {
		name    string
		setup   func(t *testing.T, dir string)
		want    string
		wantErr bool
	}{
		{
			name: "valid trimmed",
			setup: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "PUSH.URL"), []byte("  http://127.0.0.1:8080/0123456789abcdef0123456789ABCDEF  \n"), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			want: "http://127.0.0.1:8080/0123456789abcdef0123456789ABCDEF",
		},
		{
			name: "short token",
			setup: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "PUSH.URL"), []byte("http://127.0.0.1/abcd"), 0600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
		{
			name:    "missing",
			setup:   func(t *testing.T, dir string) {},
			wantErr: true,
		},
		{
			name: "empty",
			setup: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "PUSH.URL"), []byte(" \t\r\n "), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
		{
			name: "oversized",
			setup: func(t *testing.T, dir string) {
				if err := os.WriteFile(filepath.Join(dir, "PUSH.URL"), []byte(strings.Repeat("a", maxPushURLSize+1)), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
		{
			name: "directory",
			setup: func(t *testing.T, dir string) {
				if err := os.Mkdir(filepath.Join(dir, "PUSH.URL"), 0o700); err != nil {
					t.Fatal(err)
				}
			},
			wantErr: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			tt.setup(t, dir)
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			got, err := readPushURL(root)
			if (err != nil) != tt.wantErr {
				t.Fatalf("readPushURL() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("readPushURL() = %q, want %q", got, tt.want)
			}
		})
	}

	t.Run("symlink escape rejected", func(t *testing.T) {
		outside := t.TempDir()
		target := filepath.Join(outside, "secret.url")
		if err := os.WriteFile(target, []byte("http://evil.example/tok"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		if err := root.Symlink(target, "PUSH.URL"); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("symlink creation unavailable: %v", err)
			}
			t.Fatal(err)
		}
		if _, err := readPushURL(root); err == nil {
			t.Fatal("readPushURL followed symlink outside root")
		}
	})
}
