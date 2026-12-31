package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/apple/foundation"
	"github.com/tmc/cove/internal/vmrun"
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

func TestWindowsRequiresFreshEFIStore(t *testing.T) {
	oldROM := windowsEFIRomPath
	t.Cleanup(func() { windowsEFIRomPath = oldROM })

	tests := []struct {
		name      string
		rcROM     string
		globalROM string
		want      bool
	}{
		{name: "stock Apple EFI", want: true},
		{name: "whitespace only", rcROM: "  ", globalROM: "\t", want: true},
		{name: "run config custom ROM", rcROM: "/tmp/OVMF.fd", want: false},
		{name: "global custom ROM", globalROM: "/tmp/OVMF.fd", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			windowsEFIRomPath = tt.globalROM
			got := windowsRequiresFreshEFIStore(vmrun.RunConfig{WindowsEFIRomPath: tt.rcROM})
			if got != tt.want {
				t.Fatalf("windowsRequiresFreshEFIStore() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPrepareWindowsEFIVariableStore(t *testing.T) {
	oldROM := windowsEFIRomPath
	t.Cleanup(func() { windowsEFIRomPath = oldROM })
	windowsEFIRomPath = ""

	tests := []struct {
		name           string
		rc             vmrun.RunConfig
		setup          func(t *testing.T, dir, disk string) (checkAfter func(t *testing.T))
		wantAction     windowsEFIStoreAction
		wantNVRAMExist bool
		wantBackups    int
		wantErr        bool
	}{
		{
			name:           "fresh boot without nvram",
			wantAction:     windowsEFIStoreFresh,
			wantNVRAMExist: false,
			wantBackups:    0,
		},
		{
			name: "relaunch on same disk resets existing nvram",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				if _, err := ensureFreshWindowsNVRAMForDisk(dir, disk); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "efi.nvram"), []byte("Boot0001-windows-boot-manager"), 0o600); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantAction:     windowsEFIStoreResetForGOPShim,
			wantNVRAMExist: false,
			wantBackups:    0,
		},
		{
			name: "cloned vm with parent nvram and no marker resets cleanly",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				if err := os.WriteFile(filepath.Join(dir, "efi.nvram"), []byte("parent-Boot0001"), 0o600); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantAction:     windowsEFIStoreResetForGOPShim,
			wantNVRAMExist: false,
			wantBackups:    0,
		},
		{
			name: "replaced disk archives prior nvram",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				nvram := filepath.Join(dir, "efi.nvram")
				if err := os.WriteFile(nvram, []byte("old-disk-nvram"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := ensureFreshWindowsNVRAMForDisk(dir, disk); err != nil {
					t.Fatal(err)
				}
				replacement := filepath.Join(dir, "replacement.img")
				if err := os.WriteFile(replacement, []byte("disk-v2"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(replacement, disk); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantAction:     windowsEFIStoreArchivedForDisk,
			wantNVRAMExist: false,
			wantBackups:    1,
		},
		{
			name: "empty corrupted nvram is archived",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				if err := os.WriteFile(filepath.Join(dir, "efi.nvram"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantAction:     windowsEFIStoreArchivedForDisk,
			wantNVRAMExist: false,
			wantBackups:    1,
		},
		{
			name: "read-only nvram on same disk resets cleanly",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				if _, err := ensureFreshWindowsNVRAMForDisk(dir, disk); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "efi.nvram"), []byte("readonly-nvram"), 0o444); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantAction:     windowsEFIStoreResetForGOPShim,
			wantNVRAMExist: false,
			wantBackups:    0,
		},
		{
			name: "symlink nvram is unlinked without touching target",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				target := filepath.Join(t.TempDir(), "outside.nvram")
				if err := os.WriteFile(target, []byte("keep-me"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, filepath.Join(dir, "efi.nvram")); err != nil {
					t.Fatal(err)
				}
				return func(t *testing.T) {
					got, err := os.ReadFile(target)
					if err != nil || string(got) != "keep-me" {
						t.Fatalf("symlink target = %q, %v; want keep-me", got, err)
					}
				}
			},
			wantAction:     windowsEFIStoreResetForGOPShim,
			wantNVRAMExist: false,
			wantBackups:    0,
		},
		{
			name: "directory at nvram path returns error",
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				if err := os.Mkdir(filepath.Join(dir, "efi.nvram"), 0o755); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantErr: true,
		},
		{
			name: "custom EFI ROM preserves existing nvram on same disk",
			rc:   vmrun.RunConfig{WindowsEFIRomPath: "/tmp/custom-ovmf.fd"},
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				nvram := filepath.Join(dir, "efi.nvram")
				if err := os.WriteFile(nvram, []byte("custom-rom-vars"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := ensureFreshWindowsNVRAMForDisk(dir, disk); err != nil {
					t.Fatal(err)
				}
				return func(t *testing.T) {
					got, err := os.ReadFile(nvram)
					if err != nil || string(got) != "custom-rom-vars" {
						t.Fatalf("custom ROM nvram = %q, %v; want custom-rom-vars", got, err)
					}
				}
			},
			wantAction:     windowsEFIStorePreserved,
			wantNVRAMExist: true,
			wantBackups:    0,
		},
		{
			name:           "custom EFI ROM fresh boot without nvram",
			rc:             vmrun.RunConfig{WindowsEFIRomPath: "/tmp/custom-ovmf.fd"},
			wantAction:     windowsEFIStoreFresh,
			wantNVRAMExist: false,
			wantBackups:    0,
		},
		{
			name: "custom EFI ROM still archives nvram when disk replaced",
			rc:   vmrun.RunConfig{WindowsEFIRomPath: "/tmp/custom-ovmf.fd"},
			setup: func(t *testing.T, dir, disk string) func(*testing.T) {
				nvram := filepath.Join(dir, "efi.nvram")
				if err := os.WriteFile(nvram, []byte("old-rom-vars"), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := ensureFreshWindowsNVRAMForDisk(dir, disk); err != nil {
					t.Fatal(err)
				}
				replacement := filepath.Join(dir, "replacement.img")
				if err := os.WriteFile(replacement, []byte("disk-v2"), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(replacement, disk); err != nil {
					t.Fatal(err)
				}
				return nil
			},
			wantAction:     windowsEFIStoreArchivedForDisk,
			wantNVRAMExist: false,
			wantBackups:    1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			disk := filepath.Join(dir, "windows-disk.img")
			if err := os.WriteFile(disk, []byte("disk-v1"), 0o600); err != nil {
				t.Fatal(err)
			}
			var checkAfter func(*testing.T)
			if tt.setup != nil {
				checkAfter = tt.setup(t, dir, disk)
			}

			got, err := prepareWindowsEFIVariableStore(dir, disk, tt.rc)
			if tt.wantErr {
				if err == nil {
					t.Fatal("prepareWindowsEFIVariableStore() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("prepareWindowsEFIVariableStore(): %v", err)
			}
			if got != tt.wantAction {
				t.Fatalf("action = %v, want %v", got, tt.wantAction)
			}
			_, statErr := os.Lstat(filepath.Join(dir, "efi.nvram"))
			if gotExist := statErr == nil; gotExist != tt.wantNVRAMExist {
				t.Fatalf("efi.nvram exists = %v (err=%v), want %v", gotExist, statErr, tt.wantNVRAMExist)
			}
			backups, err := filepath.Glob(filepath.Join(dir, "previous-efi-*", "efi.nvram"))
			if err != nil {
				t.Fatal(err)
			}
			if len(backups) != tt.wantBackups {
				t.Fatalf("backups = %d (%v), want %d", len(backups), backups, tt.wantBackups)
			}
			if checkAfter != nil {
				checkAfter(t)
			}
		})
	}
}

func TestPrepareWindowsEFIVariableStoreRepeatedRelaunches(t *testing.T) {
	oldROM := windowsEFIRomPath
	t.Cleanup(func() { windowsEFIRomPath = oldROM })
	windowsEFIRomPath = ""

	dir := t.TempDir()
	disk := filepath.Join(dir, "windows-disk.img")
	if err := os.WriteFile(disk, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	nvramPath := filepath.Join(dir, "efi.nvram")

	for boot := 1; boot <= 3; boot++ {
		action, err := prepareWindowsEFIVariableStore(dir, disk, vmrun.RunConfig{})
		if err != nil {
			t.Fatalf("boot %d prepareWindowsEFIVariableStore: %v", boot, err)
		}
		wantAction := windowsEFIStoreResetForGOPShim
		if boot == 1 {
			wantAction = windowsEFIStoreFresh
		}
		if action != wantAction {
			t.Fatalf("boot %d action = %v, want %v", boot, action, wantAction)
		}
		if _, err := createWindowsEFIBootLoader(nvramPath, vmrun.RunConfig{}); err != nil {
			t.Fatalf("boot %d createWindowsEFIBootLoader: %v", boot, err)
		}
		info, err := os.Stat(nvramPath)
		if err != nil || info.Size() == 0 {
			t.Fatalf("boot %d efi.nvram = (%v, %v), want non-empty", boot, info, err)
		}
	}

	backups, err := filepath.Glob(filepath.Join(dir, "previous-efi-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 0 {
		t.Fatalf("repeated same-disk relaunches accumulated backups: %v", backups)
	}
}

func TestCreateWindowsEFIBootLoader(t *testing.T) {
	oldROM := windowsEFIRomPath
	t.Cleanup(func() { windowsEFIRomPath = oldROM })
	windowsEFIRomPath = ""

	t.Run("relaunch replaces poisoned boot order store with fresh VZ store", func(t *testing.T) {
		dir := t.TempDir()
		disk := filepath.Join(dir, "windows-disk.img")
		if err := os.WriteFile(disk, []byte("disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		nvramPath := filepath.Join(dir, "efi.nvram")
		poisoned := []byte("Boot0001\x00\\EFI\\Microsoft\\Boot\\bootmgfw.efi\x00BootOrder")
		if err := os.WriteFile(nvramPath, poisoned, 0o600); err != nil {
			t.Fatal(err)
		}

		action, err := prepareWindowsEFIVariableStore(dir, disk, vmrun.RunConfig{})
		if err != nil {
			t.Fatalf("prepareWindowsEFIVariableStore: %v", err)
		}
		if action != windowsEFIStoreResetForGOPShim {
			t.Fatalf("action = %v, want windowsEFIStoreResetForGOPShim", action)
		}
		bl, err := createWindowsEFIBootLoader(nvramPath, vmrun.RunConfig{})
		if err != nil {
			t.Fatalf("createWindowsEFIBootLoader: %v", err)
		}
		if bl.ID == 0 {
			t.Fatal("createWindowsEFIBootLoader returned nil bootloader")
		}
		fresh, err := os.ReadFile(nvramPath)
		if err != nil {
			t.Fatalf("read fresh efi.nvram: %v", err)
		}
		if len(fresh) == 0 {
			t.Fatal("fresh efi.nvram is empty")
		}
		if bytes.Contains(fresh, []byte("bootmgfw.efi")) {
			t.Fatal("fresh efi.nvram still contains poisoned bootmgfw.efi entry")
		}
	})

	t.Run("missing custom ROM returns error", func(t *testing.T) {
		dir := t.TempDir()
		_, err := createWindowsEFIBootLoader(filepath.Join(dir, "efi.nvram"), vmrun.RunConfig{
			WindowsEFIRomPath: filepath.Join(dir, "missing-ovmf.fd"),
		})
		if err == nil || !strings.Contains(err.Error(), "windows EFI ROM not found") {
			t.Fatalf("err = %v, want windows EFI ROM not found", err)
		}
	})
}

func TestWindowsVZStopResult(t *testing.T) {
	launchErr := errors.New("start failed")
	for _, tt := range []struct {
		name             string
		runErr           error
		stoppedWithError bool
	}{
		{"clean", nil, false},
		{"launch", launchErr, false},
		{"unexpected", nil, true},
		{"both", launchErr, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stop := windowsVZStop{failure: make(chan error, 1)}
			if tt.stoppedWithError {
				stop.record(foundation.NSError{})
				stop.record(foundation.NSError{})
			}
			err := stop.result(tt.runErr)
			if errors.Is(err, launchErr) != (tt.runErr != nil) || (err != nil && strings.Contains(err.Error(), "windows VZ stopped with error")) != tt.stoppedWithError {
				t.Fatalf("result = %v", err)
			}
		})
	}
}
