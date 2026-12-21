package main

import (
	"bytes"
	"crypto/sha256"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestWindowsGOPShimReproducibleBuild(t *testing.T) {
	linker := os.Getenv("LLD_LINK")
	if linker == "" {
		linker = "/opt/homebrew/opt/lld/bin/lld-link"
	}
	if _, err := os.Stat(linker); err != nil {
		t.Skipf("lld-link unavailable at %s: %v", linker, err)
	}
	if _, err := exec.LookPath("xcrun"); err != nil {
		t.Skip("xcrun unavailable")
	}
	script := filepath.Join("..", "..", "tools", "windows-gop", "build.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("missing build script: %v", err)
	}

	out1 := filepath.Join(t.TempDir(), "build-a")
	out2 := filepath.Join(t.TempDir(), "build-b")
	for _, out := range []string{out1, out2} {
		cmd := exec.Command("bash", script, out)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("build.sh %s failed: %v\n%s", out, err, b)
		}
	}

	for _, name := range []string{"SHIM.EFI", "INSTALLED.EFI"} {
		b1, err := os.ReadFile(filepath.Join(out1, name))
		if err != nil {
			t.Fatalf("read %s from build 1: %v", name, err)
		}
		b2, err := os.ReadFile(filepath.Join(out2, name))
		if err != nil {
			t.Fatalf("read %s from build 2: %v", name, err)
		}
		if !bytes.Equal(b1, b2) {
			t.Fatalf("%s is not reproducible: sha256 %x != %x", name, sha256.Sum256(b1), sha256.Sum256(b2))
		}

		f, err := pe.Open(filepath.Join(out1, name))
		if err != nil {
			t.Fatalf("open PE %s: %v", name, err)
		}
		if f.Machine != pe.IMAGE_FILE_MACHINE_ARM64 {
			f.Close()
			t.Fatalf("%s machine = %#x, want ARM64", name, f.Machine)
		}
		h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
		if !ok || h.Subsystem != pe.IMAGE_SUBSYSTEM_EFI_APPLICATION {
			f.Close()
			t.Fatalf("%s is not an EFI application", name)
		}
		f.Close()
	}

	if err := checkWindowsARM64Executable(filepath.Join(out1, "INSTALLED.EFI"), true); err != nil {
		t.Fatalf("INSTALLED.EFI validation failed: %v", err)
	}
	if err := checkWindowsARM64Executable(filepath.Join(out1, "SHIM.EFI"), true); err == nil {
		t.Fatal("SHIM.EFI unexpectedly passed INSTALLED.EFI validation")
	}
}
