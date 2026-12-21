package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	pvz "github.com/tmc/apple/private/virtualization"
	"github.com/tmc/apple/security"
	vz "github.com/tmc/apple/virtualization"
	audiox "github.com/tmc/apple/x/vzkit/audio"
	"github.com/tmc/apple/x/vzkit/clipboard"
	configx "github.com/tmc/apple/x/vzkit/config"
	displayx "github.com/tmc/apple/x/vzkit/display"
	serialx "github.com/tmc/apple/x/vzkit/exp/serial"
	"github.com/tmc/apple/x/vzkit/framebuffer"
	platformx "github.com/tmc/apple/x/vzkit/platform"
	storagex "github.com/tmc/apple/x/vzkit/storage"
	windowsconfig "github.com/tmc/apple/x/vzkit/windowsconfig"
	"github.com/tmc/cove/internal/guestplan"
	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmrun"
	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/windows/esd"
	"github.com/tmc/cove/internal/wintransport"
)

type windowsGraphics string

const (
	windowsGraphicsLinearFramebuffer windowsGraphics = "linear-framebuffer"
	windowsGraphicsVirtio            windowsGraphics = "virtio"
)

type windowsSerial string

const (
	windowsSerialVirtio windowsSerial = "virtio"
	windowsSerialPL011  windowsSerial = "pl011"
	windowsSerial16550  windowsSerial = "16550"
)

// windowsMediaTopology selects how many synthetic install/support devices the
// Windows VM is built with. full attaches the autounattend and virtio driver
// ISOs plus sound, balloon, and socket devices; minimal and probe drop them for
// bring-up experiments.
type windowsMediaTopology string

const (
	windowsMediaFull    windowsMediaTopology = "full"
	windowsMediaMinimal windowsMediaTopology = "minimal"
	windowsMediaProbe   windowsMediaTopology = "probe"
)

func parseWindowsMediaTopology(s string) (windowsMediaTopology, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(windowsMediaFull):
		return windowsMediaFull, nil
	case string(windowsMediaMinimal):
		return windowsMediaMinimal, nil
	case string(windowsMediaProbe):
		return windowsMediaProbe, nil
	default:
		return "", fmt.Errorf("invalid COVE_WINDOWS_MEDIA_TOPOLOGY %q (must be full, minimal, or probe)", s)
	}
}

func parseWindowsGraphicsMode(s string) (windowsGraphics, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(windowsGraphicsVirtio):
		return windowsGraphicsVirtio, nil
	case string(windowsGraphicsLinearFramebuffer), "linear", "framebuffer":
		return windowsGraphicsLinearFramebuffer, nil
	default:
		return "", fmt.Errorf("invalid -windows-graphics %q (must be linear-framebuffer or virtio)", s)
	}
}

func parseWindowsSerialMode(s string) (windowsSerial, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(windowsSerialVirtio):
		return windowsSerialVirtio, nil
	case string(windowsSerialPL011):
		return windowsSerialPL011, nil
	case string(windowsSerial16550):
		return windowsSerial16550, nil
	default:
		return "", fmt.Errorf("invalid -windows-serial %q (must be virtio, pl011, or 16550)", s)
	}
}

func buildWindowsVMConfigurationWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, diskImagePath string) (vz.VZVirtualMachineConfiguration, error) {
	config, err := buildWindowsBaseConfigurationWithConfig(rc, hc, "run")
	if err != nil {
		return config, err
	}

	storage, err := windowsRunDisk(diskImagePath, rc.WindowsOverlayDir)
	if err != nil {
		return config, err
	}
	storageDevices := []vz.VZStorageDeviceConfiguration{storage}

	if rc.ISOPath != "" {
		isoStorage, err := windowsUSBStorageDevice(resolvePath(rc.ISOPath), true)
		if err != nil {
			return config, fmt.Errorf("attach windows ISO: %w", err)
		}
		storageDevices = append(storageDevices, isoStorage)
	}
	config.SetStorageDevices(storageDevices)

	if len(usbDevices) > 0 {
		if err := AddUSBStorageToConfig(config, usbDevices); err != nil {
			return config, fmt.Errorf("add USB storage: %w", err)
		}
	}
	return config, nil
}

func buildWindowsInstallConfiguration(rc vmrun.RunConfig, hc vmrun.HostConfig, diskImagePath, windowsISO, bootImage string) (vz.VZVirtualMachineConfiguration, error) {
	config, err := buildWindowsBaseConfigurationWithConfig(rc, hc, "install")
	if err != nil {
		return config, err
	}

	bootImageReadOnly := false
	if v := os.Getenv("COVE_WINDOWS_BOOT_IMAGE_WRITABLE"); v == "0" || strings.EqualFold(v, "false") {
		bootImageReadOnly = true
	}
	var bootStorage vz.VZStorageDeviceConfiguration
	switch strings.ToLower(os.Getenv("COVE_WINDOWS_BOOT_IMAGE_DEVICE")) {
	case "", "usb":
		bootStorage, err = windowsUSBStorageDevice(bootImage, bootImageReadOnly)
	case "nvme":
		bootStorage, err = windowsNVMeStorageDevice(bootImage, bootImageReadOnly)
		fmt.Println("  Windows EFI boot image: NVMe")
	default:
		return config, fmt.Errorf("invalid COVE_WINDOWS_BOOT_IMAGE_DEVICE %q", os.Getenv("COVE_WINDOWS_BOOT_IMAGE_DEVICE"))
	}
	if err != nil {
		return config, fmt.Errorf("attach EFI boot image: %w", err)
	}
	if !bootImageReadOnly {
		fmt.Println("  Windows EFI boot image: writable")
	}
	diskStorage, err := windowsNVMeStorageDevice(diskImagePath, false)
	if err != nil {
		return config, err
	}

	storageDevices := []vz.VZStorageDeviceConfiguration{
		bootStorage,
		diskStorage,
	}
	if windowsISO != bootImage {
		isoStorage, err := windowsUSBStorageDevice(windowsISO, true)
		if err != nil {
			return config, fmt.Errorf("attach windows ISO: %w", err)
		}
		storageDevices = append(storageDevices, isoStorage)
		topology, err := parseWindowsMediaTopology(os.Getenv("COVE_WINDOWS_MEDIA_TOPOLOGY"))
		if err != nil {
			return config, err
		}
		if topology != windowsMediaMinimal {
			autounattendISO, err := winsetup.CreateAutounattendISO(hc.VMDir, winsetup.DefaultProvisionConfig())
			if err != nil {
				return config, fmt.Errorf("create windows autounattend ISO: %w", err)
			}
			autounattendStorage, err := windowsUSBStorageDevice(autounattendISO, true)
			if err != nil {
				return config, fmt.Errorf("attach windows autounattend ISO: %w", err)
			}
			virtioISO, err := winsetup.EnsureVirtIODriversISO("")
			if err != nil {
				return config, fmt.Errorf("ensure windows virtio drivers ISO: %w", err)
			}
			virtioStorage, err := windowsUSBStorageDevice(virtioISO, true)
			if err != nil {
				return config, fmt.Errorf("attach windows virtio drivers ISO: %w", err)
			}
			storageDevices = append(storageDevices, virtioStorage, autounattendStorage)
		}
	}
	config.SetStorageDevices(storageDevices)
	return config, nil
}

func buildWindowsBaseConfigurationWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, action string) (vz.VZVirtualMachineConfiguration, error) {
	plan, err := guestplan.Windows(rc, hc)
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, err
	}
	netConfig, err := ParseNetworkMode(plan.Network.Mode)
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, fmt.Errorf("parse network mode: %w", err)
	}
	builderNetwork := windowsconfig.Network{Config: netConfig}
	if netConfig.Mode == NetworkModeFileHandle || netConfig.Mode == NetworkModeNone {
		builderNetwork = windowsconfig.Network{}
	} else if mac := loadOrCreateMACAddressForVM(hc.VMDir); mac.ID != 0 {
		builderNetwork.MAC = &mac
	}

	graphicsMode, err := parseWindowsGraphicsMode(rc.WindowsGraphicsMode)
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, err
	}
	var displayConfigs []displayx.Config
	if graphicsMode == windowsGraphicsVirtio {
		displayConfigs = make([]displayx.Config, 0, len(plan.Display))
		for _, d := range plan.Display {
			displayConfigs = append(displayConfigs, displayx.Config{Width: d.Width, Height: d.Height, PPI: d.PPI})
		}
	}
	topology, err := parseWindowsMediaTopology(os.Getenv("COVE_WINDOWS_MEDIA_TOPOLOGY"))
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, err
	}
	minimalTopology := topology == windowsMediaMinimal
	probeTopology := topology == windowsMediaProbe
	config, err := windowsconfig.Build(windowsconfig.Config{
		CPUCount:      plan.CPUCount,
		MemoryGB:      plan.MemoryGB,
		Display:       displayConfigs,
		Network:       builderNetwork,
		Keyboard:      true,
		Pointing:      true,
		Entropy:       true,
		USBController: true,
		MemoryBalloon: !minimalTopology,
		Socket:        !minimalTopology && !probeTopology && sandboxAllowsVsock(),
	})
	if err != nil {
		return config, fmt.Errorf("build windows device config: %w", err)
	}
	if !minimalTopology && !probeTopology {
		if err := audiox.AddDevice(config, audiox.Config{OutputEnabled: true}); err != nil {
			return config, fmt.Errorf("configure windows audio: %w", err)
		}
		if rc.EnableClipboard {
			device, err := clipboard.NewConfig()
			if err != nil {
				return config, fmt.Errorf("configure windows clipboard: %w", err)
			}
			config.SetConsoleDevices([]vz.VZConsoleDeviceConfiguration{device.VZConsoleDeviceConfiguration})
		}
	}

	platformConfig := vz.NewVZGenericPlatformConfiguration()
	if err := enableWindowsVZPMUEmulation(platformConfig, action, rc, hc); err != nil {
		return config, err
	}
	if err := enableWindowsVZExtensions(platformConfig); err != nil {
		return config, err
	}
	machineID, err := loadOrCreateWindowsMachineIdentifier(hc.VMDir)
	if err != nil {
		return config, err
	}
	platformConfig.SetMachineIdentifier(&machineID)
	config.SetPlatform(&platformConfig.VZPlatformConfiguration)

	efiDir := hc.VMDir
	if rc.WindowsOverlayDir != "" {
		efiDir = rc.WindowsOverlayDir
	}
	bootloader, err := createEFIBootLoaderAt(filepath.Join(efiDir, "efi.nvram"))
	if err != nil {
		return config, err
	}
	config.SetBootLoader(&bootloader.VZBootLoader)

	switch graphicsMode {
	case windowsGraphicsLinearFramebuffer:
		if err := setWindowsLinearFramebufferGraphicsDevice(config); err != nil {
			return config, err
		}
	case windowsGraphicsVirtio:
		fmt.Println("  Windows graphics: VirtIO")
	}

	if netConfig.Mode == NetworkModeFileHandle {
		networkDeviceConfig, err := CreateNetworkDeviceConfiguration(netConfig)
		if err != nil {
			return config, fmt.Errorf("create network device: %w", err)
		}
		configx.SetNetworkDevices(config, networkDeviceConfig)
	}

	if volumeConfigs, err := createVolumeConfigs(getEffectiveVolumes()); err != nil {
		fmt.Printf("warning: volume config: %v\n", err)
	} else if len(volumeConfigs) > 0 {
		setDirectorySharingDevicesMulti(config, volumeConfigs)
	}

	serialConfig, err := createWindowsSerialConsoleConfigWithConfig(rc)
	if err != nil {
		return config, err
	}
	if serialConfig.ID != 0 {
		configx.SetSerialPorts(config, serialConfig)
		fmt.Println("  Serial console attached")
	}

	if err := applyPrivateVMConfigurationWithRunConfig(config, rc); err != nil {
		return config, err
	}
	return config, nil
}

func checkWindowsVZDevices(rc vmrun.RunConfig) error {
	graphics, err := parseWindowsGraphicsMode(rc.WindowsGraphicsMode)
	if err != nil {
		return err
	}
	serial, err := parseWindowsSerialMode(rc.WindowsSerialMode)
	if err != nil {
		return err
	}
	if graphics != windowsGraphicsLinearFramebuffer && serial == windowsSerialVirtio {
		return nil
	}
	ok, err := windowsVZEntitlementProbe("com.apple.private.virtualization")
	if err != nil {
		return fmt.Errorf("check com.apple.private.virtualization: %w", err)
	}
	if !ok {
		return fmt.Errorf("PL011, 16550 serial, and linear framebuffer require com.apple.private.virtualization; use -windows-serial virtio -windows-graphics virtio")
	}
	return nil
}

func createWindowsSerialConsoleConfigWithConfig(rc vmrun.RunConfig) (vz.VZSerialPortConfiguration, error) {
	mode, err := parseWindowsSerialMode(rc.WindowsSerialMode)
	if err != nil {
		return vz.VZSerialPortConfiguration{}, err
	}
	if mode == windowsSerialVirtio {
		return createSerialConsoleConfig(), nil
	}
	attachment, ok := createSerialPortAttachment()
	if !ok {
		return vz.VZSerialPortConfiguration{}, nil
	}
	switch mode {
	case windowsSerialPL011:
		serialConfig, err := serialx.New(serialx.PL011, attachment.VZSerialPortAttachment)
		if err != nil {
			return vz.VZSerialPortConfiguration{}, err
		}
		fmt.Println("  Windows serial: PL011")
		return serialConfig, nil
	case windowsSerial16550:
		serialConfig, err := serialx.New(serialx.UART, attachment.VZSerialPortAttachment)
		if err != nil {
			return vz.VZSerialPortConfiguration{}, err
		}
		fmt.Println("  Windows serial: 16550")
		return serialConfig, nil
	default:
		return vz.VZSerialPortConfiguration{}, fmt.Errorf("unsupported Windows serial mode: %s", mode)
	}
}

func setWindowsLinearFramebufferGraphicsDevice(config vz.VZVirtualMachineConfiguration) error {
	width, height := windowsDisplaySize()
	err := framebuffer.SetLinearFramebufferGraphicsDevice(config, framebuffer.LinearFramebufferConfig{
		Width:  width,
		Height: height,
	})
	if err != nil {
		return err
	}
	fmt.Printf("  Windows graphics: linear framebuffer %dx%d\n", width, height)
	return nil
}

func windowsDisplaySize() (int, int) {
	displayConfigs := []displayx.Config(displays)
	if len(displayConfigs) == 0 {
		return 1920, 1200
	}
	return displayConfigs[0].Width, displayConfigs[0].Height
}

func windowsNVMeStorageDevice(path string, readOnly bool) (vz.VZStorageDeviceConfiguration, error) {
	attachment, err := createSystemDiskAttachmentWithCaching(path, readOnly)
	if err != nil {
		return vz.VZStorageDeviceConfiguration{}, fmt.Errorf("create disk attachment: %w", err)
	}
	return windowsNVMeDevice(attachment)
}

func windowsNVMeDevice(attachment vz.VZStorageDeviceAttachment) (vz.VZStorageDeviceConfiguration, error) {
	device, err := storagex.CreateNVMeDeviceWithAttachment(attachment)
	if err != nil {
		return vz.VZStorageDeviceConfiguration{}, err
	}
	return vz.VZStorageDeviceConfigurationFromID(device.ID), nil
}

func windowsUSBStorageDevice(path string, readOnly bool) (vz.VZStorageDeviceConfiguration, error) {
	url := foundation.NewURLFileURLWithPath(path)
	if url.ID == 0 {
		return vz.VZStorageDeviceConfiguration{}, fmt.Errorf("create file url for %s", path)
	}
	url.Retain()

	policy := storagex.CacheDurable
	if readOnly {
		policy = storagex.CacheReadOnly
	}
	attachment, err := newDiskAttachment(url, readOnly, policy)
	if err != nil {
		return vz.VZStorageDeviceConfiguration{}, err
	}
	attachment.Retain()

	device, err := storagex.CreateUSBMassStorageDeviceWithAttachment(attachment.VZStorageDeviceAttachment)
	if err != nil {
		return vz.VZStorageDeviceConfiguration{}, err
	}
	return vz.VZStorageDeviceConfigurationFromID(device.ID), nil
}

func loadOrCreateWindowsMachineIdentifier(dir string) (vz.VZGenericMachineIdentifier, error) {
	path := filepath.Join(dir, "windows-machine.id")
	data, err := os.ReadFile(path)
	if err == nil {
		if len(data) == 0 {
			return vz.VZGenericMachineIdentifier{}, fmt.Errorf("empty windows machine identifier: %s", path)
		}
		id := vz.NewGenericMachineIdentifierWithDataRepresentation(storagex.NSDataFromBytes(data))
		if id.ID == 0 {
			return id, fmt.Errorf("invalid windows machine identifier: %s", path)
		}
		fmt.Println("  Loaded existing Windows machine identifier")
		return id, nil
	}
	if !os.IsNotExist(err) {
		return vz.VZGenericMachineIdentifier{}, fmt.Errorf("read windows machine identifier: %w", err)
	}
	id, _, err := platformx.LoadOrCreateGenericMachineIdentifier(path)
	if err != nil {
		return id, fmt.Errorf("create windows machine identifier: %w", err)
	}
	fmt.Println("  Created new Windows machine identifier")
	return id, nil
}

// warnWindowsVZBackend reports the prerequisites once per process.
func warnWindowsVZBackend(w io.Writer) {
	windowsVZBackendWarning.Do(func() {
		fmt.Fprintln(w, "windows-backend=vz is experimental: requires a qualified host, Windows GOP shim, and cove-screen guest agent for software display; native launch does not fall back to qemu")
	})
}

var windowsVZBackendWarning sync.Once

type windowsVZPMUCapability struct {
	SelectorAvailable         bool
	PMUValidated              bool
	PMUValidateErr            error
	FGTSelectorAvailable      bool
	VirtualizationEntitlement bool
	PrivateVirtualization     bool
	EntitlementProbeErr       error
}

var windowsVZEntitlementProbe = currentProcessHasEntitlement

var windowsVZPMUSelectorProbe = func(id objc.ID) bool {
	p := pvz.VZGenericPlatformConfiguration{VZGenericPlatformConfiguration: vz.VZGenericPlatformConfigurationFromID(id)}
	return id != 0 && p.CanSetPerformanceMonitoringUnitEmulationEnabled() && p.CanPerformanceMonitoringUnitEmulationEnabled()
}

func currentProcessHasEntitlement(key string) (bool, error) {
	task := security.SecTaskCreateFromSelf(0)
	if task == 0 {
		return false, fmt.Errorf("create security task")
	}
	defer cfReleaseHandle(uintptr(task))
	cfKey := foundation.NewStringWithString(key)
	defer cfKey.Release()
	value := security.SecTaskCopyValueForEntitlement(task, corefoundation.CFStringRef(cfKey.ID), nil)
	if value == nil {
		return false, nil
	}
	defer corefoundation.CFRelease(value)
	if corefoundation.CFGetTypeID(value) != corefoundation.CFBooleanGetTypeID() {
		return false, nil
	}
	return corefoundation.CFBooleanGetValue(corefoundation.CFBooleanRef(uintptr(value))), nil
}

func probeWindowsVZPMUCapability(platform vz.VZGenericPlatformConfiguration) windowsVZPMUCapability {
	cap := windowsVZPMUCapability{
		SelectorAvailable:    windowsVZPMUSelectorProbe(platform.ID),
		FGTSelectorAvailable: windowsVZFGTSelectorProbe(platform.ID),
	}
	if cap.SelectorAvailable {
		if err := windowsVZPMUValidateProbe(platform.ID); err != nil {
			cap.PMUValidateErr = err
		} else {
			cap.PMUValidated = true
		}
	}
	vzEnt, err := windowsVZEntitlementProbe("com.apple.security.virtualization")
	if err != nil {
		cap.EntitlementProbeErr = err
	} else {
		cap.VirtualizationEntitlement = vzEnt
	}
	privEnt, err := windowsVZEntitlementProbe("com.apple.private.virtualization")
	if err != nil && cap.EntitlementProbeErr == nil {
		cap.EntitlementProbeErr = err
	} else if err == nil {
		cap.PrivateVirtualization = privEnt
	}
	return cap
}

func (c windowsVZPMUCapability) summary() string {
	ent := fmt.Sprintf("com.apple.security.virtualization=%t, com.apple.private.virtualization=%t", c.VirtualizationEntitlement, c.PrivateVirtualization)
	if c.EntitlementProbeErr != nil {
		ent = fmt.Sprintf("entitlement probe failed (%v)", c.EntitlementProbeErr)
	}
	return fmt.Sprintf("pmu-selector=%t, pmu-validated=%t, %s", c.SelectorAvailable, c.PMUValidated, ent)
}

func windowsQEMURerunHint(action string, rc vmrun.RunConfig, hc vmrun.HostConfig) string {
	if action == "" {
		action = "run"
	}
	parts := []string{"cove", action, "-windows", "-windows-backend", "qemu"}
	if name := strings.TrimSpace(hc.VMName); name != "" {
		parts = append(parts, "-vm", name)
	}
	if action == "install" || action == "up" {
		if iso := strings.TrimSpace(rc.ISOPath); iso != "" {
			parts = append(parts, "-iso", iso)
		}
	}
	return strings.Join(parts, " ")
}

func enableWindowsVZPMUEmulation(platformConfig vz.VZGenericPlatformConfiguration, action string, rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	if err := checkWindowsVZDevices(rc); err != nil {
		return err
	}
	cap := probeWindowsVZPMUCapability(platformConfig)
	rerun := windowsQEMURerunHint(action, rc, hc)
	if !cap.SelectorAvailable {
		return fmt.Errorf("windows VZ capability preflight failed: private PMU selector unavailable (%s); native VZ does not fall back to qemu; rerun with: %s", cap.summary(), rerun)
	}
	if cap.EntitlementProbeErr == nil && !cap.VirtualizationEntitlement {
		return fmt.Errorf("windows VZ capability preflight failed: missing com.apple.security.virtualization entitlement (%s); codesign with cmd/cove/vz.entitlements or rerun with: %s", cap.summary(), rerun)
	}
	if cap.PMUValidateErr != nil {
		return fmt.Errorf("windows VZ launch failed: %w (preflight: %s); rerun with: %s", cap.PMUValidateErr, cap.summary(), rerun)
	}
	return nil
}

func enableWindowsVZExtensions(config vz.VZGenericPlatformConfiguration) error {
	platform := pvz.VZGenericPlatformConfiguration{VZGenericPlatformConfiguration: config}
	// VZ rejects VHE on a non-nested platform even when the selector exists.
	if platform.CanSetVirtualizationHostExtensionEnabled() && config.IsNestedVirtualizationEnabled() {
		if err := platform.SetVirtualizationHostExtensionEnabled(true); err != nil {
			return fmt.Errorf("enable windows VHE: %w", err)
		}
	}
	if platform.CanSetFineGrainedTrapsEmulationEnabled() {
		if err := platform.SetFineGrainedTrapsEmulationEnabled(true); err != nil {
			return fmt.Errorf("enable windows FGT emulation: %w", err)
		}
	}
	return nil
}

func runWindowsVMWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, bundle *RunBundle, metrics runMetricRecorder) error {
	if err := requireVMDirectory(hc.VMDir); err != nil {
		return err
	}

	// The selector and cove up bypass the run lifecycle. Lock here for all three paths.
	lock, err := acquireRuntimeRunLock(hc.VMDir, defaultRunHooks())
	if err != nil {
		return fmt.Errorf("cove run -windows: %w", err)
	}
	defer func() {
		if releaseErr := lock.Release(); releaseErr != nil {
			fmt.Fprintf(os.Stderr, "warning: release run.lock: %v\n", releaseErr)
		}
	}()
	noteVMRuntimePhase(hc.VMDir, "starting", "configuring")

	if !windowsDisposable {
		if err := checkWindowsCloneCredentialsReady(hc.VMDir); err != nil {
			return err
		}
	}

	if backend, err := resolveWindowsBackend(rc.WindowsBackendMode, hc.VMDir, windowsBackendExplicit); err != nil {
		return err
	} else if backend == windowsBackendQEMU {
		if windowsDisposable {
			return fmt.Errorf("-windows-disposable requires the VZ backend")
		}
		return runWindowsQEMUVMWithConfigLocked(rc, hc)
	}
	warnWindowsVZBackend(os.Stderr)
	fmt.Println("=== Windows VM Runner (vz, experimental) ===")
	preflight := probeWindowsVZPMUCapability(vz.NewVZGenericPlatformConfiguration())
	fmt.Printf("Windows VZ preflight: %s\n", preflight.summary())
	if err := validateVMSettings(); err != nil {
		return err
	}

	saveHardwareConfig(hc.VMDir)

	resolvedDiskPath := rc.DiskPath
	if resolvedDiskPath == "" {
		resolvedDiskPath = filepath.Join(hc.VMDir, "windows-disk.img")
	}
	if _, err := os.Stat(resolvedDiskPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("windows disk image not found: %s\nrun 'cove install -windows -iso <path>' first", resolvedDiskPath)
		}
		return fmt.Errorf("stat windows disk image: %w", err)
	}

	if !windowsDisposable {
		archived, err := ensureFreshWindowsNVRAMForDisk(hc.VMDir, resolvedDiskPath)
		if err != nil {
			return fmt.Errorf("check Windows EFI variable store: %w", err)
		}
		if archived {
			fmt.Println("  Archived stale EFI variable store for new Windows disk")
		}
	}
	fmt.Printf("Configuring VM: %d CPUs, %d GB RAM\n", rc.CPUCount, rc.MemoryGB)
	if windowsDisposable {
		dir, err := os.MkdirTemp("", "cove-windows-")
		if err != nil {
			return fmt.Errorf("create disposable Windows directory: %w", err)
		}
		defer func() {
			if err := os.RemoveAll(dir); err != nil {
				fmt.Fprintf(os.Stderr, "warning: remove disposable Windows state: %v\n", err)
			}
		}()
		rc.WindowsOverlayDir = dir
		fmt.Printf("  Disposable Windows disk and EFI variables: %s\n", dir)
	}
	config, err := buildWindowsVMConfigurationWithConfig(rc, hc, resolvedDiskPath)
	if err != nil {
		return fmt.Errorf("build configuration: %w", err)
	}
	config.Retain()

	fmt.Println("Validating configuration...")
	if _, err := config.ValidateWithError(); err != nil {
		return fmt.Errorf("windows VZ launch failed: validation: %w (preflight: %s); rerun with: %s", err, preflight.summary(), windowsQEMURerunHint("run", rc, hc))
	}
	fmt.Println("  Configuration valid")
	updateSaveRestoreSupport(config)

	vmQueue := dispatch.QueueCreate("com.github.tmc.cove.windows.vmqueue")
	fmt.Println("Creating virtual machine...")
	vm := vz.NewVirtualMachineWithConfigurationQueue(&config, vmQueue)
	if vm.ID == 0 {
		return fmt.Errorf("windows VZ launch failed: create virtual machine (preflight: %s); rerun with: %s", preflight.summary(), windowsQEMURerunHint("run", rc, hc))
	}
	vm.Retain()

	fmt.Println("Starting virtual machine...")
	if err := startVMWithQueueForRun(vm, vmQueue, bundle, metrics, rc, hc); err != nil {
		return fmt.Errorf("windows VZ launch failed: %w (preflight: %s); rerun with: %s", err, preflight.summary(), windowsQEMURerunHint("run", rc, hc))
	}
	return nil
}

func installWindowsVM(quotaWarnings io.Writer) error {
	if quotaWarnings == nil {
		quotaWarnings = io.Discard
	}
	rc, hc := currentWindowsRunAndHostConfig()
	if backend, err := resolveWindowsBackend(rc.WindowsBackendMode, hc.VMDir, windowsBackendExplicit); err != nil {
		return err
	} else if backend == windowsBackendQEMU {
		return installWindowsQEMUVMWithConfig(rc, hc, quotaWarnings)
	}
	return installWindowsVZVMWithConfig(rc, hc, quotaWarnings)
}

// installWindowsVZVMWithConfig acquires run.lock following the lock order rule
// (mutationguard(coveRoot) -> run.lock(vmDir) -> release mutationguard) and
// runs the Windows VZ installer. Callers that already hold run.lock must call
// installWindowsVZVMWithConfigLocked.
func installWindowsVZVMWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, quotaWarnings io.Writer) error {
	if err := validateVMSettings(); err != nil {
		return err
	}

	lock, err := acquireInstallerRunLock(hc.VMDir)
	if err != nil {
		return err
	}
	defer lock.Release()
	return installWindowsVZVMWithConfigLocked(rc, hc, quotaWarnings)
}

// A prior BootOrder can bypass BOOTAA64.EFI on a replacement disk.
func archiveWindowsNVRAM(dir string) error {
	_ = os.Remove(filepath.Join(dir, windowsNVRAMDiskMarker))
	path := filepath.Join(dir, "efi.nvram")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return err
	}
	backup, err := os.MkdirTemp(dir, "previous-efi-")
	if err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(backup, "efi.nvram"))
}

func installWindowsVZVMWithConfigLocked(rc vmrun.RunConfig, hc vmrun.HostConfig, quotaWarnings io.Writer) error {
	if err := validateVMSettings(); err != nil {
		return err
	}
	warnWindowsVZBackend(os.Stderr)
	fmt.Println("=== Windows VM Installer (vz, experimental) ===")
	preflight := probeWindowsVZPMUCapability(vz.NewVZGenericPlatformConfiguration())
	fmt.Printf("Windows VZ preflight: %s\n", preflight.summary())

	resolvedDiskPath := rc.DiskPath
	if resolvedDiskPath == "" {
		resolvedDiskPath = filepath.Join(hc.VMDir, "windows-disk.img")
	}
	if err := checkWindowsInstallDisk(resolvedDiskPath); err != nil {
		return err
	}
	if _, err := winsetup.CheckDiskSpace(hc.VMDir, windowsMinimumFreeBytes); err != nil {
		return err
	}

	if err := checkWindowsVZDevices(rc); err != nil {
		return err
	}
	saveHardwareConfig(hc.VMDir)
	persistInstallQuota(quotaWarnings, hc.VMDir)
	if err := applyInstallDiskQuota(quotaWarnings, hc.VMDir); err != nil {
		return err
	}

	screen, err := resolveWindowsScreenExecutable()
	if err != nil {
		return fmt.Errorf("resolve cove-screen.exe: %w", err)
	}
	windowsMedia, err := ensureWindowsVZInstallerMediaWithOptions(rc, hc, screen != "")
	if err != nil {
		return err
	}
	fmt.Printf("Using Windows installer media: %s\n", windowsMedia)
	if _, err := winsetup.VerifyMedia(windowsMedia, winsetup.MediaVerifyOptions{}); err != nil {
		return fmt.Errorf("verify windows installer media: %w", err)
	}

	// Ensure pinned display-endpoint.json is configured and synced into the installer media.
	ep, _, _, err := wintransport.EnsureDisplayEndpoint(hc.VMDir, "https://"+vzDisplayDefault)
	if err != nil {
		return fmt.Errorf("ensure installer display endpoint: %w", err)
	}
	setupState, _ := winsetup.LoadOrCreateSetupState(hc.VMDir, "vz")
	setupState.MediaPath = windowsMedia
	_ = setupState.StartPhase(hc.VMDir, winsetup.PhaseMediaPrepared, "preparing WinPE/EFI/NetKVM media")
	if screen != "" {
		if mode := os.Getenv("COVE_WINDOWS_BOOT_IMAGE_DEVICE"); mode != "" && !strings.EqualFold(mode, "usb") {
			return fmt.Errorf("desktop installer requires a USB boot image")
		}
		if mode := os.Getenv("COVE_WINDOWS_BOOT_IMAGE_WRITABLE"); mode == "0" || strings.EqualFold(mode, "false") {
			return fmt.Errorf("desktop installer requires writable boot media")
		}
		work, err := os.MkdirTemp(hc.VMDir, ".winpe-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(work)
		windowsMedia, err = prepareWindowsDesktopInstaller(work, windowsMedia, screen)
		if err != nil {
			_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseMediaPrepared, err)
			return fmt.Errorf("prepare Windows desktop installer: %w", err)
		}
	} else if strings.EqualFold(filepath.Ext(windowsMedia), ".esd") {
		err := fmt.Errorf("direct ESD installation requires prebuilt cove-screen.exe (install Windows guest tools bundle or set COVE_WINDOWS_SCREEN)")
		_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseMediaPrepared, err)
		return err
	}
	bootImage, err := ensureWindowsEFIBootImage(windowsMedia)
	if err != nil {
		_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseMediaPrepared, err)
		return err
	}
	if err := syncInstallerMedia(windowsMedia, ep); err != nil {
		_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseMediaPrepared, err)
		return fmt.Errorf("synchronize installer media: %w", err)
	}
	_ = setupState.CompletePhase(hc.VMDir, winsetup.PhaseMediaPrepared, filepath.Base(windowsMedia))
	_ = setupState.StartPhase(hc.VMDir, winsetup.PhaseDiskApplied, "applying Windows image to NVMe disk")

	if err := archiveWindowsNVRAM(hc.VMDir); err != nil {
		return fmt.Errorf("archive previous EFI variable store: %w", err)
	}
	diskSizeGB := rc.DiskSizeGB
	if diskSizeGB < 64 {
		diskSizeGB = 64
	}
	fmt.Printf("Creating disk image: %s (%d GB)\n", resolvedDiskPath, diskSizeGB)
	if err := createInstallDiskImage(resolvedDiskPath, diskSizeGB); err != nil {
		return fmt.Errorf("create disk image: %w", err)
	}

	if !windowsDisposable {
		archived, err := ensureFreshWindowsNVRAMForDisk(hc.VMDir, resolvedDiskPath)
		if err != nil {
			return fmt.Errorf("check Windows EFI variable store: %w", err)
		}
		if archived {
			fmt.Println("  Archived stale EFI variable store for new Windows disk")
		}
	}
	fmt.Printf("Configuring VM: %d CPUs, %d GB RAM\n", rc.CPUCount, rc.MemoryGB)
	config, err := buildWindowsInstallConfiguration(rc, hc, resolvedDiskPath, windowsMedia, bootImage)
	if err != nil {
		return fmt.Errorf("build configuration: %w", err)
	}
	config.Retain()

	fmt.Println("Validating configuration...")
	if _, err := config.ValidateWithError(); err != nil {
		return fmt.Errorf("windows VZ launch failed: validation: %w (preflight: %s); rerun with: %s", err, preflight.summary(), windowsQEMURerunHint("install", rc, hc))
	}
	fmt.Println("  Configuration valid")

	vmQueue := dispatch.QueueCreate("com.github.tmc.cove.windows.install")
	fmt.Println("Creating virtual machine...")
	vm := vz.NewVirtualMachineWithConfigurationQueue(&config, vmQueue)
	if vm.ID == 0 {
		return fmt.Errorf("windows VZ launch failed: create virtual machine (preflight: %s); rerun with: %s", preflight.summary(), windowsQEMURerunHint("install", rc, hc))
	}
	vm.Retain()

	fmt.Println("Starting Windows installer...")
	if err := startVMWithQueueForRun(vm, vmQueue, nil, nil, rc, hc); err != nil {
		_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseDiskApplied, err)
		return fmt.Errorf("windows VZ launch failed: %w (preflight: %s); rerun with: %s", err, preflight.summary(), windowsQEMURerunHint("install", rc, hc))
	}
	if screen != "" {
		if err := checkWindowsDesktopInstall(windowsMedia, hc.VMDir); err != nil {
			_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseDiskApplied, err)
			return err
		}
		if err := archiveWindowsNVRAM(hc.VMDir); err != nil {
			_ = setupState.FailPhase(hc.VMDir, winsetup.PhaseDiskApplied, err)
			return err
		}
	}
	_ = setupState.CompletePhase(hc.VMDir, winsetup.PhaseDiskApplied, "disk applied")
	return nil
}

func isWindowsVZWritableDMG(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".dmg")
}

func selectWindowsVZInstallerMedia(selected, vmDir string) (string, error) {
	absPath, err := filepath.Abs(selected)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", fmt.Errorf("stat selected Windows media: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("selected Windows media is not a regular file: %s", absPath)
	}
	if isWindowsVZWritableDMG(absPath) {
		return prepareVZInstallerMedia(absPath, vmDir)
	}
	return absPath, nil
}

func ensureWindowsVZInstallerMedia(rc vmrun.RunConfig, hc vmrun.HostConfig) (string, error) {
	return ensureWindowsVZInstallerMediaWithOptions(rc, hc, false)
}

func ensureWindowsVZInstallerMediaWithOptions(rc vmrun.RunConfig, hc vmrun.HostConfig, allowDirectESD bool) (string, error) {
	if rc.ISOPath != "" {
		return selectWindowsVZInstallerMedia(rc.ISOPath, hc.VMDir)
	}
	if isoPath != "" {
		return selectWindowsVZInstallerMedia(isoPath, hc.VMDir)
	}

	candidates := []string{
		filepath.Join(hc.VMDir, "installer.dmg"),
		filepath.Join(vmconfig.CacheDir(), "installer.dmg"),
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && info.Size() > 1*1024*1024*1024 {
			return prepareVZInstallerMedia(c, hc.VMDir)
		}
	}

	if allowDirectESD {
		result, err := esd.FetchLatest(context.Background(), esd.Options{
			CacheDir: vmconfig.CacheDir(),
			Output:   os.Stderr,
		})
		if err != nil {
			return "", fmt.Errorf("fetch verified Microsoft Windows ESD: %w", err)
		}
		return result.Path, nil
	}
	return ensureWindowsISO()
}

func prepareVZInstallerMedia(sourceMedia, vmDir string) (string, error) {
	source, err := filepath.Abs(sourceMedia)
	if err != nil {
		return "", fmt.Errorf("resolve source media: %w", err)
	}
	if !isWindowsVZWritableDMG(source) {
		return "", fmt.Errorf("prepare writable installer media: expected .dmg image, got %q", filepath.Base(source))
	}
	dir, err := filepath.Abs(vmDir)
	if err != nil {
		return "", fmt.Errorf("resolve media directory: %w", err)
	}
	dest := filepath.Join(dir, "installer-working.dmg")
	if source == dest {
		return "", fmt.Errorf("working media cannot be used as source; select the original installer media")
	}
	info, err := os.Stat(source)
	if err != nil {
		return "", fmt.Errorf("stat source media: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("source media is not a regular file")
	}
	staging, err := os.MkdirTemp(dir, ".installer-")
	if err != nil {
		return "", fmt.Errorf("create media staging directory: %w", err)
	}
	defer os.RemoveAll(staging)
	temp := filepath.Join(staging, "installer.dmg")
	if out, err := exec.Command("cp", "-c", source, temp).CombinedOutput(); err != nil {
		if out2, err2 := exec.Command("cp", source, temp).CombinedOutput(); err2 != nil {
			return "", fmt.Errorf("copy installer media: %w: %s / %s", err2, out, out2)
		}
	}
	if err := os.Chmod(temp, 0o600); err != nil {
		return "", fmt.Errorf("protect working media: %w", err)
	}
	if err := os.Rename(temp, dest); err != nil {
		return "", fmt.Errorf("publish working media: %w", err)
	}
	return dest, nil
}

func syncInstallerMedia(mediaPath string, ep wintransport.EndpointConfig) (retErr error) {
	if !isWindowsVZWritableDMG(mediaPath) {
		return nil
	}
	out, err := exec.Command("hdiutil", "attach", mediaPath, "-nobrowse").CombinedOutput()
	if err != nil {
		return fmt.Errorf("attach installer media: %w: %s", err, out)
	}
	device, mount, err := parseHdiutilAttachOutput(string(out))
	if err != nil {
		return err
	}
	defer func() {
		if out, err := exec.Command("hdiutil", "detach", device).CombinedOutput(); err != nil {
			retErr = errors.Join(retErr, fmt.Errorf("detach installer media: %w: %s", err, out))
		}
	}()
	return writeInstallerConfiguration(mount, ep)
}

func writeInstallerConfiguration(mount string, ep wintransport.EndpointConfig) error {
	if err := wintransport.WriteEndpointConfig(filepath.Join(mount, wintransport.GuestDisplayEndpointFile), ep); err != nil {
		return fmt.Errorf("write media endpoint: %w", err)
	}
	if err := os.Remove(filepath.Join(mount, "APPLIED.TAG")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("clear media completion tag: %w", err)
	}
	if err := os.WriteFile(filepath.Join(mount, "INSTALL.TAG"), []byte("cove unattended install\n"), 0o644); err != nil {
		return fmt.Errorf("write media install tag: %w", err)
	}
	return nil
}

func ensureWindowsISO() (string, error) {
	if isoPath != "" {
		if isURL(isoPath) {
			isoFile := filepath.Join(vmDir, "windows.iso")
			fmt.Printf("Downloading Windows ISO to: %s\n", isoFile)
			cmd := exec.Command("curl", "-L", "-C", "-", "-#", "-o", isoFile, isoPath)
			cmd.Stdout = os.Stdout
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				return "", fmt.Errorf("download windows ISO: %w", err)
			}
			return isoFile, nil
		}
		absPath, err := filepath.Abs(isoPath)
		if err != nil {
			return "", fmt.Errorf("resolve ISO path: %w", err)
		}
		if _, err := os.Stat(absPath); err != nil {
			return "", fmt.Errorf("windows ISO not found: %s", absPath)
		}
		return absPath, nil
	}

	cacheDir := vmconfig.CacheDir()
	searchPaths := []string{
		filepath.Join(vmDir, "windows.iso"),
		filepath.Join(cacheDir, "windows.iso"),
	}
	if entries, err := os.ReadDir(cacheDir); err == nil {
		for _, e := range entries {
			if e.IsDir() || strings.ToLower(filepath.Ext(e.Name())) != ".iso" {
				continue
			}
			if looksWindowsISOName(e.Name()) {
				searchPaths = append(searchPaths, filepath.Join(cacheDir, e.Name()))
			}
		}
	}
	for _, candidate := range searchPaths {
		if info, err := os.Stat(candidate); err == nil && info.Size() > 1*1024*1024*1024 {
			return candidate, nil
		}
	}

	return fetchWindowsISOFromESD(context.Background())
}

func looksWindowsISOName(name string) bool {
	name = strings.ToLower(name)
	return strings.Contains(name, "windows") ||
		strings.Contains(name, "win10") ||
		strings.Contains(name, "win11") ||
		strings.Contains(name, "clientconsumer") ||
		strings.Contains(name, "clientbusiness")
}

func fetchWindowsISOFromESD(ctx context.Context) (string, error) {
	cacheDir := vmconfig.CacheDir()
	result, err := esd.FetchLatest(ctx, esd.Options{
		CacheDir: cacheDir,
		Output:   os.Stderr,
	})
	if err != nil {
		return "", fmt.Errorf("fetch windows esd: %w", err)
	}

	isoPath := strings.TrimSuffix(result.Path, filepath.Ext(result.Path)) + ".iso"
	if info, err := os.Stat(isoPath); err == nil && info.Size() > 1*1024*1024*1024 {
		fmt.Printf("Using converted Windows ISO: %s (%.1f GB)\n", isoPath, float64(info.Size())/(1024*1024*1024))
		return isoPath, nil
	}

	fmt.Printf("Converting Windows ESD to ISO: %s\n", isoPath)
	if err := convertWindowsESDToISO(result.Path, isoPath); err != nil {
		return "", fmt.Errorf("windows esd downloaded to %s; install CrystalFetch or put esd2iso.sh, wimlib-imagex, and mkisofs in PATH, then rerun: %w", result.Path, err)
	}
	if info, err := os.Stat(isoPath); err != nil {
		return "", fmt.Errorf("stat converted ISO: %w", err)
	} else if info.Size() < 1*1024*1024*1024 {
		return "", fmt.Errorf("converted ISO too small: %s", isoPath)
	}
	return isoPath, nil
}

func convertWindowsESDToISO(esdPath, isoPath string) error {
	script, err := findESD2ISO()
	if err != nil {
		return err
	}
	cmd := exec.Command(script, "-v", esdPath, isoPath, windowsISOLabel(esdPath))
	cmd.Dir = filepath.Dir(isoPath)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(), "keepDownloads=1")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("run esd2iso: %w", err)
	}
	return nil
}

func findESD2ISO() (string, error) {
	if script := strings.TrimSpace(os.Getenv("COVE_ESD2ISO")); script != "" {
		if _, err := os.Stat(script); err != nil {
			return "", fmt.Errorf("COVE_ESD2ISO: %w", err)
		}
		if err := checkESD2ISOTools(); err != nil {
			return "", err
		}
		return script, nil
	}
	for _, name := range []string{"esd2iso.sh", "w11arm_esd2iso"} {
		if script, err := exec.LookPath(name); err == nil {
			if err := checkESD2ISOTools(); err != nil {
				return "", err
			}
			return script, nil
		}
	}
	script := "/Applications/CrystalFetch.app/Contents/Resources/esd2iso.sh"
	if _, err := os.Stat(script); err == nil {
		if err := checkESD2ISOTools(); err != nil {
			return "", err
		}
		return script, nil
	}
	return "", fmt.Errorf("esd2iso.sh not found")
}

func checkESD2ISOTools() error {
	for _, name := range []string{"wimlib-imagex", "mkisofs"} {
		if _, err := exec.LookPath(name); err != nil {
			return fmt.Errorf("%s not found in PATH", name)
		}
	}
	return nil
}

func windowsISOLabel(esdPath string) string {
	parts := strings.Split(filepath.Base(esdPath), ".")
	label := strings.TrimSuffix(filepath.Base(esdPath), filepath.Ext(esdPath))
	if len(parts) >= 3 {
		label = strings.Join(parts[:3], ".")
	}
	if len(label) > 32 {
		label = label[:32]
	}
	return label
}

func ensureWindowsEFIBootImage(windowsISO string) (string, error) {
	if strings.HasSuffix(strings.ToLower(windowsISO), ".dmg") {
		return windowsISO, nil
	}
	bootImgPath := filepath.Join(vmDir, "efi-boot.img")
	cacheKeyPath := bootImgPath + ".cachekey"
	shimPath := windowsGOPShimPath
	if shimPath == "" {
		shimPath = defaultWindowsGOPShimPath()
	}
	fresh, err := windowsEFIBootImageFresh(bootImgPath, cacheKeyPath, windowsISO, shimPath)
	if err != nil {
		return "", err
	}
	if fresh {
		fmt.Printf("Using cached EFI boot image: %s\n", bootImgPath)
		return bootImgPath, nil
	}

	fmt.Println("Creating EFI boot image from Windows ISO...")
	mountOut, err := exec.Command("hdiutil", "attach", windowsISO, "-nobrowse", "-readonly").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("mount windows ISO: %w: %s", err, mountOut)
	}
	mountLines := strings.Split(strings.TrimSpace(string(mountOut)), "\n")
	lastLine := mountLines[len(mountLines)-1]
	fields := strings.SplitN(strings.TrimSpace(lastLine), "\t", 3)
	isoDevice := strings.TrimSpace(fields[0])
	isoMount := strings.TrimSpace(fields[len(fields)-1])
	defer exec.Command("hdiutil", "detach", isoDevice).Run()

	if _, err := os.Stat(filepath.Join(isoMount, "efi")); err != nil {
		if _, err := os.Stat(filepath.Join(isoMount, "EFI")); err != nil {
			return "", fmt.Errorf("efi directory not found in windows ISO")
		}
	}

	if err := os.Remove(bootImgPath); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("remove stale boot image: %w", err)
	}
	dmgPath := bootImgPath + ".dmg"
	if err := os.Remove(dmgPath); err != nil && !os.IsNotExist(err) {
		return "", fmt.Errorf("remove stale boot image dmg: %w", err)
	}

	if out, err := exec.Command("hdiutil", "create",
		"-size", "1100m",
		"-fs", "MS-DOS FAT32",
		"-volname", "WINBOOT",
		"-layout", "GPTSPUD",
		"-o", dmgPath,
	).CombinedOutput(); err != nil {
		return "", fmt.Errorf("create FAT32 disk image: %w: %s", err, out)
	}

	attachOut, err := exec.Command("hdiutil", "attach", dmgPath, "-nobrowse").CombinedOutput()
	if err != nil {
		_ = os.Remove(dmgPath)
		return "", fmt.Errorf("attach FAT32 image: %w: %s", err, attachOut)
	}
	dmgDevice, dmgMount, err := parseHdiutilAttachOutput(string(attachOut))
	if err != nil {
		return "", err
	}
	defer exec.Command("hdiutil", "detach", dmgDevice).Run()

	if err := copyWindowsBootFiles(isoMount, dmgMount); err != nil {
		return "", err
	}
	if err := installWindowsEFIBootShim(dmgMount, shimPath); err != nil {
		return "", err
	}

	if out, err := exec.Command("hdiutil", "detach", dmgDevice).CombinedOutput(); err != nil {
		return "", fmt.Errorf("detach FAT32 image: %w: %s", err, out)
	}
	if err := os.Rename(dmgPath, bootImgPath); err != nil {
		return "", fmt.Errorf("rename boot image: %w", err)
	}
	cacheKey, err := windowsEFIBootCacheKey(shimPath)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(cacheKeyPath, []byte(cacheKey), 0644); err != nil {
		return "", fmt.Errorf("write EFI boot image cache key: %w", err)
	}
	return bootImgPath, nil
}

func copyWindowsBootFiles(isoMount, dmgMount string) error {
	if out, err := exec.Command("rsync", "-rlt", "--no-perms", "--chmod=ugo=rwX",
		"--exclude", "[Ii][Nn][Ss][Tt][Aa][Ll][Ll].[Ww][Ii][Mm]",
		"--exclude", "[Ii][Nn][Ss][Tt][Aa][Ll][Ll].[Ee][Ss][Dd]",
		"--exclude", "[Ii][Nn][Ss][Tt][Aa][Ll][Ll]*.[Ss][Ww][Mm]",
		"--exclude", "boot.catalog",
		isoMount+"/", dmgMount+"/",
	).CombinedOutput(); err != nil {
		return fmt.Errorf("copy installer files: %w: %s", err, out)
	}

	return nil
}

func windowsEFIBootImageFresh(bootImgPath, cacheKeyPath, windowsISO, shimPath string) (bool, error) {
	info, err := os.Stat(bootImgPath)
	if err != nil || info.Size() == 0 {
		return false, nil
	}
	if isoInfo, err := os.Stat(windowsISO); err == nil && !info.ModTime().After(isoInfo.ModTime()) {
		return false, nil
	}
	wantKey, err := windowsEFIBootCacheKey(shimPath)
	if err != nil {
		return false, err
	}
	gotKey, err := os.ReadFile(cacheKeyPath)
	if err != nil || string(gotKey) != wantKey {
		return false, nil
	}
	if shimPath != "" {
		shimInfo, err := os.Stat(shimPath)
		if err != nil {
			return false, fmt.Errorf("stat Windows GOP shim: %w", err)
		}
		if !info.ModTime().After(shimInfo.ModTime()) {
			return false, nil
		}
	}
	return true, nil
}

func windowsEFIBootCacheKey(shimPath string) (string, error) {
	if shimPath == "" {
		return "shim=\n", nil
	}
	abs, err := filepath.Abs(shimPath)
	if err != nil {
		abs = shimPath
	}
	data, err := os.ReadFile(shimPath)
	if err != nil {
		return "", fmt.Errorf("read Windows GOP shim cache key: %w", err)
	}
	sum := sha256.Sum256(data)
	return fmt.Sprintf("shim=%s\nsha256=%x\n", abs, sum), nil
}

func parseHdiutilAttachOutput(output string) (device, mount string, err error) {
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		fields := strings.SplitN(strings.TrimSpace(line), "\t", 3)
		if len(fields) == 0 {
			continue
		}
		dev := strings.TrimSpace(fields[0])
		if !strings.HasPrefix(dev, "/dev/disk") {
			continue
		}
		if !strings.Contains(dev[len("/dev/disk"):], "s") {
			device = dev
		}
		if len(fields) >= 3 {
			mp := strings.TrimSpace(fields[2])
			if strings.HasPrefix(mp, "/Volumes/") {
				mount = mp
			}
		}
	}
	if device == "" {
		return "", "", fmt.Errorf("%w: %s", ErrHdiutilNoDevice, output)
	}
	if mount == "" {
		return "", "", fmt.Errorf("%w: %s", ErrHdiutilNoMountPoint, output)
	}
	return device, mount, nil
}

func installWindowsEFIBootShim(mount, shimPath string) error {
	if shimPath != "" {
		return installWindowsGOPShim(mount, shimPath)
	}
	installUEFIShellShim(mount)
	return nil
}

func defaultWindowsGOPShimPath() string {
	return resolveWindowsGOPShimPath()
}

func installWindowsGOPShim(mount, shimPath string) error {
	shim, err := os.ReadFile(shimPath)
	if err != nil {
		return fmt.Errorf("read Windows GOP shim: %w", err)
	}
	if len(shim) == 0 {
		return fmt.Errorf("empty Windows GOP shim")
	}
	boot := filepath.Join(mount, "EFI", "Boot", "BOOTAA64.EFI")
	if _, err := os.Stat(boot); err != nil {
		return fmt.Errorf("find Windows EFI loader: %w", err)
	}
	// Retail media can ship the Microsoft loader only at BOOTAA64.EFI.
	// Preserve it under the names used by both builds of the shim.
	dir := filepath.Join(mount, "EFI", "Microsoft", "Boot")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	loader := boot
	for _, name := range []string{"bootmgfw.efi", "bootmgfw-real.efi"} {
		dst := filepath.Join(dir, name)
		if _, err := os.Stat(dst); os.IsNotExist(err) {
			data, err := os.ReadFile(loader)
			if err != nil {
				return err
			}
			if err := os.WriteFile(dst, data, 0644); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		loader = dst
	}
	if err := os.WriteFile(boot, shim, 0644); err != nil {
		return fmt.Errorf("install Windows GOP shim: %w", err)
	}
	fmt.Printf("  Installed Windows GOP shim as %s\n", filepath.Base(boot))
	return nil
}

func defaultWindowsUEFIShellPath() string {
	if p := strings.TrimSpace(os.Getenv("COVE_WINDOWS_UEFI_SHELL")); p != "" {
		return p
	}
	candidates := []string{
		filepath.Join(vmconfig.CacheDir(), "shellaa64.efi"),
		filepath.Join(vmconfig.StateDir(), "windows-tools", "shellaa64.efi"),
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

func installUEFIShellShim(mount string) {
	shellPath := defaultWindowsUEFIShellPath()
	if shellPath == "" {
		fmt.Println("  UEFI Shell not configured; using Windows Boot Manager directly")
		return
	}
	if _, err := os.Stat(shellPath); err != nil {
		fmt.Printf("  UEFI Shell not found at %s; using Windows Boot Manager directly\n", shellPath)
		return
	}

	var bootPath string
	for _, p := range []string{
		filepath.Join(mount, "efi/boot/bootaa64.efi"),
		filepath.Join(mount, "EFI/Boot/bootaa64.efi"),
		filepath.Join(mount, "EFI/Boot/BOOTAA64.EFI"),
	} {
		if _, err := os.Stat(p); err == nil {
			bootPath = p
			break
		}
	}
	if bootPath == "" {
		return
	}

	bootmgr := filepath.Join(filepath.Dir(bootPath), "bootmgfw.efi")
	if err := os.Rename(bootPath, bootmgr); err != nil {
		fmt.Printf("  warning: rename Windows Boot Manager: %v\n", err)
		return
	}
	data, err := os.ReadFile(shellPath)
	if err != nil {
		fmt.Printf("  warning: read UEFI Shell: %v\n", err)
		return
	}
	if err := os.WriteFile(bootPath, data, 0644); err != nil {
		fmt.Printf("  warning: install UEFI Shell: %v\n", err)
		return
	}

	startup := `@echo -off
echo "=== UEFI Shell Boot Shim ==="
echo "Chainloading Windows Boot Manager..."
FS0:\efi\boot\bootmgfw.efi
echo "bootmgfw.efi returned (exit code: %lasterror%)"
echo "Trying alternate path..."
FS0:\efi\microsoft\boot\bootmgfw.efi
echo "All boot attempts failed."
stall 10000000
`
	if err := os.WriteFile(filepath.Join(mount, "startup.nsh"), []byte(startup), 0644); err != nil {
		fmt.Printf("  warning: write startup.nsh: %v\n", err)
	}
}
