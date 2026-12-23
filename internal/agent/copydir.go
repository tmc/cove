package agent

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// maxCopyDirEntries bounds the number of tar entries in one directory
// copied from the guest, so a guest cannot exhaust host inodes or keep
// the host parsing headers without end.
const maxCopyDirEntries = 1 << 20

// maxCopyDirTrailer bounds the bytes accepted after the end-of-archive
// marker. tar pads its output to a whole record, 10 KiB by default.
const maxCopyDirTrailer = 1 << 20

// CopyDirSkips counts guest tar entries that ExtractGuestDir did not create.
type CopyDirSkips struct {
	Symlinks  int
	Hardlinks int
	Devices   int
	FIFOs     int
	Other     int
}

// Total returns the number of skipped entries.
func (s CopyDirSkips) Total() int {
	return s.Symlinks + s.Hardlinks + s.Devices + s.FIFOs + s.Other
}

// String reports the skipped entries by kind, or "" if there are none.
func (s CopyDirSkips) String() string {
	var parts []string
	add := func(n int, one, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(s.Symlinks, "symlink", "symlinks")
	add(s.Hardlinks, "hard link", "hard links")
	add(s.Devices, "device", "devices")
	add(s.FIFOs, "FIFO", "FIFOs")
	add(s.Other, "other entry", "other entries")
	if len(parts) == 0 {
		return ""
	}
	return "skipped " + strings.Join(parts, ", ")
}

// ExtractGuestDir extracts an uncompressed tar stream produced by the
// guest into the existing directory dir, dropping the first path element
// of every name as tar --strip-components=1 does.
//
// The guest controls the stream, so ExtractGuestDir creates only regular
// files and directories, all beneath dir. It fails on absolute names,
// names containing "..", duplicate names and compressed or malformed
// input. It skips symlinks, hard links, devices and FIFOs and counts them
// in the result. Modes are limited to permission bits and at most 0o755;
// directories always keep owner rwx. Owners are never set.
//
// The total declared size of all entries is limited to the same limit as
// CopyFromGuest, 64 GiB by default; COVE_AGENT_COPY_LIMIT sets another
// limit in bytes.
func ExtractGuestDir(dir string, r io.Reader) (CopyDirSkips, error) {
	return extractGuestDir(dir, r, copyFromGuestLimit(), maxCopyDirEntries)
}

func extractGuestDir(dir string, r io.Reader, maxBytes int64, maxEntries int) (CopyDirSkips, error) {
	var skips CopyDirSkips
	root, err := os.OpenRoot(dir)
	if err != nil {
		return skips, err
	}
	defer root.Close()

	x := &guestDirExtractor{root: root, maxEntries: maxEntries}
	tr := tar.NewReader(r)
	var total int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return skips, fmt.Errorf("read guest archive: %w", err)
		}
		if err := x.charge(1); err != nil {
			return skips, err
		}
		if hdr.Size < 0 || hdr.Size > maxBytes-total {
			return skips, fmt.Errorf("guest archive is over the %d-byte copy limit (set %s to raise it)", maxBytes, copyFromGuestLimitEnv)
		}
		total += hdr.Size
		name, err := guestDirEntryName(hdr.Name)
		if err != nil {
			return skips, err
		}
		if name == "" {
			continue // the source directory itself
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := x.mkdir(name, copyFromGuestDirMode(hdr.FileInfo().Mode())); err != nil {
				return skips, err
			}
		case tar.TypeReg, tar.TypeGNUSparse:
			if err := x.file(name, hdr, tr); err != nil {
				return skips, err
			}
		case tar.TypeSymlink:
			skips.Symlinks++
		case tar.TypeLink:
			skips.Hardlinks++
		case tar.TypeChar, tar.TypeBlock:
			skips.Devices++
		case tar.TypeFifo:
			skips.FIFOs++
		case tar.TypeXGlobalHeader:
			// Global PAX records carry no file.
		default:
			skips.Other++
		}
	}

	// Drain the padding after the end-of-archive marker, so the writer
	// does not fail on a closed pipe, but not without end.
	n, err := io.Copy(io.Discard, io.LimitReader(r, maxCopyDirTrailer+1))
	if err != nil {
		return skips, fmt.Errorf("read guest archive: %w", err)
	}
	if n > maxCopyDirTrailer {
		return skips, fmt.Errorf("guest archive has more than %d bytes after its end", maxCopyDirTrailer)
	}
	return skips, nil
}

// guestDirEntryName returns the name of a tar entry relative to the
// destination, with its first element removed. It returns "" for the
// source directory itself and an error for names that could escape.
func guestDirEntryName(name string) (string, error) {
	if name == "" || strings.HasPrefix(name, "/") {
		return "", fmt.Errorf("guest archive entry %q: not a relative path", name)
	}
	for elem := range strings.SplitSeq(name, "/") {
		if elem == ".." {
			return "", fmt.Errorf("guest archive entry %q: contains \"..\"", name)
		}
	}
	// Without "..", Clean only drops "." elements and repeated slashes.
	_, rest, ok := strings.Cut(path.Clean(name), "/")
	if !ok {
		return "", nil
	}
	return rest, nil
}

// guestDirExtractor creates entries beneath root and counts every file
// and directory it creates against maxEntries.
type guestDirExtractor struct {
	root       *os.Root
	entries    int
	maxEntries int
}

func (x *guestDirExtractor) charge(n int) error {
	if n > x.maxEntries-x.entries {
		return fmt.Errorf("guest archive has more than %d entries", x.maxEntries)
	}
	x.entries += n
	return nil
}

// mkdirParent creates the parent directories of name that tar omitted.
// tar lists a directory before its contents, so this is rare; each
// element of the parent counts as an entry, so a few deep names cannot
// create many directories.
func (x *guestDirExtractor) mkdirParent(name string) error {
	dir := path.Dir(name)
	if dir == "." {
		return nil
	}
	if fi, err := x.root.Lstat(dir); err == nil && fi.IsDir() {
		return nil
	}
	if err := x.charge(strings.Count(dir, "/") + 1); err != nil {
		return err
	}
	if err := x.root.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %q: %w", dir, err)
	}
	return nil
}

func (x *guestDirExtractor) mkdir(name string, mode os.FileMode) error {
	if err := x.mkdirParent(name); err != nil {
		return err
	}
	err := x.root.Mkdir(name, 0o700)
	if errors.Is(err, os.ErrExist) {
		fi, lerr := x.root.Lstat(name)
		if lerr != nil || !fi.IsDir() {
			return fmt.Errorf("guest archive entry %q: duplicate name", name)
		}
		err = nil
	}
	if err != nil {
		return fmt.Errorf("create %q: %w", name, err)
	}
	if err := x.root.Chmod(name, mode); err != nil {
		return fmt.Errorf("chmod %q: %w", name, err)
	}
	return nil
}

func (x *guestDirExtractor) file(name string, hdr *tar.Header, r io.Reader) error {
	if err := x.mkdirParent(name); err != nil {
		return err
	}
	f, err := x.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("guest archive entry %q: duplicate name", name)
	}
	if err != nil {
		return fmt.Errorf("create %q: %w", name, err)
	}
	n, err := io.Copy(f, r)
	if err == nil && n != hdr.Size {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		f.Close()
		return fmt.Errorf("write %q: %w", name, err)
	}
	if err := f.Chmod(copyFromGuestMode(hdr.FileInfo().Mode())); err != nil {
		f.Close()
		return fmt.Errorf("chmod %q: %w", name, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("write %q: %w", name, err)
	}
	return nil
}

// copyFromGuestDirMode is copyFromGuestMode for directories: it always
// keeps owner rwx, so the copy can be filled in and removed.
func copyFromGuestDirMode(guest os.FileMode) os.FileMode {
	return guest.Perm()&0o755 | 0o700
}
