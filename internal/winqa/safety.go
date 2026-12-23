package winqa

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	DefaultMinFreeCloneBytes   uint64 = 10 << 30 // 10 GiB
	DefaultMinFreeInstallBytes uint64 = 40 << 30 // 40 GiB
)

type DiskSnapshot struct {
	Path    string
	Size    int64
	ModTime time.Time
	Inode   uint64
	Dev     uint64
}

func SnapshotFile(path string) (DiskSnapshot, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return DiskSnapshot{}, fmt.Errorf("resolve path %q: %w", path, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return DiskSnapshot{}, fmt.Errorf("stat %q: %w", abs, err)
	}
	if !info.Mode().IsRegular() {
		return DiskSnapshot{}, fmt.Errorf("source %q is not a regular file", abs)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return DiskSnapshot{}, fmt.Errorf("stat_t unavailable for %q", abs)
	}
	return DiskSnapshot{
		Path:    abs,
		Size:    info.Size(),
		ModTime: info.ModTime(),
		Inode:   st.Ino,
		Dev:     uint64(st.Dev),
	}, nil
}

func VerifyUnchanged(before DiskSnapshot) error {
	after, err := SnapshotFile(before.Path)
	if err != nil {
		return fmt.Errorf("verify source unchanged: %w", err)
	}
	if before.Dev != after.Dev || before.Inode != after.Inode {
		return fmt.Errorf("source %q identity changed (dev/ino %d/%d -> %d/%d)", before.Path, before.Dev, before.Inode, after.Dev, after.Inode)
	}
	if before.Size != after.Size {
		return fmt.Errorf("source %q size changed (%d -> %d)", before.Path, before.Size, after.Size)
	}
	if !before.ModTime.Equal(after.ModTime) {
		return fmt.Errorf("source %q mtime changed (%s -> %s)", before.Path, before.ModTime.UTC().Format(time.RFC3339Nano), after.ModTime.UTC().Format(time.RFC3339Nano))
	}
	return nil
}

func CheckFreeSpace(path string, minBytes uint64) (uint64, error) {
	if strings.TrimSpace(path) == "" {
		return 0, fmt.Errorf("check free space: empty path")
	}
	probe := path
	for {
		if _, err := os.Stat(probe); err == nil {
			break
		}
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(probe, &st); err != nil {
		return 0, fmt.Errorf("statfs %q: %w", probe, err)
	}
	avail := st.Bavail * uint64(st.Bsize)
	if avail < minBytes {
		return avail, fmt.Errorf("insufficient free disk space at %q: %.2f GiB available, require %.2f GiB",
			probe, float64(avail)/(1<<30), float64(minBytes)/(1<<30))
	}
	return avail, nil
}

// CheckFileOffline checks for open handles on a file or anywhere in a directory.
func CheckFileOffline(ctx context.Context, path string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve path %q: %w", path, err)
	}
	lsofBin, err := exec.LookPath("lsof")
	if err != nil {
		lsofBin = "/usr/sbin/lsof"
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	arg := "--"
	if info.IsDir() {
		arg = "+D"
	}
	out, err := exec.CommandContext(ctx, lsofBin, "-t", arg, abs).CombinedOutput()
	if err == nil {
		pids := strings.TrimSpace(string(out))
		return fmt.Errorf("source disk %q is currently open by pid(s): %s", abs, pids)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && len(strings.TrimSpace(string(out))) == 0 {
		return nil
	}
	return fmt.Errorf("check source offline %q: %w (%s)", abs, err, strings.TrimSpace(string(out)))
}

func CloneAPFS(ctx context.Context, source, dest string, minFreeBytes uint64) (DiskSnapshot, error) {
	srcAbs, err := filepath.Abs(source)
	if err != nil {
		return DiskSnapshot{}, fmt.Errorf("resolve source %q: %w", source, err)
	}
	dstAbs, err := filepath.Abs(dest)
	if err != nil {
		return DiskSnapshot{}, fmt.Errorf("resolve dest %q: %w", dest, err)
	}
	if srcAbs == dstAbs {
		return DiskSnapshot{}, fmt.Errorf("refusing to clone source onto itself: %q", srcAbs)
	}
	if _, err := os.Lstat(dstAbs); err == nil {
		return DiskSnapshot{}, fmt.Errorf("clone destination already exists: %q", dstAbs)
	} else if !os.IsNotExist(err) {
		return DiskSnapshot{}, fmt.Errorf("stat clone destination %q: %w", dstAbs, err)
	}
	snap, err := SnapshotFile(srcAbs)
	if err != nil {
		return DiskSnapshot{}, err
	}
	if err := CheckFileOffline(ctx, srcAbs); err != nil {
		return DiskSnapshot{}, err
	}
	if minFreeBytes > 0 {
		if _, err := CheckFreeSpace(filepath.Dir(dstAbs), minFreeBytes); err != nil {
			return DiskSnapshot{}, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dstAbs), 0700); err != nil {
		return DiskSnapshot{}, fmt.Errorf("create clone dir: %w", err)
	}
	out, err := exec.CommandContext(ctx, "cp", "-c", srcAbs, dstAbs).CombinedOutput()
	if err != nil {
		return DiskSnapshot{}, fmt.Errorf("apfs clone %q -> %q: %w (%s)", srcAbs, dstAbs, err, strings.TrimSpace(string(out)))
	}
	clonedSnap, err := SnapshotFile(dstAbs)
	if err != nil {
		_ = os.Remove(dstAbs)
		return DiskSnapshot{}, fmt.Errorf("stat clone %q: %w", dstAbs, err)
	}
	if clonedSnap.Dev == snap.Dev && clonedSnap.Inode == snap.Inode {
		_ = os.Remove(dstAbs)
		return DiskSnapshot{}, fmt.Errorf("clone %q shares inode with source %q", dstAbs, srcAbs)
	}
	if err := os.Chmod(dstAbs, 0600); err != nil {
		_ = os.Remove(dstAbs)
		return DiskSnapshot{}, fmt.Errorf("chmod clone %q: %w", dstAbs, err)
	}
	if err := VerifyUnchanged(snap); err != nil {
		_ = os.Remove(dstAbs)
		return DiskSnapshot{}, err
	}
	return snap, nil
}

type EFISnapshot struct {
	Path          string
	Exists        bool
	Size          int64
	ModTime       time.Time
	Inode         uint64
	ArchivedCount int
}

func SnapshotEFI(vmDir string) (EFISnapshot, error) {
	absDir, err := filepath.Abs(vmDir)
	if err != nil {
		return EFISnapshot{}, fmt.Errorf("resolve vm dir %q: %w", vmDir, err)
	}
	nvramPath := filepath.Join(absDir, "efi.nvram")
	snap := EFISnapshot{Path: nvramPath}
	if matches, err := filepath.Glob(filepath.Join(absDir, "previous-efi-*")); err == nil {
		snap.ArchivedCount = len(matches)
	}
	info, err := os.Stat(nvramPath)
	if os.IsNotExist(err) {
		return snap, nil
	}
	if err != nil {
		return EFISnapshot{}, fmt.Errorf("stat %q: %w", nvramPath, err)
	}
	if !info.Mode().IsRegular() {
		return EFISnapshot{}, fmt.Errorf("efi store %q is not a regular file", nvramPath)
	}
	snap.Exists = true
	snap.Size = info.Size()
	snap.ModTime = info.ModTime()
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		snap.Inode = st.Ino
	}
	return snap, nil
}

func GenerateToken(numBytes int) (string, error) {
	if numBytes < 16 {
		numBytes = 16
	}
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}
