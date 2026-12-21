package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	winsetup "github.com/tmc/cove/internal/windows"
)

func testSyntheticARM64PE(subsystem uint16) []byte {
	const peOffset = 0x80
	buf := make([]byte, peOffset+4+20+240)
	buf[0] = 'M'
	buf[1] = 'Z'
	binary.LittleEndian.PutUint32(buf[0x3c:], peOffset)
	copy(buf[peOffset:], []byte{'P', 'E', 0, 0})
	coff := peOffset + 4
	binary.LittleEndian.PutUint16(buf[coff+0:], 0xaa64)
	binary.LittleEndian.PutUint16(buf[coff+16:], 240)
	binary.LittleEndian.PutUint16(buf[coff+18:], 0x0002)
	opt := coff + 20
	binary.LittleEndian.PutUint16(buf[opt+0:], 0x20b)
	binary.LittleEndian.PutUint16(buf[opt+68:], subsystem)
	binary.LittleEndian.PutUint32(buf[opt+108:], 16)
	return buf
}

func TestResolveWindowsQEMUAgentExecutableUsesPrebuiltWithoutGoToolchain(t *testing.T) {
	toolsDir := t.TempDir()
	vmDir := t.TempDir()
	agentBytes := testSyntheticARM64PE(2)
	if err := os.WriteFile(filepath.Join(toolsDir, "vz-agent.exe"), agentBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(agentBytes)
	m := &winsetup.ToolsManifest{
		SchemaVersion:        winsetup.ToolsManifestSchemaVersion,
		Version:              "v0.7.0",
		OS:                   "windows",
		Arch:                 "arm64",
		Signing:              winsetup.SigningMetadata{Status: "unsigned"},
		RedistributionPolicy: winsetup.DefaultRedistributionPolicy(),
		Artifacts: []winsetup.ArtifactEntry{
			{
				Name:            "vz-agent.exe",
				Role:            "guest_tool",
				SHA256:          hex.EncodeToString(sum[:]),
				Size:            int64(len(agentBytes)),
				License:         "MIT",
				Redistributable: true,
			},
		},
	}
	if err := winsetup.WriteManifest(filepath.Join(toolsDir, winsetup.ToolsManifestFileName), m); err != nil {
		t.Fatal(err)
	}

	t.Setenv(winsetup.ToolsDirEnvVar, toolsDir)
	t.Setenv("PATH", "") // Prove no go toolchain on PATH is needed.

	got, err := resolveWindowsQEMUAgentExecutable(vmDir)
	if err != nil {
		t.Fatalf("resolveWindowsQEMUAgentExecutable: %v", err)
	}
	staged, err := os.ReadFile(got)
	if err != nil {
		t.Fatalf("read staged agent: %v", err)
	}
	if string(staged) != string(agentBytes) {
		t.Fatal("staged agent bytes do not match prebuilt binary")
	}
}

func TestEnsureWindowsPerVMPassword(t *testing.T) {
	dir := t.TempDir()
	pw1, path, err := ensureWindowsPerVMPassword(dir)
	if err != nil {
		t.Fatalf("ensureWindowsPerVMPassword #1: %v", err)
	}
	if len(pw1) < 20 || pw1 == "Cove123!" {
		t.Fatalf("unexpected generated password %q", pw1)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("password file mode = %o, want 0600", info.Mode().Perm())
	}

	pw2, _, err := ensureWindowsPerVMPassword(dir)
	if err != nil {
		t.Fatalf("ensureWindowsPerVMPassword #2: %v", err)
	}
	if pw1 != pw2 {
		t.Fatalf("expected persisted password to be reused")
	}
}
