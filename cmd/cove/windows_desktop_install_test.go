package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/wintransport"
)

func TestWindowsDesktopInstallLoader(t *testing.T) {
	dir := t.TempDir()
	boot := filepath.Join(dir, "EFI", "Boot", "BOOTAA64.EFI")
	if err := os.MkdirAll(filepath.Dir(boot), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(boot, []byte("Microsoft"), 0644); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "INSTALLED.EFI")
	if err := os.WriteFile(shim, []byte("shim"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := installWindowsGOPShim(dir, shim); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bootmgfw.efi", "bootmgfw-real.efi"} {
		got, err := os.ReadFile(filepath.Join(dir, "EFI", "Microsoft", "Boot", name))
		if err != nil || string(got) != "Microsoft" {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestWindowsDesktopInstallerMedia(t *testing.T) {
	if os.Getenv("COVE_TEST_WINDOWS_MEDIA") != "1" {
		t.Skip("set COVE_TEST_WINDOWS_MEDIA=1 with local shim, driver ISO and screen executable")
	}
	dir := t.TempDir()
	work := filepath.Join(dir, "work dir")
	tree := filepath.Join(dir, "media")
	src := filepath.Join(dir, "windows.esd")
	for _, d := range []string{work, filepath.Join(tree, "EFI", "Boot"), filepath.Join(tree, "sources")} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, "EFI", "Boot", "BOOTAA64.EFI"), []byte("Microsoft"), 0644); err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"Media", "PE", "Setup", "Windows 11 Pro"} {
		action := "append"
		if i == 0 {
			action = "capture"
		}
		if err := runWindowsMediaTool(work, "wimlib-imagex", action, tree, src, name); err != nil {
			t.Fatal(err)
		}
	}
	image, err := prepareWindowsDesktopInstaller(work, src, os.Getenv("COVE_WINDOWS_SCREEN"))
	if err != nil {
		t.Fatal(err)
	}
	testEP := wintransport.EndpointConfig{
		Version:    1,
		URL:        "https://192.168.64.1:49191",
		Token:      strings.Repeat("a1", 32),
		CertSHA256: strings.Repeat("b2", 32),
		Generation: 1,
	}
	if err := syncInstallerMedia(image, testEP); err != nil {
		t.Fatal(err)
	}
	err = withWindowsMount(image, true, func(m string) error {
		for _, name := range []string{"EFI/Microsoft/Boot/bootmgfw-real.efi", "NetKVM/w11/ARM64/netkvm.inf", "screen.exe", "ENDPOINT.JSON", "INSTALL.TAG", "sources/install.swm", "unattend.xml", "cove.cmd"} {
			if _, err := os.Stat(filepath.Join(m, name)); err != nil {
				t.Error(err)
			}
		}
		out, err := exec.Command("wimlib-imagex", "dir", filepath.Join(m, "sources", "boot.wim"), "2").CombinedOutput()
		if err != nil || !bytes.Contains(out, []byte("cove-install.cmd")) {
			t.Errorf("WinPE image 2: %s, %v", out, err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
