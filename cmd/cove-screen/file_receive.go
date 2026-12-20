package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxReceivedFile = 256 << 20
	maxPushURLSize  = 4096
)

func openTransferRoot(out string) (*os.Root, error) {
	abs, err := filepath.Abs(out)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	root, err := os.OpenRoot(abs)
	if err != nil {
		return nil, fmt.Errorf("open output root: %w", err)
	}
	defer root.Close()
	if err := root.MkdirAll("files", 0o755); err != nil {
		return nil, fmt.Errorf("create files directory: %w", err)
	}
	tr, err := root.OpenRoot("files")
	if err != nil {
		return nil, fmt.Errorf("open transfer root: %w", err)
	}
	return tr, nil
}

func readPushURL(root *os.Root) (string, error) {
	if root == nil {
		return "", fmt.Errorf("root unavailable")
	}
	f, err := root.Open("PUSH.URL")
	if err != nil {
		return "", fmt.Errorf("open PUSH.URL: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("stat PUSH.URL: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("PUSH.URL must be a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPushURLSize+1))
	if err != nil {
		return "", fmt.Errorf("read PUSH.URL: %w", err)
	}
	if len(data) > maxPushURLSize {
		return "", fmt.Errorf("PUSH.URL exceeds size limit")
	}
	endpoint := strings.TrimSpace(string(data))
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#%") {
		return "", fmt.Errorf("invalid PUSH.URL endpoint")
	}
	token := strings.TrimPrefix(u.Path, "/")
	if len(token) < 32 || strings.Trim(token, "0123456789abcdefABCDEF") != "" {
		return "", fmt.Errorf("PUSH.URL requires at least 32 hex characters in the path")
	}
	return endpoint, nil
}

func receiveFile(root *os.Root, name string, src io.Reader, digest string) (string, error) {
	if err := validateTransferName(name); err != nil {
		return "", err
	}
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != sha256.Size {
		return "", fmt.Errorf("invalid file digest")
	}
	if err := root.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return "", fmt.Errorf("create destination directory: %w", err)
	}
	dir, err := root.OpenRoot(filepath.Dir(name))
	if err != nil {
		return "", fmt.Errorf("open destination directory: %w", err)
	}
	defer dir.Close()
	temp := ".cove-receive-" + rand.Text()
	f, err := dir.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temporary file: %w", err)
	}
	defer dir.Remove(temp)
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(src, maxReceivedFile+1))
	if err != nil {
		return "", fmt.Errorf("receive file: %w", err)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if size > maxReceivedFile || !strings.EqualFold(sum, digest) {
		return "", fmt.Errorf("file exceeds size limit or digest mismatch")
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("sync received file: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close received file: %w", err)
	}
	if err := dir.Rename(temp, filepath.Base(name)); err != nil {
		return "", fmt.Errorf("install received file: %w", err)
	}
	return sum, nil
}

func transferName(root *os.Root, path string) (string, error) {
	if root == nil {
		return "", fmt.Errorf("transfer root unavailable")
	}
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("transfer path must be absolute")
	}
	// Rel cleans the path, hiding ambiguous components from validation.
	if filepath.Clean(path) != filepath.FromSlash(path) {
		return "", fmt.Errorf("ambiguous transfer path")
	}
	name, err := filepath.Rel(root.Name(), path)
	if err != nil {
		return "", fmt.Errorf("resolve transfer path: %w", err)
	}
	if err := validateTransferName(name); err != nil {
		return "", err
	}
	return name, nil
}

func validateTransferName(name string) error {
	if !filepath.IsLocal(name) || !utf8.ValidString(name) || strings.ContainsAny(name, `<>:"|?*`) {
		return fmt.Errorf("invalid transfer path")
	}
	for part := range strings.SplitSeq(strings.ReplaceAll(name, `\`, "/"), "/") {
		if strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 {
			return fmt.Errorf("invalid transfer path")
		}
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return fmt.Errorf("ambiguous transfer path")
		}
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$":
			return fmt.Errorf("reserved transfer path")
		}
		if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
			switch base[3:] {
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
				return fmt.Errorf("reserved transfer path")
			}
		}
	}
	return nil
}
