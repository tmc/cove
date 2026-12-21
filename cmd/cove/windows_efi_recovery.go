package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

const windowsNVRAMDiskMarker = "efi.nvram.disk"

func windowsDiskIdentity(diskPath string) (string, error) {
	abs, err := filepath.Abs(diskPath)
	if err != nil {
		return "", fmt.Errorf("resolve disk path: %w", err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("stat disk image: %w", err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Sprintf("path=%s\n", abs), nil
	}
	return fmt.Sprintf("dev=%d\nino=%d\npath=%s\n", st.Dev, st.Ino, abs), nil
}

// ensureFreshWindowsNVRAMForDisk archives a stale or empty efi.nvram when the
// VM directory is pointed at a newly created or replaced disk image. Existing
// valid stores without a marker are bound in place so ordinary boots keep their
// UEFI variables.
func ensureFreshWindowsNVRAMForDisk(efiDir, diskPath string) (bool, error) {
	diskID, err := windowsDiskIdentity(diskPath)
	if err != nil {
		return false, err
	}
	nvramPath := filepath.Join(efiDir, "efi.nvram")
	markerPath := filepath.Join(efiDir, windowsNVRAMDiskMarker)

	info, statErr := os.Stat(nvramPath)
	if os.IsNotExist(statErr) {
		if err := atomicWriteFileCleanup(markerPath, []byte(diskID), 0o600); err != nil {
			return false, fmt.Errorf("write EFI disk binding: %w", err)
		}
		return false, nil
	}
	if statErr != nil {
		return false, fmt.Errorf("stat EFI variable store: %w", statErr)
	}

	archived := false
	if info.Size() == 0 {
		if err := archiveWindowsNVRAM(efiDir); err != nil {
			return false, fmt.Errorf("archive empty EFI variable store: %w", err)
		}
		archived = true
	} else if prev, err := os.ReadFile(markerPath); err == nil {
		if string(prev) != diskID {
			if err := archiveWindowsNVRAM(efiDir); err != nil {
				return false, fmt.Errorf("archive stale EFI variable store: %w", err)
			}
			archived = true
		}
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("read EFI disk binding: %w", err)
	}

	if err := atomicWriteFileCleanup(markerPath, []byte(diskID), 0o600); err != nil {
		return archived, fmt.Errorf("write EFI disk binding: %w", err)
	}
	return archived, nil
}

type windowsEFIRepairResult struct {
	UpdatedBootManager    bool
	InstalledVendorShim   bool
	InstalledFallbackShim bool
	ArchivedNVRAM         bool
}

func isWindowsGOPShimBytes(data []byte) bool {
	return bytes.Contains(data, []byte("cove Windows-on-VZ GOP SHIM"))
}

// repairWindowsEFISystemPartition restores the Cove ARM64 GOP shim on a mounted
// EFI System Partition after a Windows Update or boot repair overwrites
// \EFI\Microsoft\Boot\bootmgfw.efi or \EFI\Boot\BOOTAA64.EFI.
func repairWindowsEFISystemPartition(espMount, shimPath string) (windowsEFIRepairResult, error) {
	var res windowsEFIRepairResult
	if err := checkWindowsARM64Executable(shimPath, true); err != nil {
		return res, fmt.Errorf("validate GOP shim: %w", err)
	}
	shimBytes, err := os.ReadFile(shimPath)
	if err != nil {
		return res, fmt.Errorf("read GOP shim: %w", err)
	}

	msDir := filepath.Join(espMount, "EFI", "Microsoft", "Boot")
	bootDir := filepath.Join(espMount, "EFI", "Boot")
	vendorPath := filepath.Join(msDir, "bootmgfw.efi")
	realPath := filepath.Join(msDir, "bootmgfw-real.efi")
	fallbackPath := filepath.Join(bootDir, "BOOTAA64.EFI")

	if err := os.MkdirAll(msDir, 0o755); err != nil {
		return res, fmt.Errorf("create Microsoft EFI directory: %w", err)
	}
	if err := os.MkdirAll(bootDir, 0o755); err != nil {
		return res, fmt.Errorf("create fallback EFI directory: %w", err)
	}

	if vendorBytes, err := os.ReadFile(vendorPath); err == nil {
		if !bytes.Equal(vendorBytes, shimBytes) && !isWindowsGOPShimBytes(vendorBytes) {
			if err := atomicWriteFileCleanup(realPath, vendorBytes, 0o644); err != nil {
				return res, fmt.Errorf("preserve updated Windows Boot Manager: %w", err)
			}
			res.UpdatedBootManager = true
		}
	} else if !os.IsNotExist(err) {
		return res, fmt.Errorf("read vendor bootmgfw.efi: %w", err)
	}

	realBytes, err := os.ReadFile(realPath)
	if os.IsNotExist(err) {
		// Fall back to BOOTAA64.EFI only if it contains a non-shim boot manager.
		if fbBytes, fbErr := os.ReadFile(fallbackPath); fbErr == nil && len(fbBytes) > 0 && !isWindowsGOPShimBytes(fbBytes) {
			if err := atomicWriteFileCleanup(realPath, fbBytes, 0o644); err != nil {
				return res, fmt.Errorf("preserve fallback Windows Boot Manager: %w", err)
			}
			res.UpdatedBootManager = true
			realBytes = fbBytes
		} else {
			return res, fmt.Errorf("cannot locate genuine Windows Boot Manager (bootmgfw-real.efi missing)")
		}
	} else if err != nil {
		return res, fmt.Errorf("read bootmgfw-real.efi: %w", err)
	}
	if len(realBytes) == 0 || isWindowsGOPShimBytes(realBytes) {
		return res, fmt.Errorf("bootmgfw-real.efi is empty or already a GOP shim; refusing to create a boot loop")
	}

	if cur, err := os.ReadFile(vendorPath); err != nil || !bytes.Equal(cur, shimBytes) {
		if err := atomicWriteFileCleanup(vendorPath, shimBytes, 0o644); err != nil {
			return res, fmt.Errorf("install vendor GOP shim: %w", err)
		}
		res.InstalledVendorShim = true
	}
	if cur, err := os.ReadFile(fallbackPath); err != nil || !bytes.Equal(cur, shimBytes) {
		if err := atomicWriteFileCleanup(fallbackPath, shimBytes, 0o644); err != nil {
			return res, fmt.Errorf("install fallback GOP shim: %w", err)
		}
		res.InstalledFallbackShim = true
	}
	return res, nil
}

// recoverWindowsVZEFIState repairs the ESP and archives stale UEFI NVRAM so
// the next cold boot starts through the GOP shim cleanly.
func recoverWindowsVZEFIState(vmDir, espMount, shimPath string) (windowsEFIRepairResult, error) {
	res, err := repairWindowsEFISystemPartition(espMount, shimPath)
	if err != nil {
		return res, err
	}
	nvramPath := filepath.Join(vmDir, "efi.nvram")
	if _, err := os.Lstat(nvramPath); err == nil {
		if err := archiveWindowsNVRAM(vmDir); err != nil {
			return res, fmt.Errorf("archive stale EFI variable store: %w", err)
		}
		res.ArchivedNVRAM = true
	} else if !os.IsNotExist(err) {
		return res, fmt.Errorf("stat EFI variable store: %w", err)
	}
	return res, nil
}
