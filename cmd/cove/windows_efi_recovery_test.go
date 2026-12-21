package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEnsureFreshWindowsNVRAMForDisk(t *testing.T) {
	t.Run("preserves valid existing nvram on first bind and same disk", func(t *testing.T) {
		dir := t.TempDir()
		disk := filepath.Join(dir, "windows-disk.img")
		if err := os.WriteFile(disk, []byte("disk-v1"), 0o600); err != nil {
			t.Fatal(err)
		}
		nvram := filepath.Join(dir, "efi.nvram")
		if err := os.WriteFile(nvram, []byte("valid-nvram"), 0o600); err != nil {
			t.Fatal(err)
		}

		archived, err := ensureFreshWindowsNVRAMForDisk(dir, disk)
		if err != nil || archived {
			t.Fatalf("first bind = (%v, %v), want (false, nil)", archived, err)
		}
		// Writing to the same disk inode simulates normal VM boots.
		if err := os.WriteFile(disk, []byte("disk-v1-booted"), 0o600); err != nil {
			t.Fatal(err)
		}
		archived, err = ensureFreshWindowsNVRAMForDisk(dir, disk)
		if err != nil || archived {
			t.Fatalf("same disk = (%v, %v), want (false, nil)", archived, err)
		}
		got, err := os.ReadFile(nvram)
		if err != nil || string(got) != "valid-nvram" {
			t.Fatalf("nvram = %q, %v; want valid-nvram", got, err)
		}
	})

	t.Run("archives stale nvram when disk is replaced", func(t *testing.T) {
		dir := t.TempDir()
		disk := filepath.Join(dir, "windows-disk.img")
		if err := os.WriteFile(disk, []byte("disk-v1"), 0o600); err != nil {
			t.Fatal(err)
		}
		nvram := filepath.Join(dir, "efi.nvram")
		if err := os.WriteFile(nvram, []byte("old-nvram"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ensureFreshWindowsNVRAMForDisk(dir, disk); err != nil {
			t.Fatal(err)
		}

		// Replace disk with a brand-new file (new inode).
		replacement := filepath.Join(dir, "new-disk.img")
		if err := os.WriteFile(replacement, []byte("disk-v2"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, disk); err != nil {
			t.Fatal(err)
		}

		archived, err := ensureFreshWindowsNVRAMForDisk(dir, disk)
		if err != nil || !archived {
			t.Fatalf("replaced disk = (%v, %v), want (true, nil)", archived, err)
		}
		if _, err := os.Stat(nvram); !os.IsNotExist(err) {
			t.Fatalf("expected stale efi.nvram to be archived, stat err = %v", err)
		}
		matches, err := filepath.Glob(filepath.Join(dir, "previous-efi-*", "efi.nvram"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("archived backups = %v, %v; want 1", matches, err)
		}
	})

	t.Run("archives empty corrupted nvram", func(t *testing.T) {
		dir := t.TempDir()
		disk := filepath.Join(dir, "windows-disk.img")
		if err := os.WriteFile(disk, []byte("disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "efi.nvram"), nil, 0o600); err != nil {
			t.Fatal(err)
		}

		archived, err := ensureFreshWindowsNVRAMForDisk(dir, disk)
		if err != nil || !archived {
			t.Fatalf("empty nvram = (%v, %v), want (true, nil)", archived, err)
		}
	})
}

func buildTestInstalledShim(t *testing.T) string {
	t.Helper()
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
	out := t.TempDir()
	cmd := exec.Command("bash", filepath.Join("..", "..", "tools", "windows-gop", "build.sh"), out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build GOP shim: %v\n%s", err, b)
	}
	return filepath.Join(out, "INSTALLED.EFI")
}

func TestRecoverWindowsVZEFIStateAfterWindowsUpdate(t *testing.T) {
	shimPath := buildTestInstalledShim(t)
	shimBytes, err := os.ReadFile(shimPath)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("recovers after Windows Update overwrites bootmgfw.efi", func(t *testing.T) {
		vmDir := t.TempDir()
		esp := t.TempDir()
		msDir := filepath.Join(esp, "EFI", "Microsoft", "Boot")
		bootDir := filepath.Join(esp, "EFI", "Boot")
		if err := os.MkdirAll(msDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(bootDir, 0o755); err != nil {
			t.Fatal(err)
		}

		newBootMgr := []byte("MZ-updated-microsoft-bootmgfw-26100")
		if err := os.WriteFile(filepath.Join(msDir, "bootmgfw.efi"), newBootMgr, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(msDir, "bootmgfw-real.efi"), []byte("MZ-old-bootmgfw"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bootDir, "BOOTAA64.EFI"), shimBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(vmDir, "efi.nvram"), []byte("post-update-nvram"), 0o600); err != nil {
			t.Fatal(err)
		}

		res, err := recoverWindowsVZEFIState(vmDir, esp, shimPath)
		if err != nil {
			t.Fatalf("recoverWindowsVZEFIState: %v", err)
		}
		if !res.UpdatedBootManager || !res.InstalledVendorShim || res.InstalledFallbackShim || !res.ArchivedNVRAM {
			t.Fatalf("unexpected repair result: %+v", res)
		}
		gotReal, err := os.ReadFile(filepath.Join(msDir, "bootmgfw-real.efi"))
		if err != nil || !bytes.Equal(gotReal, newBootMgr) {
			t.Fatalf("bootmgfw-real.efi not updated to new Microsoft loader: %q, %v", gotReal, err)
		}
		gotVendor, err := os.ReadFile(filepath.Join(msDir, "bootmgfw.efi"))
		if err != nil || !bytes.Equal(gotVendor, shimBytes) {
			t.Fatalf("bootmgfw.efi does not contain GOP shim")
		}
		if _, err := os.Stat(filepath.Join(vmDir, "efi.nvram")); !os.IsNotExist(err) {
			t.Fatalf("expected efi.nvram to be archived")
		}

		// Second run on already-repaired ESP is a safe no-op.
		res2, err := recoverWindowsVZEFIState(vmDir, esp, shimPath)
		if err != nil {
			t.Fatalf("idempotent recoverWindowsVZEFIState: %v", err)
		}
		if res2.UpdatedBootManager || res2.InstalledVendorShim || res2.InstalledFallbackShim || res2.ArchivedNVRAM {
			t.Fatalf("expected no-op on second run, got %+v", res2)
		}
	})

	t.Run("refuses to create boot loop when bootmgfw-real.efi is a shim", func(t *testing.T) {
		esp := t.TempDir()
		msDir := filepath.Join(esp, "EFI", "Microsoft", "Boot")
		if err := os.MkdirAll(msDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(msDir, "bootmgfw.efi"), shimBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(msDir, "bootmgfw-real.efi"), shimBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := repairWindowsEFISystemPartition(esp, shimPath); err == nil {
			t.Fatal("repairWindowsEFISystemPartition succeeded when bootmgfw-real.efi was a shim")
		}
	})
}
