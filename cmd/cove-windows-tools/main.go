// Command cove-windows-tools builds a versioned GPT/FAT32 USB image and
// verified manifest for Windows ARM64 guest tools and pinned drivers.
package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	winsetup "github.com/tmc/cove/internal/windows"
)

const (
	virtioDriversVersion = "virtio-win-0.1.285"
	utmGuestToolsVersion = "utm-guest-tools-0.1.276"
	utmGuestToolsSHA256  = "3acf5b779f8bffd2e6e783bb6c7a33eca359b9eb264c8480412192d2184c817f"
)

// virtio-win 0.1.285 and the ARM64 agents from UTM guest tools 0.1.276.
var drivers = map[string]string{
	"vioser.cat": "d4994d92c91ce7b5ea3120a4a34645720c0ce0c1d41f8ec450885ce1d1d1f857",
	"vioser.inf": "7439107c135f907df51b90ff9b01b5481e58c385b81e22d9e6a38ca13853e9e4",
	"vioser.sys": "39ff131b725a0a205167fe3f21ded00e28364df8ca3dc945f4e8dc5ae0531aea",
}
var displayDrivers = map[string]string{
	"vgpusrv.exe":  "c2ab8bca3a43cea0c88164651cac9434882196c080b95fa11768d094c17b81f4",
	"viogpuap.exe": "02cb20cb8c57cd1dc7ee8c70ea3730f43a253b5e04777ed1ade9a9b32fd30509",
	"viogpudo.cat": "d7d5e7780fe49916219af92655da034f8932a0afce42ca225aebf82e7a4b50df",
	"viogpudo.inf": "607807df94a903b6903cb14f9502d8c0ed05c3811eb4d1cee173ecc6d45dbf43",
	"viogpudo.sys": "e79d2b0c0d68f8b3033d9cc7006940876512e00bed99c370bae93312eac78ce3",
}
var agents = map[string]string{
	"vdagent.exe":   "cc5167af34bf5d6dc594e85d0c309af64c1e22b9f1297a5ef69ca99a403c479a",
	"vdservice.exe": "4862a0ecd865c3f9ede015df4639ab97a4a166a0580e0644ab2f42052b629060",
}

//go:embed install.ps1
var install string

type options struct {
	version       string
	vioser        string
	virtioISO     string
	spice         string
	utmISO        string
	screen        string
	agent         string
	audio         string
	shim          string
	toolsOnly     bool
	signingStatus string
	signer        string
	manifestOut   string
	output        string
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("cove-windows-tools: ")
	var o options
	flag.StringVar(&o.version, "version", "dev", "guest tools release version embedded in manifest.json")
	flag.StringVar(&o.vioser, "vioser", "", "directory with virtio-win 0.1.285 w11/ARM64 vioser files")
	flag.StringVar(&o.virtioISO, "virtio-iso", "", "local virtio-win 0.1.285 ISO for serial and optional display drivers instead of -vioser")
	flag.StringVar(&o.spice, "spice", "", "directory with ARM64 vdservice.exe and vdagent.exe from UTM guest tools 0.1.276")
	flag.StringVar(&o.utmISO, "utm-iso", "", "local UTM guest tools 0.1.276 ISO instead of -spice (requires 7z)")
	flag.StringVar(&o.screen, "screen", "", "optional local ARM64 cove-screen.exe to include")
	flag.StringVar(&o.agent, "agent", "", "optional local ARM64 vz-agent.exe to include")
	flag.StringVar(&o.audio, "audio", "", "optional local ARM64 cove-audio.exe to include")
	flag.StringVar(&o.shim, "shim", "", "optional local ARM64 GOP EFI shim (INSTALLED.EFI) to include")
	flag.BoolVar(&o.toolsOnly, "tools-only", false, "package only Cove-owned guest tools without third-party drivers")
	flag.StringVar(&o.signingStatus, "signing-status", "unsigned", "Authenticode signing status recorded in manifest.json (unsigned or signed)")
	flag.StringVar(&o.signer, "signer", "", "optional Authenticode signer identity recorded in manifest.json")
	flag.StringVar(&o.manifestOut, "manifest-out", "", "optional host path to write manifest.json alongside the image")
	flag.StringVar(&o.output, "o", "", "new output image (e.g. cove-windows-tools.cdr)")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := build(o); err != nil {
		log.Fatal(err)
	}
}

func payload(o options) (map[string][]byte, error) {
	files, _, err := buildPayloadAndManifest(o)
	return files, err
}

func buildPayloadAndManifest(o options) (map[string][]byte, *winsetup.ToolsManifest, error) {
	if o.version == "" {
		o.version = "dev"
	}
	if o.signingStatus == "" {
		o.signingStatus = "unsigned"
	}
	if o.signingStatus != "unsigned" && o.signingStatus != "signed" {
		return nil, nil, fmt.Errorf("invalid -signing-status %q (must be unsigned or signed)", o.signingStatus)
	}

	files := map[string][]byte{"install.ps1": []byte(strings.ReplaceAll(install, "\n", "\r\n"))}
	roles := map[string]string{"install.ps1": "script"}
	licenses := map[string]string{"install.ps1": "MIT"}
	redist := map[string]bool{"install.ps1": true}
	driverPins := map[string]string{}

	if !o.toolsOnly {
		if (o.vioser == "") == (o.virtioISO == "") || (o.spice == "") == (o.utmISO == "") {
			return nil, nil, fmt.Errorf("specify exactly one of -spice or -utm-iso and one of -vioser or -virtio-iso (or pass -tools-only)")
		}
		if err := addDrivers(files, o, "vioserial", drivers); err != nil {
			return nil, nil, err
		}
		for name := range drivers {
			roles[name] = "driver"
			licenses[name] = "BSD-3-Clause"
			redist[name] = false
		}
		driverPins["virtio-win"] = virtioDriversVersion
		if o.virtioISO != "" {
			if err := addDrivers(files, o, "viogpudo", displayDrivers); err != nil {
				return nil, nil, err
			}
			for name := range displayDrivers {
				roles[name] = "driver"
				licenses[name] = "BSD-3-Clause"
				redist[name] = false
			}
		}
		if o.utmISO != "" {
			dir, err := os.MkdirTemp("", "cove-spice-")
			if err != nil {
				return nil, nil, err
			}
			defer os.RemoveAll(dir)
			if err := extractAgents(o.utmISO, dir); err != nil {
				return nil, nil, err
			}
			o.spice = dir
		}
		for name, want := range agents {
			data, err := os.ReadFile(filepath.Join(o.spice, name))
			if err != nil {
				return nil, nil, err
			}
			if err := verify(name, data, want); err != nil {
				return nil, nil, err
			}
			files[name] = data
			roles[name] = "driver"
			licenses[name] = "GPL-2.0-or-later"
			redist[name] = false
		}
		driverPins["utm-guest-tools"] = utmGuestToolsVersion + ":" + utmGuestToolsSHA256
	}

	guestTools := []struct {
		flagName   string
		targetName string
		path       string
		efi        bool
		role       string
	}{
		{"screen", "cove-screen.exe", o.screen, false, "guest_tool"},
		{"agent", "vz-agent.exe", o.agent, false, "guest_tool"},
		{"audio", "cove-audio.exe", o.audio, false, "guest_tool"},
		{"shim", "INSTALLED.EFI", o.shim, true, "efi_shim"},
	}
	includedTools := 0
	for _, tool := range guestTools {
		if tool.path == "" {
			continue
		}
		if err := winsetup.ValidateRedistributionName(filepath.Base(tool.path)); err != nil {
			return nil, nil, fmt.Errorf("-%s: %w", tool.flagName, err)
		}
		data, err := os.ReadFile(tool.path)
		if err != nil {
			return nil, nil, err
		}
		if err := winsetup.ValidateWindowsARM64PE(data, tool.efi); err != nil {
			return nil, nil, fmt.Errorf("-%s: %w", tool.flagName, err)
		}
		files[tool.targetName] = data
		roles[tool.targetName] = tool.role
		licenses[tool.targetName] = "MIT"
		redist[tool.targetName] = true
		includedTools++
	}
	if o.toolsOnly && includedTools == 0 {
		return nil, nil, fmt.Errorf("-tools-only requires at least one of -screen, -agent, -audio, or -shim")
	}

	builtAt := manifestTimestamp()
	artifacts := make([]winsetup.ArtifactEntry, 0, len(files))
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := winsetup.ValidateRedistributionName(name); err != nil {
			return nil, nil, err
		}
		data := files[name]
		sum := sha256.Sum256(data)
		signed := false
		if roles[name] == "guest_tool" && o.signingStatus == "signed" {
			signed = true
		}
		artifacts = append(artifacts, winsetup.ArtifactEntry{
			Name:               name,
			Role:               roles[name],
			SHA256:             hex.EncodeToString(sum[:]),
			Size:               int64(len(data)),
			License:            licenses[name],
			Redistributable:    redist[name],
			AuthenticodeSigned: signed,
		})
	}

	manifest := &winsetup.ToolsManifest{
		SchemaVersion: winsetup.ToolsManifestSchemaVersion,
		Version:       o.version,
		OS:            "windows",
		Arch:          "arm64",
		BuiltAt:       builtAt,
		Signing: winsetup.SigningMetadata{
			Status: o.signingStatus,
			Signer: o.signer,
		},
		RedistributionPolicy: winsetup.DefaultRedistributionPolicy(),
		DriverPins:           driverPins,
		Artifacts:            artifacts,
	}
	if err := manifest.Validate(); err != nil {
		return nil, nil, err
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	manifestJSON = append(manifestJSON, '\n')
	files[winsetup.ToolsManifestFileName] = manifestJSON
	return files, manifest, nil
}

func manifestTimestamp() string {
	if epoch := strings.TrimSpace(os.Getenv("SOURCE_DATE_EPOCH")); epoch != "" {
		if sec, err := strconv.ParseInt(epoch, 10, 64); err == nil {
			return time.Unix(sec, 0).UTC().Format(time.RFC3339)
		}
	}
	return time.Now().UTC().Format(time.RFC3339)
}

func addDrivers(files map[string][]byte, o options, device string, pins map[string]string) error {
	for name, want := range pins {
		var data []byte
		var err error
		if o.virtioISO != "" {
			data, err = exec.Command("/usr/bin/bsdtar", "-xOf", o.virtioISO, device+"/w11/ARM64/"+name).Output()
		} else {
			data, err = os.ReadFile(filepath.Join(o.vioser, name))
		}
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}
		if err := verify(name, data, want); err != nil {
			return err
		}
		files[name] = data
	}
	return nil
}

func extractAgents(iso, dir string) error {
	data, err := os.ReadFile(iso)
	if err != nil {
		return err
	}
	if err := verify(iso, data, utmGuestToolsSHA256); err != nil {
		return err
	}
	// Extract only the pinned installer and its ARM64 agents, never run it.
	image := filepath.Join(dir, "tools.iso")
	if err := os.WriteFile(image, data, 0600); err != nil {
		return err
	}
	tool, err := exec.LookPath("7z")
	if err != nil {
		tool = "/opt/homebrew/bin/7z"
	}
	for _, args := range [][]string{
		{image, "-r", "utm-guest-tools.exe"},
		{filepath.Join(dir, "utm-guest-tools.exe"), "-r", "ARM64/vdagent.exe", "ARM64/vdservice.exe"},
	} {
		cmd := exec.Command(tool, append([]string{"e", "-y", "-o" + dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("extract UTM guest tools with 7z: %w: %s", err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func verify(name string, data []byte, want string) error {
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		return fmt.Errorf("%s: SHA-256 %s, want %s", name, got, want)
	}
	return nil
}

func hdiutil(args ...string) error {
	if out, err := exec.Command("/usr/bin/hdiutil", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("hdiutil %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func build(o options) error {
	if o.output == "" {
		return fmt.Errorf("specify -o for the output image")
	}
	if _, err := os.Lstat(o.output); err == nil {
		return fmt.Errorf("%s already exists", o.output)
	} else if !os.IsNotExist(err) {
		return err
	}
	files, manifest, err := buildPayloadAndManifest(o)
	if err != nil {
		return err
	}
	output, err := filepath.Abs(o.output)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(output), ".cove-tools-")
	if err != nil {
		return err
	}
	mounted := false
	defer func() {
		if !mounted {
			os.RemoveAll(dir)
		}
	}()
	dmg := filepath.Join(dir, "tools.dmg")
	mount := filepath.Join(dir, "mount")
	if err := os.Mkdir(mount, 0700); err != nil {
		return err
	}
	if err := hdiutil("create", "-size", "512m", "-fs", "MS-DOS FAT32", "-layout", "GPTSPUD", "-volname", "COVETOOLS", dmg); err != nil {
		return err
	}
	if err := hdiutil("attach", "-mountpoint", mount, "-nobrowse", dmg); err != nil {
		return err
	}
	mounted = true
	for name, data := range files {
		if err = os.WriteFile(filepath.Join(mount, name), data, 0600); err != nil {
			break
		}
	}
	if detachErr := hdiutil("detach", mount); detachErr != nil {
		return fmt.Errorf("detach %s: %w", mount, detachErr)
	}
	mounted = false
	if err != nil {
		return err
	}
	image := filepath.Join(dir, "recovery")
	if err := hdiutil("convert", dmg, "-format", "UDTO", "-o", image); err != nil {
		return err
	}
	if err := os.Link(image+".cdr", output); err != nil {
		return err
	}
	if o.manifestOut != "" {
		if err := writeHostManifestArtifacts(o.manifestOut, files, manifest); err != nil {
			return fmt.Errorf("write manifest-out: %w", err)
		}
	}
	return nil
}

func writeHostManifestArtifacts(manifestOut string, files map[string][]byte, manifest *winsetup.ToolsManifest) error {
	if script, ok := files["install.ps1"]; ok {
		scriptPath := filepath.Join(filepath.Dir(manifestOut), "install.ps1")
		if err := os.WriteFile(scriptPath, script, 0o644); err != nil {
			return fmt.Errorf("write install.ps1: %w", err)
		}
	}
	return winsetup.WriteManifest(manifestOut, manifest)
}
