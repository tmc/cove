package windows

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	ToolsManifestSchemaVersion = 1
	ToolsManifestFileName      = "manifest.json"
)

type SigningMetadata struct {
	Status      string `json:"status"`
	Signer      string `json:"signer,omitempty"`
	Tool        string `json:"tool,omitempty"`
	Timestamped bool   `json:"timestamped,omitempty"`
}

type RedistributionPolicy struct {
	NoWindowsMedia bool   `json:"no_windows_media"`
	NoVBCable      bool   `json:"no_vb_cable"`
	Notes          string `json:"notes,omitempty"`
}

type ArtifactEntry struct {
	Name               string `json:"name"`
	Role               string `json:"role"`
	SHA256             string `json:"sha256"`
	Size               int64  `json:"size"`
	License            string `json:"license,omitempty"`
	Redistributable    bool   `json:"redistributable"`
	AuthenticodeSigned bool   `json:"authenticode_signed,omitempty"`
}

type ToolsManifest struct {
	SchemaVersion        int                  `json:"schema_version"`
	Version              string               `json:"version"`
	OS                   string               `json:"os"`
	Arch                 string               `json:"arch"`
	BuiltAt              string               `json:"built_at,omitempty"`
	Signing              SigningMetadata      `json:"signing"`
	RedistributionPolicy RedistributionPolicy `json:"redistribution_policy"`
	DriverPins           map[string]string    `json:"driver_pins,omitempty"`
	Artifacts            []ArtifactEntry      `json:"artifacts"`
}

func DefaultRedistributionPolicy() RedistributionPolicy {
	return RedistributionPolicy{
		NoWindowsMedia: true,
		NoVBCable:      true,
		Notes:          "Cove guest tools and EFI shims are Cove-owned. Windows 11 media and VB-CABLE are proprietary and must never be bundled.",
	}
}

func ValidateRedistributionName(name string) error {
	clean := strings.ToLower(filepath.Base(strings.TrimSpace(name)))
	if clean == "" || clean == "." || clean == ".." {
		return fmt.Errorf("invalid artifact name %q", name)
	}
	if strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("artifact name %q must be a flat filename", name)
	}
	if strings.HasSuffix(clean, ".esd") ||
		clean == "install.wim" ||
		strings.HasPrefix(clean, "install") && strings.HasSuffix(clean, ".swm") ||
		strings.Contains(clean, "clientconsumer") ||
		strings.Contains(clean, "clientbusiness") ||
		(strings.HasSuffix(clean, ".iso") && (strings.Contains(clean, "win11") || strings.Contains(clean, "windows"))) {
		return fmt.Errorf("refusing to bundle Windows media %q: third-party redistribution prohibited", name)
	}
	if strings.Contains(clean, "vbcable") || strings.Contains(clean, "vb-cable") || strings.Contains(clean, "vb_cable") {
		return fmt.Errorf("refusing to bundle VB-CABLE %q: third-party redistribution prohibited", name)
	}
	return nil
}

func ReadManifest(path string) (*ToolsManifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m ToolsManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse tools manifest %s: %w", path, err)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("invalid tools manifest %s: %w", path, err)
	}
	return &m, nil
}

func WriteManifest(path string, m *ToolsManifest) error {
	if err := m.Validate(); err != nil {
		return err
	}
	copyM := *m
	copyM.Artifacts = append([]ArtifactEntry(nil), m.Artifacts...)
	sort.Slice(copyM.Artifacts, func(i, j int) bool {
		return copyM.Artifacts[i].Name < copyM.Artifacts[j].Name
	})
	data, err := json.MarshalIndent(copyM, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal tools manifest: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(path, data, 0o644)
}

func (m *ToolsManifest) Validate() error {
	if m == nil {
		return fmt.Errorf("manifest is nil")
	}
	if m.SchemaVersion != ToolsManifestSchemaVersion {
		return fmt.Errorf("unsupported schema_version %d", m.SchemaVersion)
	}
	if strings.TrimSpace(m.Version) == "" {
		return fmt.Errorf("manifest version is empty")
	}
	if m.OS != "windows" || m.Arch != "arm64" {
		return fmt.Errorf("unsupported target %s/%s (want windows/arm64)", m.OS, m.Arch)
	}
	if !m.RedistributionPolicy.NoWindowsMedia || !m.RedistributionPolicy.NoVBCable {
		return fmt.Errorf("manifest must enforce no_windows_media and no_vb_cable")
	}
	seen := make(map[string]bool, len(m.Artifacts))
	for _, a := range m.Artifacts {
		if err := ValidateRedistributionName(a.Name); err != nil {
			return err
		}
		if seen[a.Name] {
			return fmt.Errorf("duplicate artifact %q", a.Name)
		}
		seen[a.Name] = true
		if len(a.SHA256) != 64 {
			return fmt.Errorf("artifact %q has invalid sha256 length %d", a.Name, len(a.SHA256))
		}
		if _, err := hex.DecodeString(a.SHA256); err != nil {
			return fmt.Errorf("artifact %q has invalid sha256: %w", a.Name, err)
		}
		if a.Size <= 0 {
			return fmt.Errorf("artifact %q has non-positive size %d", a.Name, a.Size)
		}
	}
	return nil
}

func (m *ToolsManifest) Artifact(name string) (ArtifactEntry, bool) {
	if m == nil {
		return ArtifactEntry{}, false
	}
	for _, a := range m.Artifacts {
		if a.Name == name {
			return a, true
		}
	}
	return ArtifactEntry{}, false
}

func VerifyManifestDir(dir string) (*ToolsManifest, error) {
	m, err := ReadManifest(filepath.Join(dir, ToolsManifestFileName))
	if err != nil {
		return nil, err
	}
	for _, a := range m.Artifacts {
		path := filepath.Join(dir, a.Name)
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read manifest artifact %s: %w", a.Name, err)
		}
		if int64(len(data)) != a.Size {
			return nil, fmt.Errorf("artifact %s size %d, want %d", a.Name, len(data), a.Size)
		}
		sum := sha256.Sum256(data)
		got := hex.EncodeToString(sum[:])
		if !strings.EqualFold(got, a.SHA256) {
			return nil, fmt.Errorf("artifact %s sha256 %s, want %s", a.Name, got, a.SHA256)
		}
		switch strings.ToLower(filepath.Ext(a.Name)) {
		case ".exe":
			if err := ValidateWindowsARM64PE(data, false); err != nil {
				return nil, fmt.Errorf("artifact %s: %w", a.Name, err)
			}
		case ".efi":
			if err := ValidateWindowsARM64PE(data, true); err != nil {
				return nil, fmt.Errorf("artifact %s: %w", a.Name, err)
			}
		}
	}
	return m, nil
}

func ValidateWindowsARM64PE(data []byte, efiApp bool) error {
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("parse PE image: %w", err)
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_ARM64 {
		return fmt.Errorf("not a Windows ARM64 PE image (machine 0x%x)", f.Machine)
	}
	if f.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || f.Characteristics&pe.IMAGE_FILE_DLL != 0 {
		return fmt.Errorf("not an executable PE image")
	}
	opt, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		return fmt.Errorf("missing PE32+ optional header")
	}
	if efiApp {
		if opt.Subsystem != pe.IMAGE_SUBSYSTEM_EFI_APPLICATION {
			return fmt.Errorf("not an EFI application (subsystem %d)", opt.Subsystem)
		}
		return nil
	}
	if opt.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI && opt.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_CUI {
		return fmt.Errorf("not a Windows GUI/CUI executable (subsystem %d)", opt.Subsystem)
	}
	return nil
}
