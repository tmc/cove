package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	pvz "github.com/tmc/apple/private/virtualization"
	vz "github.com/tmc/apple/virtualization"
	platformx "github.com/tmc/apple/x/vzkit/platform"
	"github.com/tmc/cove/internal/vmrun"
)

const windowsNVRAMDiskMarker = "efi.nvram.disk"

type windowsEFIStoreAction int

const (
	windowsEFIStoreFresh windowsEFIStoreAction = iota
	windowsEFIStorePreserved
	windowsEFIStoreArchivedForDisk
	windowsEFIStoreResetForGOPShim
)

func windowsEFIRomPathForRun(rc vmrun.RunConfig) string {
	if p := strings.TrimSpace(rc.WindowsEFIRomPath); p != "" {
		return p
	}
	return strings.TrimSpace(windowsEFIRomPath)
}

// Apple's built-in VZEFIBootLoader provides only PixelBltOnly GOP, so Windows
// must boot through the guest ESP fallback \EFI\BOOT\BOOTAA64.EFI GOP shim.
// Windows writes a Boot000x entry pointing directly at
// \EFI\Microsoft\Boot\bootmgfw.efi ahead of the fallback entry in BootOrder on
// every boot; reusing that store on relaunch bypasses the shim and causes VZ
// to stop immediately.
func windowsRequiresFreshEFIStore(rc vmrun.RunConfig) bool {
	return windowsEFIRomPathForRun(rc) == ""
}

func resetWindowsEFIStoreFile(efiStorePath string) (bool, error) {
	info, err := os.Lstat(efiStorePath)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("stat windows EFI variable store: %w", err)
	}
	if info.IsDir() {
		return false, fmt.Errorf("windows EFI variable store path is a directory: %s", efiStorePath)
	}
	if err := os.Remove(efiStorePath); err != nil {
		return false, fmt.Errorf("reset windows EFI variable store: %w", err)
	}
	return true, nil
}

func prepareWindowsEFIVariableStore(efiDir, diskPath string, rc vmrun.RunConfig) (windowsEFIStoreAction, error) {
	archived, err := ensureFreshWindowsNVRAMForDisk(efiDir, diskPath)
	if err != nil {
		return windowsEFIStoreFresh, err
	}
	if archived {
		return windowsEFIStoreArchivedForDisk, nil
	}

	nvramPath := filepath.Join(efiDir, "efi.nvram")
	if !windowsRequiresFreshEFIStore(rc) {
		if _, err := os.Lstat(nvramPath); os.IsNotExist(err) {
			return windowsEFIStoreFresh, nil
		} else if err != nil {
			return windowsEFIStoreFresh, fmt.Errorf("stat windows EFI variable store: %w", err)
		}
		return windowsEFIStorePreserved, nil
	}

	existed, err := resetWindowsEFIStoreFile(nvramPath)
	if err != nil {
		return windowsEFIStoreFresh, err
	}
	if existed {
		return windowsEFIStoreResetForGOPShim, nil
	}
	return windowsEFIStoreFresh, nil
}

func createWindowsEFIBootLoader(efiStorePath string, rc vmrun.RunConfig) (vz.VZEFIBootLoader, error) {
	romPath := windowsEFIRomPathForRun(rc)
	if romPath != "" {
		romPath = resolvePath(romPath)
		if _, err := os.Stat(romPath); err != nil {
			return vz.VZEFIBootLoader{}, fmt.Errorf("windows EFI ROM not found: %w", err)
		}
	}

	bootloader, created, err := platformx.CreateEFIBootLoader(efiStorePath)
	if err != nil {
		return bootloader, err
	}
	if created {
		fmt.Println("  Creating EFI variable store...")
	} else {
		fmt.Println("  Loading existing EFI variable store...")
	}
	if romPath != "" {
		romURL := foundation.NewURLFileURLWithPath(romPath)
		if romURL.ID == 0 {
			return bootloader, fmt.Errorf("create windows EFI ROM url")
		}
		romURL.Retain()
		if err := (pvz.VZEFIBootLoader{VZEFIBootLoader: bootloader}).SetROMImageURL(romURL); err != nil {
			return bootloader, fmt.Errorf("set windows EFI ROM: %w", err)
		}
		fmt.Printf("  Windows EFI ROM: %s\n", romPath)
	}
	return bootloader, nil
}

// VZ reports some failures through the delegate before entering the
// stopped state. Polling the final state alone loses the failure.
type windowsVZStop struct {
	failure chan error
}

func (s windowsVZStop) record(err foundation.NSError) {
	if vmBootTransitionInProgress() {
		return
	}
	var cause error = errors.New("unknown virtualization error")
	if err.ID != 0 {
		cause = nsErrorSnapshot{domain: err.Domain(), code: err.Code(), description: err.LocalizedDescription()}
	}
	select {
	case s.failure <- fmt.Errorf("windows VZ stopped with error: %w", cause):
	default:
	}
}

func (s windowsVZStop) result(runErr error) error {
	select {
	case err := <-s.failure:
		return errors.Join(runErr, err)
	default:
		return runErr
	}
}

func runWithWindowsVZDelegate(vm vz.VZVirtualMachine, queue dispatch.Queue, run func() error) error {
	stop := windowsVZStop{failure: make(chan error, 1)}
	delegate := vz.NewVZVirtualMachineDelegate(vz.VZVirtualMachineDelegateConfig{
		VirtualMachineDidStopWithError: func(_ vz.VZVirtualMachine, err foundation.NSError) {
			stop.record(err)
		},
	})
	if delegate.ID == 0 {
		return errors.New("create Windows VZ stop delegate")
	}
	defer delegate.Release()
	queue.Sync(func() { vm.SetDelegate(delegate) })
	err := run()
	// Drain callbacks on the VM's serial queue before reading the result.
	queue.Sync(func() { vm.SetDelegate(vz.VZVirtualMachineDelegateObject{}) })
	return stop.result(err)
}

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
