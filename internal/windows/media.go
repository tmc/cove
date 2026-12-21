package windows

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type MediaKind string

const (
	MediaKindISO MediaKind = "iso"
	MediaKindESD MediaKind = "esd"
	MediaKindDMG MediaKind = "dmg"
)

type MediaVerification struct {
	Path   string    `json:"path"`
	Kind   MediaKind `json:"kind"`
	Size   int64     `json:"size"`
	SHA256 string    `json:"sha256,omitempty"`
	SHA1   string    `json:"sha1,omitempty"`
}

type MediaVerifyOptions struct {
	ExpectedSHA256 string
	ExpectedSHA1   string
	MinSize        int64
	ComputeHashes  bool
}

var (
	wimMagic = []byte{'M', 'S', 'W', 'I', 'M', 0, 0, 0}
	esdMagic = []byte{'W', 'L', 'P', 'W', 'M', 0, 0, 0}
)

func VerifyMedia(path string, opts MediaVerifyOptions) (MediaVerification, error) {
	if strings.TrimSpace(path) == "" {
		return MediaVerification{}, fmt.Errorf("windows media path is empty")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return MediaVerification{}, fmt.Errorf("resolve windows media path: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return MediaVerification{}, fmt.Errorf("stat windows media: %w", err)
	}
	if !info.Mode().IsRegular() {
		return MediaVerification{}, fmt.Errorf("windows media is not a regular file: %s", abs)
	}
	if info.Size() == 0 {
		return MediaVerification{}, fmt.Errorf("windows media is empty: %s", abs)
	}
	if opts.MinSize > 0 && info.Size() < opts.MinSize {
		return MediaVerification{}, fmt.Errorf("windows media %s is too small (%d bytes, need at least %d bytes)", abs, info.Size(), opts.MinSize)
	}

	kind, err := detectMediaKind(abs)
	if err != nil {
		return MediaVerification{}, err
	}
	if err := verifyMediaHeader(abs, kind); err != nil {
		return MediaVerification{}, err
	}

	res := MediaVerification{
		Path: abs,
		Kind: kind,
		Size: info.Size(),
	}

	wantSHA256 := strings.ToLower(strings.TrimSpace(opts.ExpectedSHA256))
	wantSHA1 := strings.ToLower(strings.TrimSpace(opts.ExpectedSHA1))
	if opts.ComputeHashes || wantSHA256 != "" || wantSHA1 != "" {
		got256, got1, err := hashFile(abs, opts.ComputeHashes || wantSHA256 != "", opts.ComputeHashes || wantSHA1 != "")
		if err != nil {
			return MediaVerification{}, fmt.Errorf("hash windows media: %w", err)
		}
		res.SHA256 = got256
		res.SHA1 = got1
		if wantSHA256 != "" && got256 != wantSHA256 {
			return MediaVerification{}, fmt.Errorf("windows media SHA-256 mismatch: got %s, want %s", got256, wantSHA256)
		}
		if wantSHA1 != "" && got1 != wantSHA1 {
			return MediaVerification{}, fmt.Errorf("windows media SHA-1 mismatch: got %s, want %s", got1, wantSHA1)
		}
	}

	return res, nil
}

func detectMediaKind(path string) (MediaKind, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".iso":
		return MediaKindISO, nil
	case ".esd":
		return MediaKindESD, nil
	case ".dmg":
		return MediaKindDMG, nil
	default:
		return "", fmt.Errorf("unsupported windows media extension %q (expected .iso, .esd, or .dmg)", filepath.Ext(path))
	}
}

func verifyMediaHeader(path string, kind MediaKind) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open windows media: %w", err)
	}
	defer f.Close()

	switch kind {
	case MediaKindESD:
		var header [8]byte
		if _, err := io.ReadFull(f, header[:]); err != nil {
			return fmt.Errorf("read windows ESD header: %w", err)
		}
		if !bytes.Equal(header[:], wimMagic) && !bytes.Equal(header[:], esdMagic) {
			return fmt.Errorf("windows ESD %s does not have a valid WIM/ESD signature", path)
		}
		return nil
	case MediaKindISO:
		// ISO9660 primary volume descriptor ("CD001") or UDF ("BEA01"/"NSR02"/"NSR03")
		// appears at 2048-byte sector offsets starting at 32768 (sector 16).
		buf := make([]byte, 64*1024)
		n, err := f.ReadAt(buf, 32768)
		if err != nil && err != io.EOF {
			return fmt.Errorf("read windows ISO volume descriptor: %w", err)
		}
		window := buf[:n]
		for _, sig := range [][]byte{[]byte("CD001"), []byte("BEA01"), []byte("NSR02"), []byte("NSR03")} {
			if bytes.Contains(window, sig) {
				return nil
			}
		}
		return fmt.Errorf("windows ISO %s is missing ISO9660/UDF volume descriptors", path)
	case MediaKindDMG:
		info, err := f.Stat()
		if err != nil {
			return err
		}
		// Accept either a UDIF koly trailer (last 512 bytes) or a GPT header at LBA 1 ("EFI PART").
		if info.Size() >= 1024 {
			var gpt [8]byte
			if _, err := f.ReadAt(gpt[:], 512); err == nil && string(gpt[:]) == "EFI PART" {
				return nil
			}
		}
		if info.Size() >= 512 {
			var trailer [4]byte
			if _, err := f.ReadAt(trailer[:], info.Size()-512); err == nil && string(trailer[:]) == "koly" {
				return nil
			}
		}
		return fmt.Errorf("windows DMG %s is neither a GPT disk image nor a UDIF image", path)
	default:
		return fmt.Errorf("unknown windows media kind %q", kind)
	}
}

func hashFile(path string, want256, want1 bool) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	var h256, h1 hash.Hash
	var writers []io.Writer
	if want256 {
		h256 = sha256.New()
		writers = append(writers, h256)
	}
	if want1 {
		h1 = sha1.New()
		writers = append(writers, h1)
	}
	if _, err := io.Copy(io.MultiWriter(writers...), f); err != nil {
		return "", "", err
	}
	var s256, s1 string
	if h256 != nil {
		s256 = hex.EncodeToString(h256.Sum(nil))
	}
	if h1 != nil {
		s1 = hex.EncodeToString(h1.Sum(nil))
	}
	return s256, s1, nil
}
