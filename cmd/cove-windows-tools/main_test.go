package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	winsetup "github.com/tmc/cove/internal/windows"
)

func syntheticARM64PE(subsystem uint16) []byte {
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

func TestInputs(t *testing.T) {
	for _, tt := range []struct {
		name  string
		input options
	}{
		{"missing driver", options{spice: "tools"}},
		{"missing agents", options{vioser: "drivers"}},
		{"ambiguous agents", options{vioser: "drivers", spice: "tools", utmISO: "tools.iso"}},
		{"ambiguous driver", options{spice: "tools", vioser: "drivers", virtioISO: "virtio.iso"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := payload(tt.input); err == nil || !strings.Contains(err.Error(), "exactly one") {
				t.Fatalf("payload error = %v", err)
			}
		})
	}
}

func TestExistingOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.cdr")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := build(options{output: path}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("build error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("output = %q, %v", data, err)
	}
}

func TestPayload(t *testing.T) {
	o := options{vioser: t.TempDir(), spice: t.TempDir(), version: "v0.7.0"}
	for dir, pins := range map[string]map[string]string{o.vioser: drivers, o.spice: agents} {
		for name, pin := range pins {
			t.Cleanup(func() { pins[name] = pin })
			pins[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(o.spice, "autorun.inf"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	files, manifest, err := buildPayloadAndManifest(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 7 || len(files["install.ps1"]) == 0 || len(files["manifest.json"]) == 0 {
		t.Fatalf("unexpected media contents (%d files)", len(files))
	}
	if manifest.Version != "v0.7.0" || !manifest.RedistributionPolicy.NoWindowsMedia || !manifest.RedistributionPolicy.NoVBCable {
		t.Fatalf("unexpected manifest: %+v", manifest)
	}
	for _, name := range []string{"vioser.cat", "vioser.inf", "vioser.sys", "vdagent.exe", "vdservice.exe"} {
		if string(files[name]) != name {
			t.Errorf("unexpected contents of %s", name)
		}
	}
	o.screen = filepath.Join(o.spice, "autorun.inf")
	if _, err := payload(o); err == nil {
		t.Fatal("accepted invalid -screen")
	}
	o.screen = ""
	for _, path := range []string{filepath.Join(o.spice, "vdservice.exe"), filepath.Join(o.vioser, "vioser.sys")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := payload(o); err == nil || !strings.Contains(err.Error(), filepath.Base(path)+": SHA-256") {
			t.Fatalf("payload error = %v", err)
		}
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestToolsOnlyManifestAndReproducibility(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "1766275200")
	dir := t.TempDir()
	screenPath := filepath.Join(dir, "cove-screen.exe")
	agentPath := filepath.Join(dir, "vz-agent.exe")
	audioPath := filepath.Join(dir, "cove-audio.exe")
	shimPath := filepath.Join(dir, "INSTALLED.EFI")

	for p, sub := range map[string]uint16{
		screenPath: 2,
		agentPath:  2,
		audioPath:  3,
		shimPath:   10,
	} {
		if err := os.WriteFile(p, syntheticARM64PE(sub), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	o := options{
		version:       "v0.7.0",
		toolsOnly:     true,
		screen:        screenPath,
		agent:         agentPath,
		audio:         audioPath,
		shim:          shimPath,
		signingStatus: "signed",
		signer:        "Cove Release",
	}
	files1, _, err := buildPayloadAndManifest(o)
	if err != nil {
		t.Fatalf("buildPayloadAndManifest #1: %v", err)
	}
	files2, _, err := buildPayloadAndManifest(o)
	if err != nil {
		t.Fatalf("buildPayloadAndManifest #2: %v", err)
	}
	if string(files1["manifest.json"]) != string(files2["manifest.json"]) {
		t.Fatal("expected deterministic manifest.json with SOURCE_DATE_EPOCH")
	}

	var parsed winsetup.ToolsManifest
	if err := json.Unmarshal(files1["manifest.json"], &parsed); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if parsed.Version != "v0.7.0" || parsed.Signing.Status != "signed" {
		t.Fatalf("unexpected parsed manifest: %+v", parsed)
	}
	for _, want := range []string{"cove-screen.exe", "vz-agent.exe", "cove-audio.exe", "INSTALLED.EFI", "install.ps1"} {
		if _, ok := parsed.Artifact(want); !ok {
			t.Errorf("missing artifact %q in manifest", want)
		}
	}

	// Reject proprietary VB-CABLE filename.
	vbPath := filepath.Join(dir, "VBCABLE_Setup_ARM64.exe")
	if err := os.WriteFile(vbPath, syntheticARM64PE(2), 0o600); err != nil {
		t.Fatal(err)
	}
	o.audio = vbPath
	if _, err := payload(o); err == nil || !strings.Contains(err.Error(), "redistribution prohibited") {
		t.Fatalf("expected redistribution error, got %v", err)
	}
}

func TestUnverifiedISO(t *testing.T) {
	dir := t.TempDir()
	iso := filepath.Join(dir, "input.iso")
	if err := os.WriteFile(iso, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := extractAgents(iso, dir); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("extractAgents error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tools.iso")); !os.IsNotExist(err) {
		t.Fatalf("unexpected intermediate file: %v", err)
	}
}

func TestDisplayDrivers(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "viogpudo.inf")
	if err := os.WriteFile(file, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte)
	err := addDrivers(files, options{vioser: dir}, "viogpudo", map[string]string{"viogpudo.inf": displayDrivers["viogpudo.inf"]})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") || len(files) != 0 {
		t.Fatalf("modified driver: files=%v, err=%v", files, err)
	}
}

func TestManifestOutPassesVerifyToolsDir(t *testing.T) {
	dir := t.TempDir()
	screenPath := filepath.Join(dir, "cove-screen.exe")
	agentPath := filepath.Join(dir, "vz-agent.exe")
	audioPath := filepath.Join(dir, "cove-audio.exe")
	shimPath := filepath.Join(dir, "INSTALLED.EFI")

	for p, sub := range map[string]uint16{
		screenPath: 2,
		agentPath:  2,
		audioPath:  3,
		shimPath:   10,
	} {
		if err := os.WriteFile(p, syntheticARM64PE(sub), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	o := options{
		version:   "v0.7.0",
		toolsOnly: true,
		screen:    screenPath,
		agent:     agentPath,
		audio:     audioPath,
		shim:      shimPath,
	}
	files, manifest, err := buildPayloadAndManifest(o)
	if err != nil {
		t.Fatalf("buildPayloadAndManifest: %v", err)
	}
	manifestPath := filepath.Join(dir, winsetup.ToolsManifestFileName)
	if err := writeHostManifestArtifacts(manifestPath, files, manifest); err != nil {
		t.Fatalf("writeHostManifestArtifacts: %v", err)
	}
	verified, err := winsetup.VerifyManifestDir(dir)
	if err != nil {
		t.Fatalf("VerifyManifestDir: %v", err)
	}
	if verified.Version != "v0.7.0" {
		t.Fatalf("verified version = %q, want v0.7.0", verified.Version)
	}
	resolved, err := winsetup.ResolveTools(winsetup.ToolResolveOptions{ToolsDir: dir})
	if err != nil {
		t.Fatalf("ResolveTools: %v", err)
	}
	if resolved.Screen == "" || resolved.Agent == "" || resolved.Audio == "" || resolved.Shim == "" {
		t.Fatalf("expected all resolved tools, got %+v", resolved)
	}
	gotScript, err := os.ReadFile(filepath.Join(dir, "install.ps1"))
	if err != nil {
		t.Fatalf("read emitted install.ps1: %v", err)
	}
	if !strings.Contains(string(gotScript), "\r\n") {
		t.Fatal("expected emitted install.ps1 to be CRLF-normalized")
	}
}
