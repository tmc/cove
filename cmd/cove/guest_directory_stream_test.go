package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	pb "github.com/tmc/cove/proto/agentpb"
)

type directoryExportStream struct {
	messages []*pb.ExecOutput
	err      error
}

func (s *directoryExportStream) Recv() (*pb.ExecOutput, error) {
	if len(s.messages) == 0 {
		if s.err != nil {
			return nil, s.err
		}
		return nil, io.EOF
	}
	msg := s.messages[0]
	s.messages = s.messages[1:]
	return msg, nil
}

type failedDirectoryWriter struct{}

func (failedDirectoryWriter) Write([]byte) (int, error) { return 0, errors.New("host disk full") }

func TestCopyGuestDirectoryStream(t *testing.T) {
	success, failure := int32(0), int32(1)
	tests := []struct {
		name      string
		messages  []*pb.ExecOutput
		streamErr error
		writeErr  bool
		want      string
		wantErr   string
	}{
		{name: "binary", messages: []*pb.ExecOutput{{Data: []byte{0, 255, 1}}, {ExitCode: &success}}, want: string([]byte{0, 255, 1})},
		{name: "stderr separated", messages: []*pb.ExecOutput{{Stream: pb.ExecOutput_STDERR, Data: []byte("warning")}, {Data: []byte("archive")}, {ExitCode: &success}}, want: "archive"},
		{name: "failed tar", messages: []*pb.ExecOutput{{Stream: pb.ExecOutput_STDERR, Data: []byte("permission denied")}, {ExitCode: &failure}}, wantErr: "permission denied"},
		{name: "missing status", messages: []*pb.ExecOutput{{Data: []byte("partial")}}, want: "partial", wantErr: "without exit status"},
		{name: "transport failure", streamErr: errors.New("disconnected"), wantErr: "disconnected"},
		{name: "host full", messages: []*pb.ExecOutput{{Data: []byte("archive")}}, writeErr: true, wantErr: "host disk full"},
		{name: "bounded stderr", messages: []*pb.ExecOutput{{Stream: pb.ExecOutput_STDERR, Data: bytes.Repeat([]byte("x"), 100000)}, {ExitCode: &failure}}, wantErr: "guest tar: exit 1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out bytes.Buffer
			var writer io.Writer = &out
			if tt.writeErr {
				writer = failedDirectoryWriter{}
			}
			err := copyGuestDirectoryStream(writer, &directoryExportStream{messages: tt.messages, err: tt.streamErr})
			if tt.wantErr == "" && err != nil {
				t.Fatal(err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
			if out.String() != tt.want {
				t.Fatalf("output = %q, want %q", out.String(), tt.want)
			}
			if err != nil && len(err.Error()) > 66*1024 {
				t.Fatalf("unbounded diagnostic: %d bytes", len(err.Error()))
			}
		})
	}
}

func TestGuestDirectoryStreamFailurePreservesDestination(t *testing.T) {
	for _, failure := range []error{syscall.ENOSPC, context.Canceled, errors.New("guest tar: source changed")} {
		t.Run(failure.Error(), func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "dest")
			if err := os.Mkdir(dest, 0700); err != nil {
				t.Fatal(err)
			}
			old := filepath.Join(dest, "old")
			if err := os.WriteFile(old, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
			var archive bytes.Buffer
			tw := tar.NewWriter(&archive)
			if err := tw.WriteHeader(&tar.Header{Name: "source/new", Mode: 0600, Size: 3}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write([]byte("new")); err != nil {
				t.Fatal(err)
			}
			if err := tw.Close(); err != nil {
				t.Fatal(err)
			}
			_, err := copyDirectoryToHost(context.Background(), dest, true, func(_ context.Context, w io.Writer) error {
				if _, err := w.Write(archive.Bytes()); err != nil {
					return err
				}
				return failure
			})
			if !errors.Is(err, failure) {
				t.Fatalf("error = %v, want %v", err, failure)
			}
			data, err := os.ReadFile(old)
			if err != nil || string(data) != "old" {
				t.Fatalf("destination changed: %q, %v", data, err)
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 {
				t.Fatalf("staging remains: %v, %v", entries, err)
			}
		})
	}
}

func TestGuestDirectoryExportScript(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "-source with spaces")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "data"), []byte("export"), 0600); err != nil {
		t.Fatal(err)
	}
	// An extended attribute makes macOS tar emit an AppleDouble "._data"
	// entry unless COPYFILE_DISABLE is set.
	if err := exec.Command("/usr/bin/xattr", "-w", "com.example.cove", "v", filepath.Join(source, "data")).Run(); err != nil {
		t.Fatal(err)
	}
	archive, err := exec.Command("/bin/sh", "-c", guestDirectoryExportScript, "test", source).Output()
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "destination")
	if _, err := copyDirectoryToHost(context.Background(), dest, false, func(_ context.Context, w io.Writer) error { _, err := w.Write(archive); return err }); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dest, "data"))
	if err != nil || string(data) != "export" {
		t.Fatalf("export = %q, %v", data, err)
	}
	if entries, err := os.ReadDir(dest); err != nil || len(entries) != 1 {
		t.Fatalf("destination holds %v, %v; want only data", entries, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected staging: %v, %v", entries, err)
	}
}

func TestCopyDirectoryToHostHostileArchive(t *testing.T) {
	t.Setenv("COVE_AGENT_COPY_LIMIT", "1024")
	tarOf := func(t *testing.T, hdrs ...*tar.Header) []byte {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		for _, h := range hdrs {
			if err := tw.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
			tw.Write(bytes.Repeat([]byte("x"), int(h.Size)))
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	tests := []struct {
		name      string
		archive   []byte
		endless   bool
		wantErr   string
		wantSkips string
	}{
		{
			name:    "over copy limit",
			archive: tarOf(t, &tar.Header{Name: "src/big", Mode: 0o644, Size: 2048}),
			wantErr: "copy limit",
		},
		{
			name:    "endless stream",
			archive: tarOf(t, &tar.Header{Name: "src/a", Mode: 0o644, Size: 512}),
			endless: true,
			wantErr: "after its end",
		},
		{
			name:    "escape",
			archive: tarOf(t, &tar.Header{Name: "src/../../escape", Mode: 0o644, Size: 1}),
			wantErr: `contains ".."`,
		},
		{
			name: "symlinks skipped",
			archive: tarOf(t,
				&tar.Header{Name: "src/key", Typeflag: tar.TypeSymlink, Linkname: "/Users/me/.ssh/id_ed25519"},
				&tar.Header{Name: "src/root", Typeflag: tar.TypeSymlink, Linkname: "/"},
				&tar.Header{Name: "src/fifo", Typeflag: tar.TypeFifo},
				&tar.Header{Name: "src/data", Mode: 0o644, Size: 4},
			),
			wantSkips: "skipped 2 symlinks, 1 FIFO",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "dest")
			skips, err := copyDirectoryToHost(context.Background(), dest, false, func(_ context.Context, w io.Writer) error {
				if _, err := w.Write(tt.archive); err != nil {
					return err
				}
				for tt.endless {
					if _, err := w.Write(make([]byte, 64<<10)); err != nil {
						return err
					}
				}
				return nil
			})
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				entries, _ := os.ReadDir(root)
				if len(entries) != 0 {
					t.Fatalf("staging or destination remains: %v", entries)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := skips.String(); got != tt.wantSkips {
				t.Errorf("skips = %q, want %q", got, tt.wantSkips)
			}
			entries, err := os.ReadDir(dest)
			if err != nil || len(entries) != 1 || entries[0].Name() != "data" {
				t.Fatalf("published %v, %v", entries, err)
			}
		})
	}
}

// TestGuestDirectoryExportScriptRealTree runs the export script with the
// host's tar over a tree with links, a long name, a sparse file and a
// read-only directory, so the extractor sees real tar output.
func TestGuestDirectoryExportScriptRealTree(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "source")
	long := filepath.Join(source, strings.Repeat("d", 100), strings.Repeat("f", 100))
	for _, dir := range []string{filepath.Dir(long), filepath.Join(source, "ro")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"plain": "plain", "ro/child": "child", long: "long"}
	for name, body := range files {
		if !filepath.IsAbs(name) {
			name = filepath.Join(source, name)
		}
		if err := os.WriteFile(name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(source, "ro"), 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(filepath.Join(source, "ro"), 0o755) })
	if err := os.Symlink("/etc/passwd", filepath.Join(source, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(source, "plain"), filepath.Join(source, "hard")); err != nil {
		t.Fatal(err)
	}
	sparse, err := os.Create(filepath.Join(source, "sparse"))
	if err != nil {
		t.Fatal(err)
	}
	if err := sparse.Truncate(1 << 20); err != nil {
		t.Fatal(err)
	}
	sparse.Close()

	archive, err := exec.Command("/bin/sh", "-c", guestDirectoryExportScript, "test", source).Output()
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(root, "destination")
	skips, err := copyDirectoryToHost(context.Background(), dest, false, func(_ context.Context, w io.Writer) error { _, err := w.Write(archive); return err })
	if err != nil {
		t.Fatal(err)
	}
	if skips.Symlinks != 1 || skips.Hardlinks != 1 || skips.Total() != 2 {
		t.Errorf("skips = %+v, want 1 symlink and 1 hard link", skips)
	}
	// tar stores the first name of a hard-linked pair as the file.
	var plain int
	for _, name := range []string{"plain", "hard"} {
		if data, err := os.ReadFile(filepath.Join(dest, name)); err == nil && string(data) == "plain" {
			plain++
		}
	}
	if plain != 1 {
		t.Errorf("got %d copies of the hard-linked file, want 1", plain)
	}
	rel, _ := filepath.Rel(source, long)
	for name, want := range map[string]string{rel: "long", "ro/child": "child"} {
		if data, err := os.ReadFile(filepath.Join(dest, name)); err != nil || string(data) != want {
			t.Errorf("%s = %q, %v", name, data, err)
		}
	}
	if fi, err := os.Stat(filepath.Join(dest, "ro")); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("ro: %v, %v; want 0755", fi, err)
	}
	if fi, err := os.Stat(filepath.Join(dest, "sparse")); err != nil || fi.Size() != 1<<20 {
		t.Errorf("sparse: %v, %v", fi, err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "link")); !os.IsNotExist(err) {
		t.Errorf("symlink published: %v", err)
	}
}

func TestCopyDirectoryToHostCancelsSilentGuest(t *testing.T) {
	var archive bytes.Buffer
	tw := tar.NewWriter(&archive)
	if err := tw.WriteHeader(&tar.Header{Name: "src/../../escape", Mode: 0o644}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "dest")
	done := make(chan error, 1)
	go func() {
		_, err := copyDirectoryToHost(context.Background(), dest, false, func(ctx context.Context, w io.Writer) error {
			if _, err := w.Write(archive.Bytes()); err != nil {
				return err
			}
			<-ctx.Done() // a guest that stops writing after a bad entry
			return ctx.Err()
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), `contains ".."`) {
			t.Fatalf("error = %v, want the extraction error", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("copy was not canceled after extraction failed")
	}
}
