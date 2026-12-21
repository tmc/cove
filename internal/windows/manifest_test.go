package windows

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func syntheticARM64PE(subsystem uint16) []byte {
	const peOffset = 0x80
	buf := make([]byte, peOffset+4+20+240)
	buf[0] = 'M'
	buf[1] = 'Z'
	binary.LittleEndian.PutUint32(buf[0x3c:], peOffset)
	copy(buf[peOffset:], []byte{'P', 'E', 0, 0})
	coff := peOffset + 4
	binary.LittleEndian.PutUint16(buf[coff+0:], 0xaa64) // IMAGE_FILE_MACHINE_ARM64
	binary.LittleEndian.PutUint16(buf[coff+16:], 240)   // SizeOfOptionalHeader
	binary.LittleEndian.PutUint16(buf[coff+18:], 0x0002)
	opt := coff + 20
	binary.LittleEndian.PutUint16(buf[opt+0:], 0x20b) // PE32+
	binary.LittleEndian.PutUint16(buf[opt+68:], subsystem)
	binary.LittleEndian.PutUint32(buf[opt+108:], 16) // NumberOfRvaAndSizes
	return buf
}

func TestValidateRedistributionName(t *testing.T) {
	tests := []struct {
		name    string
		file    string
		wantErr bool
	}{
		{name: "cove screen", file: "cove-screen.exe"},
		{name: "vz agent", file: "vz-agent.exe"},
		{name: "gop shim", file: "INSTALLED.EFI"},
		{name: "windows esd rejected", file: "26100.clientconsumer.esd", wantErr: true},
		{name: "install wim rejected", file: "install.wim", wantErr: true},
		{name: "win11 iso rejected", file: "Win11_24H2_ARM64.iso", wantErr: true},
		{name: "vb-cable rejected", file: "VBCABLE_Setup_ARM64.exe", wantErr: true},
		{name: "path traversal rejected", file: "../cove-screen.exe", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRedistributionName(tt.file)
			if tt.wantErr && err == nil {
				t.Fatalf("expected error for %q", tt.file)
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error for %q: %v", tt.file, err)
			}
		})
	}
}

func TestVerifyManifestDir(t *testing.T) {
	dir := t.TempDir()
	screenBytes := syntheticARM64PE(2) // WINDOWS_GUI
	shimBytes := syntheticARM64PE(10)  // EFI_APPLICATION

	if err := os.WriteFile(filepath.Join(dir, "cove-screen.exe"), screenBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "INSTALLED.EFI"), shimBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	sumScreen := sha256.Sum256(screenBytes)
	sumShim := sha256.Sum256(shimBytes)
	m := &ToolsManifest{
		SchemaVersion:        ToolsManifestSchemaVersion,
		Version:              "v0.7.0",
		OS:                   "windows",
		Arch:                 "arm64",
		Signing:              SigningMetadata{Status: "unsigned"},
		RedistributionPolicy: DefaultRedistributionPolicy(),
		Artifacts: []ArtifactEntry{
			{
				Name:            "cove-screen.exe",
				Role:            "guest_tool",
				SHA256:          hex.EncodeToString(sumScreen[:]),
				Size:            int64(len(screenBytes)),
				License:         "MIT",
				Redistributable: true,
			},
			{
				Name:            "INSTALLED.EFI",
				Role:            "efi_shim",
				SHA256:          hex.EncodeToString(sumShim[:]),
				Size:            int64(len(shimBytes)),
				License:         "MIT",
				Redistributable: true,
			},
		},
	}

	if err := WriteManifest(filepath.Join(dir, ToolsManifestFileName), m); err != nil {
		t.Fatalf("WriteManifest: %v", err)
	}

	got, err := VerifyManifestDir(dir)
	if err != nil {
		t.Fatalf("VerifyManifestDir: %v", err)
	}
	if got.Version != "v0.7.0" || len(got.Artifacts) != 2 {
		t.Fatalf("unexpected manifest: %+v", got)
	}

	// Tampering with an artifact must fail verification.
	tampered := append([]byte(nil), screenBytes...)
	tampered[len(tampered)-1] ^= 0xff
	if err := os.WriteFile(filepath.Join(dir, "cove-screen.exe"), tampered, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := VerifyManifestDir(dir); err == nil {
		t.Fatal("expected VerifyManifestDir to fail on tampered artifact")
	}
}
