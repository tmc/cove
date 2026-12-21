package windows

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyMedia(t *testing.T) {
	dir := t.TempDir()

	esdData := append([]byte("MSWIM\x00\x00\x00"), make([]byte, 128)...)
	esdPath := filepath.Join(dir, "win11.esd")
	if err := os.WriteFile(esdPath, esdData, 0o600); err != nil {
		t.Fatal(err)
	}
	esdSum := sha256.Sum256(esdData)
	esdHex := hex.EncodeToString(esdSum[:])

	isoData := make([]byte, 36*1024)
	copy(isoData[32769:], []byte("CD001"))
	isoPath := filepath.Join(dir, "win11.iso")
	if err := os.WriteFile(isoPath, isoData, 0o600); err != nil {
		t.Fatal(err)
	}

	dmgData := make([]byte, 2048)
	copy(dmgData[512:], []byte("EFI PART"))
	dmgPath := filepath.Join(dir, "installer.dmg")
	if err := os.WriteFile(dmgPath, dmgData, 0o600); err != nil {
		t.Fatal(err)
	}

	badESD := filepath.Join(dir, "bad.esd")
	if err := os.WriteFile(badESD, []byte("not-a-wim-file"), 0o600); err != nil {
		t.Fatal(err)
	}

	badISO := filepath.Join(dir, "bad.iso")
	if err := os.WriteFile(badISO, make([]byte, 40*1024), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		path     string
		opts     MediaVerifyOptions
		wantKind MediaKind
		wantErr  bool
	}{
		{
			name:     "valid ESD with matching sha256",
			path:     esdPath,
			opts:     MediaVerifyOptions{ExpectedSHA256: esdHex},
			wantKind: MediaKindESD,
		},
		{
			name:    "valid ESD with mismatched sha256",
			path:    esdPath,
			opts:    MediaVerifyOptions{ExpectedSHA256: "0000"},
			wantErr: true,
		},
		{
			name:     "valid ISO",
			path:     isoPath,
			wantKind: MediaKindISO,
		},
		{
			name:     "valid GPT DMG",
			path:     dmgPath,
			wantKind: MediaKindDMG,
		},
		{
			name:    "corrupt ESD header",
			path:    badESD,
			wantErr: true,
		},
		{
			name:    "corrupt ISO missing volume descriptor",
			path:    badISO,
			wantErr: true,
		},
		{
			name:    "unsupported extension",
			path:    filepath.Join(dir, "foo.bin"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := VerifyMedia(tt.path, tt.opts)
			if tt.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("VerifyMedia: %v", err)
			}
			if got.Kind != tt.wantKind {
				t.Fatalf("Kind = %q, want %q", got.Kind, tt.wantKind)
			}
		})
	}
}

func TestCheckDiskSpace(t *testing.T) {
	dir := t.TempDir()
	missingChild := filepath.Join(dir, "not-yet-created", "vm")
	check, err := CheckDiskSpace(missingChild, 1024)
	if err != nil {
		t.Fatalf("CheckDiskSpace(1024): %v", err)
	}
	if !check.OK || check.AvailableBytes < 1024 {
		t.Fatalf("unexpected check: %+v", check)
	}

	if _, err := CheckDiskSpace(dir, ^uint64(0)); err == nil {
		t.Fatal("expected insufficient disk space error for max uint64")
	}
}
