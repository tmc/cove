// Command cove-windows-tools builds a GPT/FAT32 USB image for Windows ARM64.
package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	_ "embed"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	vioser, virtioISO, spice, utmISO, screen, audio, output string
}

func main() {
	log.SetFlags(0)
	log.SetPrefix("cove-windows-tools: ")
	var o options
	flag.StringVar(&o.vioser, "vioser", "", "directory with virtio-win 0.1.285 w11/ARM64 vioser files")
	flag.StringVar(&o.virtioISO, "virtio-iso", "", "local virtio-win 0.1.285 ISO for serial and optional display drivers instead of -vioser")
	flag.StringVar(&o.spice, "spice", "", "directory with ARM64 vdservice.exe and vdagent.exe from UTM guest tools 0.1.276")
	flag.StringVar(&o.utmISO, "utm-iso", "", "local UTM guest tools 0.1.276 ISO instead of -spice (requires 7z)")
	flag.StringVar(&o.audio, "audio", "", "optional local ARM64 cove-audio.exe to include without installing")
	flag.StringVar(&o.screen, "screen", "", "optional local ARM64 cove-screen.exe to include without installing")
	flag.StringVar(&o.output, "o", "", "new output image (e.g. recovery.cdr)")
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
	if (o.vioser == "") == (o.virtioISO == "") || (o.spice == "") == (o.utmISO == "") {
		return nil, fmt.Errorf("specify exactly one of -spice or -utm-iso and one of -vioser or -virtio-iso")
	}
	files := map[string][]byte{"install.ps1": []byte(strings.ReplaceAll(install, "\n", "\r\n"))}
	if err := addDrivers(files, o, "vioserial", drivers); err != nil {
		return nil, err
	}
	if o.virtioISO != "" {
		if err := addDrivers(files, o, "viogpudo", displayDrivers); err != nil {
			return nil, err
		}
	}
	if o.utmISO != "" {
		dir, err := os.MkdirTemp("", "cove-spice-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		if err := extractAgents(o.utmISO, dir); err != nil {
			return nil, err
		}
		o.spice = dir
	}
	for name, want := range agents {
		data, err := os.ReadFile(filepath.Join(o.spice, name))
		if err != nil {
			return nil, err
		}
		if err := verify(name, data, want); err != nil {
			return nil, err
		}
		files[name] = data
	}
	for name, path := range map[string]string{"screen": o.screen, "audio": o.audio} {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		f, err := pe.NewFile(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("read -%s: %w", name, err)
		}
		if f.Machine != pe.IMAGE_FILE_MACHINE_ARM64 || f.Characteristics&pe.IMAGE_FILE_EXECUTABLE_IMAGE == 0 || f.Characteristics&pe.IMAGE_FILE_DLL != 0 {
			return nil, fmt.Errorf("-%s must be a Windows ARM64 executable", name)
		}
		files["cove-"+name+".exe"] = data
	}
	return files, nil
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
	if err := verify(iso, data, "3acf5b779f8bffd2e6e783bb6c7a33eca359b9eb264c8480412192d2184c817f"); err != nil {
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
	files, err := payload(o)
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
	return os.Link(image+".cdr", output)
}
