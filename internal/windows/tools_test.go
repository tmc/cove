package windows

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestResolveToolsFromVerifiedBundle(t *testing.T) {
	t.Setenv(ToolsDirEnvVar, "")
	t.Setenv(ScreenToolEnvVar, "")
	t.Setenv(AgentToolEnvVar, "")
	t.Setenv(AudioToolEnvVar, "")
	t.Setenv(GOPShimToolEnvVar, "")

	root := t.TempDir()
	exePath := filepath.Join(root, "bin", "cove")
	toolsDir := filepath.Join(root, "bin", "windows-tools")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	files := map[string][]byte{
		"cove-screen.exe": syntheticARM64PE(2),
		"vz-agent.exe":    syntheticARM64PE(2),
		"cove-audio.exe":  syntheticARM64PE(3),
		"INSTALLED.EFI":   syntheticARM64PE(10),
	}
	var artifacts []ArtifactEntry
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(toolsDir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		artifacts = append(artifacts, ArtifactEntry{
			Name:            name,
			Role:            "guest_tool",
			SHA256:          hex.EncodeToString(sum[:]),
			Size:            int64(len(data)),
			License:         "MIT",
			Redistributable: true,
		})
	}
	m := &ToolsManifest{
		SchemaVersion:        ToolsManifestSchemaVersion,
		Version:              "v0.7.0",
		OS:                   "windows",
		Arch:                 "arm64",
		Signing:              SigningMetadata{Status: "unsigned"},
		RedistributionPolicy: DefaultRedistributionPolicy(),
		Artifacts:            artifacts,
	}
	if err := WriteManifest(filepath.Join(toolsDir, ToolsManifestFileName), m); err != nil {
		t.Fatal(err)
	}

	resolved, err := ResolveTools(ToolResolveOptions{ExecutablePath: exePath})
	if err != nil {
		t.Fatalf("ResolveTools: %v", err)
	}
	if resolved.Manifest == nil || resolved.Manifest.Version != "v0.7.0" {
		t.Fatalf("expected verified manifest, got %+v", resolved.Manifest)
	}
	if resolved.Screen == "" || resolved.Agent == "" || resolved.Audio == "" || resolved.Shim == "" {
		t.Fatalf("expected all tools resolved, got %+v", resolved)
	}

	// Missing override must fail closed.
	t.Setenv(AgentToolEnvVar, filepath.Join(root, "missing.exe"))
	if _, err := ResolveTools(ToolResolveOptions{ExecutablePath: exePath}); err == nil {
		t.Fatal("expected error for missing override path")
	}
}
