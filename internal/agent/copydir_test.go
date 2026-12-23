package agent

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// entry is one tar entry for a test archive. Size defaults to len(Body)
// for regular files.
type entry struct {
	Name     string
	Type     byte
	Mode     int64
	Body     string
	Linkname string
	Size     int64
}

func dirEntry(name string, mode int64) entry { return entry{Name: name, Type: tar.TypeDir, Mode: mode} }
func fileEntry(name string, mode int64, body string) entry {
	return entry{Name: name, Type: tar.TypeReg, Mode: mode, Body: body}
}

func tarBytes(tb testing.TB, entries ...entry) []byte {
	tb.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		size := e.Size
		if e.Type == tar.TypeReg && size == 0 {
			size = int64(len(e.Body))
		}
		hdr := &tar.Header{Name: e.Name, Typeflag: e.Type, Mode: e.Mode, Linkname: e.Linkname, Size: size, Format: tar.FormatPAX}
		if err := tw.WriteHeader(hdr); err != nil {
			tb.Fatalf("write header %q: %v", e.Name, err)
		}
		if e.Body != "" {
			if _, err := tw.Write([]byte(e.Body)); err != nil {
				tb.Fatalf("write body %q: %v", e.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		tb.Fatal(err)
	}
	return buf.Bytes()
}

// sparseTar returns an old-GNU sparse entry 'S' whose stored data is empty
// but whose logical size is realSize: a few hundred bytes on the wire that
// expand to realSize zero bytes on extraction.
func sparseTar(tb testing.TB, name string, realSize int64) []byte {
	tb.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Format: tar.FormatGNU}); err != nil {
		tb.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		tb.Fatal(err)
	}
	b := buf.Bytes()
	blk := b[:512]
	blk[156] = tar.TypeGNUSparse
	copy(blk[483:495], fmt.Sprintf("%011o\x00", realSize)) // realsize
	copy(blk[148:156], "        ")
	var sum int64
	for _, c := range blk {
		sum += int64(c)
	}
	copy(blk[148:156], fmt.Sprintf("%06o\x00 ", sum))
	return b
}

func gzipBytes(tb testing.TB, data []byte) []byte {
	tb.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	zw.Write(data)
	zw.Close()
	return buf.Bytes()
}

func TestExtractGuestDir(t *testing.T) {
	archive := tarBytes(t,
		dirEntry("top/", 0o755),
		fileEntry("top/plain", 0o644, "plain"),
		fileEntry("top/exec", 0o755, "#!/bin/sh"),
		fileEntry("top/setuid", 0o4777, "x"),
		fileEntry("top/setgid", 0o2775, "x"),
		fileEntry("top/sticky", 0o1666, "x"),
		fileEntry("top/zero", 0, "x"),
		dirEntry("top/locked/", 0),
		fileEntry("top/locked/inside", 0o600, "inside"),
		dirEntry("top/wide/", 0o777),
		fileEntry("top/implicit/parent/file", 0o644, "deep"),
		fileEntry("./top/./dot", 0o644, "dot"),
		fileEntry("top//slashes", 0o644, "slashes"),
		entry{Name: "top/empty", Type: tar.TypeReg, Mode: 0o644},
	)
	dir := t.TempDir()
	skips, err := extractGuestDir(dir, bytes.NewReader(archive), 1<<20, 100)
	if err != nil {
		t.Fatal(err)
	}
	if skips.Total() != 0 {
		t.Errorf("skips = %v, want none", skips)
	}
	want := []struct {
		name string
		mode fs.FileMode
		body string
	}{
		{"plain", 0o644, "plain"},
		{"exec", 0o755, "#!/bin/sh"},
		{"setuid", 0o755, "x"},
		{"setgid", 0o755, "x"},
		{"sticky", 0o644, "x"},
		{"zero", 0o644, "x"},
		{"locked", fs.ModeDir | 0o700, ""},
		{"locked/inside", 0o600, "inside"},
		{"wide", fs.ModeDir | 0o755, ""},
		{"implicit/parent/file", 0o644, "deep"},
		{"dot", 0o644, "dot"},
		{"slashes", 0o644, "slashes"},
		{"empty", 0o644, ""},
	}
	for _, w := range want {
		path := filepath.Join(dir, w.name)
		fi, err := os.Lstat(path)
		if err != nil {
			t.Errorf("%s: %v", w.name, err)
			continue
		}
		if fi.Mode() != w.mode {
			t.Errorf("%s: mode = %v, want %v", w.name, fi.Mode(), w.mode)
		}
		if fi.Mode().IsRegular() {
			data, _ := os.ReadFile(path)
			if string(data) != w.body {
				t.Errorf("%s: body = %q, want %q", w.name, data, w.body)
			}
		}
	}
	if _, err := os.Lstat(filepath.Join(dir, "top")); !os.IsNotExist(err) {
		t.Errorf("first path element was not stripped: %v", err)
	}
}

func TestExtractGuestDirSkips(t *testing.T) {
	tests := []struct {
		name  string
		entry entry
		want  CopyDirSkips
	}{
		{"relative symlink", entry{Name: "top/s", Type: tar.TypeSymlink, Linkname: "plain"}, CopyDirSkips{Symlinks: 1}},
		{"absolute symlink", entry{Name: "top/s", Type: tar.TypeSymlink, Linkname: "/Users/me/.ssh/id_ed25519"}, CopyDirSkips{Symlinks: 1}},
		{"escaping symlink", entry{Name: "top/s", Type: tar.TypeSymlink, Linkname: "../../.."}, CopyDirSkips{Symlinks: 1}},
		{"hard link", entry{Name: "top/s", Type: tar.TypeLink, Linkname: "top/plain"}, CopyDirSkips{Hardlinks: 1}},
		{"absolute hard link", entry{Name: "top/s", Type: tar.TypeLink, Linkname: "/etc/passwd"}, CopyDirSkips{Hardlinks: 1}},
		{"char device", entry{Name: "top/s", Type: tar.TypeChar, Mode: 0o666}, CopyDirSkips{Devices: 1}},
		{"block device", entry{Name: "top/s", Type: tar.TypeBlock, Mode: 0o666}, CopyDirSkips{Devices: 1}},
		{"fifo", entry{Name: "top/s", Type: tar.TypeFifo, Mode: 0o666}, CopyDirSkips{FIFOs: 1}},
		{"unknown type", entry{Name: "top/s", Type: 'Z'}, CopyDirSkips{Other: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			archive := tarBytes(t, dirEntry("top/", 0o755), fileEntry("top/plain", 0o644, "plain"), tt.entry)
			dir := t.TempDir()
			skips, err := extractGuestDir(dir, bytes.NewReader(archive), 1<<20, 100)
			if err != nil {
				t.Fatal(err)
			}
			if skips != tt.want {
				t.Errorf("skips = %+v, want %+v", skips, tt.want)
			}
			if !strings.HasPrefix(skips.String(), "skipped 1 ") {
				t.Errorf("String() = %q", skips.String())
			}
			if _, err := os.Lstat(filepath.Join(dir, "s")); !os.IsNotExist(err) {
				t.Errorf("skipped entry was created: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(dir, "plain")); err != nil || string(data) != "plain" {
				t.Errorf("plain = %q, %v", data, err)
			}
		})
	}
}

func TestExtractGuestDirRejects(t *testing.T) {
	big := strings.Repeat("x", 600)
	tests := []struct {
		name    string
		archive func(testing.TB) []byte
		wantErr string
	}{
		{"absolute name", func(tb testing.TB) []byte { return tarBytes(tb, fileEntry("/abs", 0o644, "x")) }, "not a relative path"},
		{"dotdot", func(tb testing.TB) []byte { return tarBytes(tb, fileEntry("top/../../escape", 0o644, "x")) }, `contains ".."`},
		{"dotdot stripped", func(tb testing.TB) []byte { return tarBytes(tb, fileEntry("../top/x", 0o644, "x")) }, `contains ".."`},
		{"dotdot inside", func(tb testing.TB) []byte { return tarBytes(tb, fileEntry("x/a/../b", 0o644, "x")) }, `contains ".."`},
		{"dotdot dir", func(tb testing.TB) []byte { return tarBytes(tb, dirEntry("top/..", 0o755)) }, `contains ".."`},
		{"duplicate file", func(tb testing.TB) []byte {
			return tarBytes(tb, fileEntry("top/a", 0o644, "1"), fileEntry("top/a", 0o644, "2"))
		}, "duplicate name"},
		{"case-folded duplicate", func(tb testing.TB) []byte {
			return tarBytes(tb, fileEntry("top/a", 0o644, "1"), fileEntry("top/A", 0o644, "2"))
		}, "duplicate name"},
		{"directory over file", func(tb testing.TB) []byte {
			return tarBytes(tb, fileEntry("top/a", 0o644, "1"), dirEntry("top/a/", 0o755))
		}, "duplicate name"},
		{"file over directory", func(tb testing.TB) []byte {
			return tarBytes(tb, dirEntry("top/a/", 0o755), fileEntry("top/a", 0o644, "1"))
		}, "duplicate name"},
		{"one file over byte cap", func(tb testing.TB) []byte { return tarBytes(tb, fileEntry("top/a", 0o644, big+big)) }, "copy limit"},
		{"total over byte cap", func(tb testing.TB) []byte {
			return tarBytes(tb, fileEntry("top/a", 0o644, big), fileEntry("top/b", 0o644, big))
		}, "copy limit"},
		{"symlink payload over byte cap", func(tb testing.TB) []byte {
			return tarBytes(tb, entry{Name: "top/s", Type: tar.TypeSymlink, Linkname: "x", Size: 2000})
		}, "copy limit"},
		{"sparse over byte cap", func(tb testing.TB) []byte { return sparseTar(tb, "top/sparse", 1<<40) }, "copy limit"},
		{"entry cap", func(tb testing.TB) []byte {
			var es []entry
			for i := range 9 {
				es = append(es, dirEntry(fmt.Sprintf("top/d%d/", i), 0o755))
			}
			return tarBytes(tb, es...)
		}, "more than 8 entries"},
		{"gzip", func(tb testing.TB) []byte { return gzipBytes(tb, tarBytes(tb, fileEntry("top/a", 0o644, "x"))) }, "read guest archive"},
		{"truncated body", func(tb testing.TB) []byte {
			b := tarBytes(tb, fileEntry("top/a", 0o644, big))
			return b[:512+100]
		}, "unexpected EOF"},
		{"truncated header", func(tb testing.TB) []byte { return tarBytes(tb, fileEntry("top/a", 0o644, "x"))[:300] }, "unexpected EOF"},
		{"trailing junk", func(tb testing.TB) []byte {
			return append(tarBytes(tb, fileEntry("top/a", 0o644, "x")), make([]byte, maxCopyDirTrailer+1)...)
		}, "after its end"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			_, err := extractGuestDir(dir, bytes.NewReader(tt.archive(t)), 1000, 8)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

// TestExtractGuestDirExistingSymlink checks that extraction never follows
// a symlink already in the destination.
func TestExtractGuestDirExistingSymlink(t *testing.T) {
	tests := []struct {
		name  string
		entry entry
	}{
		{"file through link", fileEntry("top/link/x", 0o644, "pwned")},
		{"directory through link", dirEntry("top/link/sub/", 0o777)},
		{"file at link", fileEntry("top/link", 0o644, "pwned")},
		{"chmod link", dirEntry("top/link/", 0o777)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			parent := t.TempDir()
			outside := filepath.Join(parent, "outside")
			if err := os.Mkdir(outside, 0o700); err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, "dest")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
				t.Fatal(err)
			}
			_, err := extractGuestDir(dir, bytes.NewReader(tarBytes(t, tt.entry)), 1<<20, 100)
			if err == nil {
				t.Fatal("extraction through a symlink succeeded")
			}
			entries, _ := os.ReadDir(outside)
			fi, _ := os.Stat(outside)
			if len(entries) != 0 || fi.Mode().Perm() != 0o700 {
				t.Fatalf("outside changed: %v, %v", entries, fi.Mode())
			}
		})
	}
}

func TestCopyDirSkipsString(t *testing.T) {
	tests := []struct {
		skips CopyDirSkips
		want  string
	}{
		{CopyDirSkips{}, ""},
		{CopyDirSkips{Symlinks: 1}, "skipped 1 symlink"},
		{CopyDirSkips{Symlinks: 2, Hardlinks: 1, Devices: 3, FIFOs: 1, Other: 2}, "skipped 2 symlinks, 1 hard link, 3 devices, 1 FIFO, 2 other entries"},
	}
	for _, tt := range tests {
		if got := tt.skips.String(); got != tt.want {
			t.Errorf("%+v.String() = %q, want %q", tt.skips, got, tt.want)
		}
	}
}

func FuzzCopyDirFromGuest(f *testing.F) {
	const maxBytes, maxEntries = 1 << 16, 64

	f.Add(tarBytes(f, dirEntry("top/", 0o755), fileEntry("top/a", 0o644, "hello"), dirEntry("top/d/", 0), fileEntry("top/d/b", 0o4777, "x")))
	f.Add(tarBytes(f,
		fileEntry("top/suid", 0o4777, "x"),
		fileEntry("top/sgid", 0o2777, "x"),
		fileEntry("top/../../escape1", 0o644, "x"),
	))
	f.Add(tarBytes(f, fileEntry("/abs-escape", 0o644, "x")))
	f.Add(tarBytes(f,
		entry{Name: "top/link", Type: tar.TypeSymlink, Linkname: "../../outside"},
		fileEntry("top/link/through", 0o644, "x"),
		entry{Name: "top/hard", Type: tar.TypeLink, Linkname: "../../target"},
		entry{Name: "top/hardabs", Type: tar.TypeLink, Linkname: "/etc/passwd"},
		entry{Name: "top/fifo", Type: tar.TypeFifo, Mode: 0o644},
		entry{Name: "top/dev", Type: tar.TypeChar, Mode: 0o644},
		entry{Name: "top/abslink", Type: tar.TypeSymlink, Linkname: "/"},
		fileEntry("top/abslink", 0o644, "overwrite-through-symlink"),
	))
	f.Add(tarBytes(f, fileEntry("x/../escape2", 0o644, "x")))
	f.Add(tarBytes(f, fileEntry("top/a", 0o644, "1"), fileEntry("top/A", 0o644, "2")))
	f.Add(gzipBytes(f, tarBytes(f, fileEntry("top/zeros", 0o644, strings.Repeat("\x00", 1<<15)))))
	f.Add(sparseTar(f, "top/sparse", 1<<40))
	f.Add(sparseTar(f, "top/sparse", 100))
	f.Add(tarBytes(f, fileEntry("top/a", 0o644, strings.Repeat("y", 1000)))[:700])
	f.Add([]byte{})

	f.Fuzz(func(t *testing.T, archive []byte) {
		parent := t.TempDir()
		sentinel := filepath.Join(parent, "sentinel")
		if err := os.WriteFile(sentinel, []byte("host"), 0o600); err != nil {
			t.Fatal(err)
		}
		dir := filepath.Join(parent, "dest")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		_, extractErr := extractGuestDir(dir, bytes.NewReader(archive), maxBytes, maxEntries)

		var total int64
		var n int
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == dir {
				return nil
			}
			n++
			fi, err := d.Info()
			if err != nil {
				return err
			}
			switch m := fi.Mode(); {
			case m.IsRegular():
				if m.Perm()&^0o755 != 0 || m&specialModeBits != 0 {
					t.Errorf("%s: mode %v", path, m)
				}
				total += fi.Size()
			case m.IsDir():
				if m.Perm()&^0o755 != 0 || m.Perm()&0o700 != 0o700 || m&specialModeBits != 0 {
					t.Errorf("%s: mode %v", path, m)
				}
			default:
				t.Errorf("%s: created %v", path, m)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if total > maxBytes {
			t.Errorf("wrote %d bytes, cap %d (extract error %v)", total, maxBytes, extractErr)
		}
		if n > maxEntries {
			t.Errorf("created %d entries, cap %d", n, maxEntries)
		}
		entries, err := os.ReadDir(parent)
		if err != nil || len(entries) != 2 {
			t.Errorf("parent holds %v, %v", entries, err)
		}
		if data, err := os.ReadFile(sentinel); err != nil || string(data) != "host" {
			t.Errorf("sentinel = %q, %v", data, err)
		}
	})
}
