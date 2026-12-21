package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit"
	audiox "github.com/tmc/apple/x/vzkit/audio"
	"github.com/tmc/apple/x/vzkit/clipboard"
	configx "github.com/tmc/apple/x/vzkit/config"
	"github.com/tmc/apple/x/vzkit/disk"
	displayx "github.com/tmc/apple/x/vzkit/display"
	identityx "github.com/tmc/apple/x/vzkit/identity"
	macosconfig "github.com/tmc/apple/x/vzkit/macosconfig"
	"github.com/tmc/cove/internal/assets"
	"github.com/tmc/cove/internal/bytefmt"
	"github.com/tmc/cove/internal/guestplan"
	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmrun"
	"github.com/tmc/cove/internal/vmstate"
)

var errVMStartupInProgress = errors.New("vm startup already in progress")

// setAppIcon sets the Dock and app icon from the embedded .icns asset.
func setAppIcon(app *appkit.NSApplication) {
	iconData := assets.Icon
	nsData := foundation.NewDataWithBytesLength(iconData)
	img := appkit.NewImageWithData(nsData)
	if img.ID != 0 {
		app.SetApplicationIconImage(&img)
	}
}

func suspendStatePathForVM(vmDirectory string) string {
	return filepath.Join(vmDirectory, "suspend.vmstate")
}

func suspendConfigPathForVM(vmDirectory string) string {
	return filepath.Join(vmDirectory, "suspend.config.json")
}

func hasSuspendStateForVM(vmDirectory string) bool {
	path := suspendStatePathForVM(vmDirectory)
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	if info.Size() <= 0 {
		removeCorruptSuspendState(path)
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		removeCorruptSuspendState(path)
		return false
	}
	defer f.Close()
	buf := make([]byte, 16)
	n, err := f.Read(buf)
	if n == 0 || (err != nil && !errors.Is(err, io.EOF)) {
		removeCorruptSuspendState(path)
		return false
	}
	return true
}

// discardSuspendStateForVM removes both halves of a saved suspend: the state
// file and the config fingerprint that describes it. The fingerprint only ever
// describes one state file, so leaving it behind strands a stale device topology
// for a state that no longer exists.
func discardSuspendStateForVM(vmDirectory string) {
	os.Remove(suspendStatePathForVM(vmDirectory))
	os.Remove(suspendConfigPathForVM(vmDirectory))
}

func removeCorruptSuspendState(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "warning: corrupt suspend state detected but could not be removed: %v\n", err)
		return
	}
	fmt.Fprintln(os.Stderr, "warning: corrupt suspend state removed, performing cold boot")
}

// moveAsideSuspendState renames suspend.vmstate to suspend.vmstate.broken-<timestamp>
// so the next boot cold-starts without auto-restoring the bad state. The saved
// config fingerprint is preserved beside the quarantined state for diagnosis.
func moveAsideSuspendStateForVM(vmDirectory, reason string) error {
	return quarantineSuspendState(vmDirectory, reason, os.Rename)
}

func quarantineSuspendState(vmDirectory, reason string, rename func(string, string) error) error {
	path := suspendStatePathForVM(vmDirectory)
	backup := fmt.Sprintf("%s.broken-%s", path, time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := rename(path, backup); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("quarantine suspend state (%s): %w", reason, err)
		}
		return nil
	} else {
		fmt.Fprintf(os.Stderr, "warning: suspend state moved aside (%s): %s\n", reason, backup)
		if err := rename(suspendConfigPathForVM(vmDirectory), backup+".config.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("preserve suspend config beside %s: %w", backup, err)
		}
	}
	return nil
}

// suspendConfigFingerprint captures the VM config params that must match between save and restore.
// If any of these change, restoreMachineStateFromURL will fail with "invalid argument".
type suspendConfigFingerprint struct {
	CPUs                    int    `json:"cpus"`
	MemoryGB                int    `json:"memoryGB"`
	Network                 string `json:"network"`
	Displays                int    `json:"displays"`
	Volumes                 int    `json:"volumes"`
	DirectorySharingDevices int    `json:"directorySharingDevices"`
	USBDevices              int    `json:"usbDevices"`
	// USBControllers captures the guest-visible USB topology used by the
	// runtime profile. Save/restore requires device counts to match exactly.
	USBControllers int    `json:"usbControllers"`
	SocketDevices  int    `json:"socketDevices"`
	BalloonDevices int    `json:"balloonDevices"`
	Clipboard      bool   `json:"clipboard"`
	Serial         bool   `json:"serial"`
	BootMode       string `json:"bootMode,omitempty"`
}

type bootSessionMode uint32

const (
	bootSessionModeNormal bootSessionMode = iota
	bootSessionModeRecovery
	bootSessionModePrivateStart
)

var activeBootSessionMode atomic.Uint32

func requestedBootSessionModeForRun(rc vmrun.RunConfig) bootSessionMode {
	switch {
	case rc.RecoveryMode:
		return bootSessionModeRecovery
	case rc.ForceDFU || rc.StopIBoot1 || rc.StopIBoot2:
		return bootSessionModePrivateStart
	default:
		return bootSessionModeNormal
	}
}

func currentBootSessionMode() bootSessionMode {
	return bootSessionMode(activeBootSessionMode.Load())
}

func setActiveBootSessionMode(mode bootSessionMode) {
	activeBootSessionMode.Store(uint32(mode))
}

func bootSessionModeString(mode bootSessionMode) string {
	switch mode {
	case bootSessionModeRecovery:
		return "recovery"
	case bootSessionModePrivateStart:
		return "private-start"
	default:
		return "normal"
	}
}

func normalizeBootSessionMode(mode string) string {
	if mode == "" {
		return bootSessionModeString(bootSessionModeNormal)
	}
	return mode
}

func activeBootSessionAllowsSuspend() bool {
	return currentBootSessionMode() == bootSessionModeNormal
}

func shouldSuspendCurrentSession() bool {
	return canSaveRestore && activeBootSessionAllowsSuspend()
}

func canSuspendVM(vm vz.VZVirtualMachine, queue dispatch.Queue) bool {
	if !shouldSuspendCurrentSession() {
		return false
	}
	if vmBootTransitionInProgress() {
		return false
	}
	state, err := currentVMState(vm, queue)
	if err != nil {
		return false
	}
	return state == vz.VZVirtualMachineStateRunning || state == vz.VZVirtualMachineStatePaused
}

func runRequiresColdBootForRun(rc vmrun.RunConfig) bool {
	return rc.BootCommandsFile != "" || requestedBootSessionModeForRun(rc) != bootSessionModeNormal
}

func coldBootReasonForRun(rc vmrun.RunConfig) string {
	switch {
	case rc.RecoveryMode && rc.BootCommandsFile != "":
		return "recovery mode with boot automation"
	case rc.RecoveryMode:
		return "recovery mode"
	case rc.BootCommandsFile != "":
		return "boot automation"
	case rc.ForceDFU || rc.StopIBoot1 || rc.StopIBoot2:
		return "private macOS boot options"
	default:
		return "current run mode"
	}
}

func shouldStopOnAutomationFailureForRun(rc vmrun.RunConfig) bool {
	return rc.BootCommandsFile != "" || requestedBootSessionModeForRun(rc) != bootSessionModeNormal
}

func currentConfigFingerprintForRun(rc vmrun.RunConfig, hc vmrun.HostConfig) suspendConfigFingerprint {
	return suspendConfigFingerprint{
		CPUs:                    int(rc.CPUCount),
		MemoryGB:                int(rc.MemoryGB),
		Network:                 rc.NetworkMode,
		Displays:                max(len(rc.Displays), 1),
		Volumes:                 len(rc.Volumes),
		DirectorySharingDevices: directorySharingDeviceFingerprintCount(rc, hc),
		USBDevices:              len(rc.USB),
		USBControllers:          usbControllerFingerprintCount(hc),
		SocketDevices:           socketDeviceFingerprintCount(hc),
		BalloonDevices:          balloonDeviceFingerprintCount(hc),
		Clipboard:               rc.EnableClipboard,
		Serial:                  rc.SerialOutput != "none",
		BootMode:                bootSessionModeString(currentBootSessionMode()),
	}
}

func usbControllerFingerprintCount(hc vmrun.HostConfig) int {
	if hc.RuntimeProfile == "minimal" {
		return 0
	}
	return 1
}

func directorySharingDeviceFingerprintCount(rc vmrun.RunConfig, hc vmrun.HostConfig) int {
	if hc.RuntimeProfile == "minimal" {
		return 0
	}
	count := len(rc.Volumes)
	return count + 1 // dedicated shared-folders VirtioFS device
}

func socketDeviceFingerprintCount(hc vmrun.HostConfig) int {
	if hc.RuntimeProfile == "minimal" {
		return 0
	}
	return 1
}

func balloonDeviceFingerprintCount(hc vmrun.HostConfig) int {
	if hc.RuntimeProfile == "minimal" {
		return 0
	}
	return 1
}

func saveSuspendConfigForRun(rc vmrun.RunConfig, hc vmrun.HostConfig) {
	fp := currentConfigFingerprintForRun(rc, hc)
	data, _ := json.MarshalIndent(fp, "", "  ")
	path := suspendConfigPathForVM(hc.VMDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0644); err != nil {
		fmt.Fprintf(os.Stderr, "warning: save suspend config: %v\n", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		fmt.Fprintf(os.Stderr, "warning: save suspend config: %v\n", err)
	}
}

func checkSuspendConfigMatchForRun(rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	path := suspendConfigPathForVM(hc.VMDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil // No saved config, nothing to compare against.
		}
		// Any other read failure means the guard cannot run. Report it rather
		// than reporting a match: an unreadable fingerprint is not evidence that
		// the device topology still matches, and restoring into a mismatched
		// config fails deep inside Virtualization.framework with the opaque error
		// this fingerprint exists to prevent.
		return fmt.Errorf("read suspend config fingerprint %s: %w", path, err)
	}
	var saved suspendConfigFingerprint
	if err := json.Unmarshal(data, &saved); err != nil {
		return fmt.Errorf("suspend config fingerprint %s is corrupt: %w", path, err)
	}
	current := currentConfigFingerprintForRun(rc, hc)
	var diffs []string
	if saved.CPUs != current.CPUs {
		diffs = append(diffs, fmt.Sprintf("CPUs: %d -> %d", saved.CPUs, current.CPUs))
	}
	if saved.MemoryGB != current.MemoryGB {
		diffs = append(diffs, fmt.Sprintf("memory: %dGB -> %dGB", saved.MemoryGB, current.MemoryGB))
	}
	if saved.Network != current.Network {
		diffs = append(diffs, fmt.Sprintf("network: %s -> %s", saved.Network, current.Network))
	}
	if saved.Displays != current.Displays {
		diffs = append(diffs, fmt.Sprintf("displays: %d -> %d", saved.Displays, current.Displays))
	}
	if saved.Volumes != current.Volumes {
		diffs = append(diffs, fmt.Sprintf("volumes: %d -> %d", saved.Volumes, current.Volumes))
	}
	if saved.DirectorySharingDevices != current.DirectorySharingDevices {
		diffs = append(diffs, fmt.Sprintf("directory sharing devices: %d -> %d", saved.DirectorySharingDevices, current.DirectorySharingDevices))
	}
	if saved.USBDevices != current.USBDevices {
		diffs = append(diffs, fmt.Sprintf("USB devices: %d -> %d", saved.USBDevices, current.USBDevices))
	}
	if saved.USBControllers != current.USBControllers {
		diffs = append(diffs, fmt.Sprintf("USB controllers: %d -> %d", saved.USBControllers, current.USBControllers))
	}
	if saved.SocketDevices != current.SocketDevices {
		diffs = append(diffs, fmt.Sprintf("socket devices: %d -> %d", saved.SocketDevices, current.SocketDevices))
	}
	if saved.BalloonDevices != current.BalloonDevices {
		diffs = append(diffs, fmt.Sprintf("balloon devices: %d -> %d", saved.BalloonDevices, current.BalloonDevices))
	}
	if saved.Clipboard != current.Clipboard {
		diffs = append(diffs, fmt.Sprintf("clipboard: %v -> %v", saved.Clipboard, current.Clipboard))
	}
	if saved.Serial != current.Serial {
		diffs = append(diffs, fmt.Sprintf("serial: %v -> %v", saved.Serial, current.Serial))
	}
	if normalizeBootSessionMode(saved.BootMode) != normalizeBootSessionMode(current.BootMode) {
		diffs = append(diffs, fmt.Sprintf("boot mode: %s -> %s", normalizeBootSessionMode(saved.BootMode), normalizeBootSessionMode(current.BootMode)))
	}
	if len(diffs) > 0 {
		return fmt.Errorf("vm config changed since suspend (%s); delete %s to cold boot",
			strings.Join(diffs, ", "), suspendStatePathForVM(hc.VMDir))
	}
	return nil
}

// canSaveRestore tracks whether the VM configuration supports save/restore.
var canSaveRestore bool

func updateSaveRestoreSupport(config vz.VZVirtualMachineConfiguration) {
	if windowsMode {
		canSaveRestore = false
		if verbose {
			fmt.Println("  Save/restore support: disabled (unsupported for Windows guests)")
		}
		return
	}
	ok, err := config.ValidateSaveRestoreSupportWithError()
	if ok {
		canSaveRestore = true
		if verbose {
			fmt.Println("  Save/restore support: enabled")
		}
		return
	}

	canSaveRestore = false
	if verbose {
		reason := "unknown"
		if err != nil {
			reason = err.Error()
		}
		fmt.Printf("  Save/restore support: disabled (%s)\n", reason)
	}
}

// utmAuxStoragePath overrides the default aux.img path when loading a UTM bundle.
// Set by runUTMBundle to point at the UTM bundle's AuxiliaryStorage file.
var utmAuxStoragePath string

// appFinishedLaunching guards against calling FinishLaunching more than once.
var appFinishedLaunching bool

// preparedHeadlessGUIController holds the detached AppKit presentation created
// before headless VM start so the live VM reuses the same view after launch.
var preparedHeadlessGUIController *vmGUIController

// Default and minimum VM window dimensions.
const (
	defaultWindowWidth  = 1024
	defaultWindowHeight = 768
	minWindowWidth      = 800
	minWindowHeight     = 600
)

func vmSelectionFromHostConfig(hc vmrun.HostConfig) vmSelection {
	return vmSelection{
		Directory: hc.VMDir,
		Name:      hc.VMName,
	}
}

// runMacOSVMWithConfig runs a macOS VM with the configured settings.
func runMacOSVMWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, bundle *RunBundle, metrics runMetricRecorder) error {
	if hc.Verbose {
		fmt.Println("=== macOS VM Runner ===")
	}
	target := vmSelectionFromHostConfig(hc)
	cfg, err := vmconfig.Load(target.Directory)
	if err != nil {
		return err
	}
	if cfg.IOS != nil {
		return fmt.Errorf("ios bundle requires the ios runtime")
	}

	stopAppleLogStream := maybeStartAppleLogStream()
	defer stopAppleLogStream()

	// Validate settings
	if err := validateVMSettings(); err != nil {
		return err
	}

	// Persist CPU/memory config for subsequent boots
	saveHardwareConfig(target.Directory)

	// Ensure VM directory exists
	if err := os.MkdirAll(target.Directory, 0755); err != nil {
		return fmt.Errorf("create VM directory: %w", err)
	}

	// Resolve disk path
	resolvedDiskPath := rc.DiskPath
	if resolvedDiskPath == "" {
		resolvedDiskPath = target.diskPath()
	}
	if err := checkIncompletePullDisk(target.Directory, resolvedDiskPath, false); err != nil {
		return err
	}

	_, diskStatErr := os.Stat(resolvedDiskPath)
	diskExists := diskStatErr == nil

	// Create disk if it doesn't exist
	if errors.Is(diskStatErr, os.ErrNotExist) {
		fmt.Printf("Creating disk image: %s (%d GB)\n", resolvedDiskPath, rc.DiskSizeGB)
		if err := createDiskImage(resolvedDiskPath, rc.DiskSizeGB); err != nil {
			return fmt.Errorf("create disk image: %w", err)
		}
	} else if diskStatErr != nil {
		return fmt.Errorf("stat disk image: %w", diskStatErr)
	}

	// Refuse to auto-repair identity metadata for an existing disk.
	// Recreating hw.model or machine.id for a pre-existing macOS disk can
	// produce an identity mismatch and undefined boot behavior (often black
	// screen or immediate boot failure).
	if diskExists {
		if err := validateExistingMacOSIdentityMetadata(); err != nil {
			return err
		}
	}

	// Pre-flight: check if another cove process is already using this VM.
	// A stale control socket or running process can cause "storage device
	// attachment is invalid" when the VZ framework tries to open the disk.
	sock := target.controlSocketPath()
	if conn, err := net.DialTimeout("unix", sock, 500*time.Millisecond); err == nil {
		conn.Close()
		return fmt.Errorf("another cove process is already running this VM (control socket active at %s)\nStop it first, or use a different -vm name", sock)
	}
	// Clean up stale socket file from a crashed process.
	os.Remove(sock)

	// Pre-flight: ensure disk is not still attached from a previous
	// inject/verify. The VZ framework cannot open a disk that is already
	// held by hdiutil.
	if err := disk.EnsureDetached(resolvedDiskPath); err != nil {
		return fmt.Errorf("disk busy: %w", err)
	}
	if hc.Verbose {
		fmt.Println("Disk detached successfully.")
	}

	if err := writeLoginScreenCredentialsCache(target.Directory, loginScreenCredentials{
		Username: rc.ProvisionUser,
		Password: rc.ProvisionPassword,
	}); err != nil && hc.Verbose {
		fmt.Printf("[login-watchdog] cache credentials: %v\n", err)
	}

	bootLoginScreenCredentials = loginScreenCredentials{}
	if !rc.Headless && diskExists && !hardenedRun {
		creds, err := loadBootLoginScreenCredentials(target.Directory, resolvedDiskPath)
		if err != nil {
			if hc.Verbose {
				fmt.Printf("[login-watchdog] cached credentials unavailable: %v\n", err)
			}
		} else if creds.Valid() {
			bootLoginScreenCredentials = creds
			if hc.Verbose {
				fmt.Printf("[login-watchdog] cached credentials loaded for %s\n", creds.Username)
			}
		}
	}

	// Build VM configuration
	if hc.Verbose {
		fmt.Printf("Configuring VM: %d CPUs, %d GB RAM\n", rc.CPUCount, rc.MemoryGB)
	}
	noteVMRuntimePhase(target.Directory, "starting", "building-config")
	config, err := buildVMConfigurationWithConfig(rc, hc, resolvedDiskPath)
	if err != nil {
		return fmt.Errorf("build configuration: %w", err)
	}
	config.Retain()

	updateSaveRestoreSupport(config)

	// Create dispatch queue for VM operations
	vmQueue := dispatch.QueueCreate("com.appledocs.vz.vmqueue")

	// Create VM with dispatch queue
	noteVMRuntimePhase(target.Directory, "starting", "creating-vm")
	vm := vz.NewVirtualMachineWithConfigurationQueue(&config, vmQueue)
	if vm.ID == 0 {
		return fmt.Errorf("failed to create virtual machine")
	}
	vm.Retain()

	// Start VM - delegate to startVMWithQueue for proper handling
	return startVMWithQueueForRun(vm, vmQueue, bundle, metrics, rc, hc)
}

func validateExistingMacOSIdentityMetadata() error {
	issues, err := macOSIdentityMetadataIssues()
	if err != nil {
		return err
	}
	if len(issues) == 0 {
		return nil
	}

	if !recoverIdentity {
		return fmt.Errorf("existing VM disk found, but macOS identity metadata is missing or invalid (%s); refusing to launch. restore these files from backup, or retry with -recover-identity to attempt a metadata reset", strings.Join(issues, ", "))
	}

	backupDir, err := recoverIdentityMetadata(issues)
	if err != nil {
		return err
	}
	fmt.Printf("Recovery mode enabled: macOS identity metadata issues detected (%s)\n", strings.Join(issues, ", "))
	fmt.Printf("  Backed up existing identity files to: %s\n", backupDir)
	fmt.Println("  Reset identity metadata (hw.model, machine.id, aux.img); regenerating on launch")
	return nil
}

func macOSIdentityMetadataIssues() ([]string, error) {
	var issues []string

	auxPath := filepath.Join(vmDir, "aux.img")
	auxInfo, err := os.Stat(auxPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			issues = append(issues, "aux.img missing")
		} else {
			return nil, fmt.Errorf("stat %s: %w", auxPath, err)
		}
	} else if auxInfo.Size() == 0 {
		issues = append(issues, "aux.img empty")
	} else {
		if _, err := identityx.LoadMacAuxiliaryStorage(auxPath); err != nil {
			issues = append(issues, "aux.img unreadable")
		}
	}

	hwModelPath := filepath.Join(vmDir, "hw.model")
	hwData, err := os.ReadFile(hwModelPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			issues = append(issues, "hw.model missing")
		} else {
			return nil, fmt.Errorf("read %s: %w", hwModelPath, err)
		}
	} else if len(hwData) == 0 {
		issues = append(issues, "hw.model empty")
	} else {
		model, err := identityx.LoadMacHardwareModel(hwModelPath)
		switch {
		case err == nil:
		case strings.Contains(err.Error(), "not supported"):
			issues = append(issues, "hw.model unsupported on this host")
		default:
			issues = append(issues, "hw.model invalid")
		}
		if model.ID != 0 && !model.IsSupported() {
			issues = append(issues, "hw.model unsupported on this host")
		}
	}

	machineIDPath := filepath.Join(vmDir, "machine.id")
	machineData, err := os.ReadFile(machineIDPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			issues = append(issues, "machine.id missing")
		} else {
			return nil, fmt.Errorf("read %s: %w", machineIDPath, err)
		}
	} else if len(machineData) == 0 {
		issues = append(issues, "machine.id empty")
	} else {
		if _, err := identityx.LoadMacMachineIdentifier(machineIDPath); err != nil {
			issues = append(issues, "machine.id invalid")
		}
	}

	return issues, nil
}

func recoverIdentityMetadata(issues []string) (string, error) {
	backupDir := filepath.Join(vmDir, "recovery", "identity-reset-"+time.Now().Format("20060102-150405"))
	if err := os.MkdirAll(backupDir, 0755); err != nil {
		return "", fmt.Errorf("create recovery backup dir: %w", err)
	}

	backupCandidates := []string{
		"aux.img",
		"hw.model",
		"machine.id",
		"mac.address",
	}
	for _, name := range backupCandidates {
		src := filepath.Join(vmDir, name)
		if _, err := os.Stat(src); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return "", fmt.Errorf("stat %s: %w", src, err)
		}
		dst := filepath.Join(backupDir, name)
		if err := copyFile(src, dst); err != nil {
			return "", fmt.Errorf("backup %s: %w", name, err)
		}
	}

	resetFiles := []string{
		filepath.Join(vmDir, "aux.img"),
		filepath.Join(vmDir, "hw.model"),
		filepath.Join(vmDir, "machine.id"),
	}
	for _, path := range resetFiles {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", fmt.Errorf("reset %s: %w", path, err)
		}
	}

	if len(issues) > 0 {
		notePath := filepath.Join(backupDir, "RECOVERY_NOTE.txt")
		note := fmt.Sprintf("Recovery triggered at %s\nMetadata issues detected: %s\nReset files: aux.img, hw.model, machine.id\n",
			time.Now().Format(time.RFC3339), strings.Join(issues, ", "))
		_ = os.WriteFile(notePath, []byte(note), 0644)
	}

	return backupDir, nil
}

// validateVMSettings validates the VM configuration settings.
func validateVMSettings() error {
	configClass := vz.GetVZVirtualMachineConfigurationClass()
	minCPU := configClass.MinimumAllowedCPUCount()
	maxCPU := configClass.MaximumAllowedCPUCount()
	minMem := configClass.MinimumAllowedMemorySize() / (1024 * 1024 * 1024)
	maxMem := configClass.MaximumAllowedMemorySize() / (1024 * 1024 * 1024)

	if cpuCount < uint(minCPU) || cpuCount > uint(maxCPU) {
		return fmt.Errorf("cpu count must be between %d and %d", minCPU, maxCPU)
	}
	if memoryGB < minMem || memoryGB > maxMem {
		return fmt.Errorf("memory must be between %d GB and %d GB", minMem, maxMem)
	}
	return nil
}

// buildVMConfigurationWithConfig builds a VZVirtualMachineConfiguration for macOS.
func buildVMConfigurationWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, diskImagePath string) (vz.VZVirtualMachineConfiguration, error) {
	// Resolve symlinks for all paths
	diskImagePath = resolvePath(diskImagePath)

	plan, err := guestplan.MacOS(rc, hc)
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, err
	}
	netConfig, err := ParseNetworkMode(plan.Network.Mode)
	if err != nil {
		return vz.VZVirtualMachineConfiguration{}, fmt.Errorf("parse network mode: %w", err)
	}
	macAddr := loadOrCreateMACAddress()
	builderNetwork := macosconfig.Network{Config: netConfig}
	if macAddr.ID != 0 {
		builderNetwork.MAC = &macAddr
	}
	if netConfig.Mode == NetworkModeFileHandle || netConfig.Mode == NetworkModeNone {
		builderNetwork = macosconfig.Network{}
	}

	var audioConfig *audiox.Config
	if plan.Audio.Enabled {
		audioConfig = &audiox.Config{
			InputEnabled:  plan.Audio.HostInput,
			OutputEnabled: plan.Audio.HostOutput,
		}
	}

	displayConfigs := make([]displayx.Config, 0, len(plan.Display))
	for _, d := range plan.Display {
		displayConfigs = append(displayConfigs, displayx.Config{Width: d.Width, Height: d.Height, PPI: d.PPI})
	}
	minimalProfile := hc.RuntimeProfile == "minimal"
	config, err := macosconfig.Build(macosconfig.Config{
		CPUCount:      plan.CPUCount,
		MemoryGB:      plan.MemoryGB,
		Display:       displayConfigs,
		Network:       builderNetwork,
		Audio:         audioConfig,
		Keyboard:      true,
		Pointing:      true,
		Entropy:       true,
		USBController: !minimalProfile,
		MemoryBalloon: !minimalProfile,
		Socket:        !minimalProfile,
	})
	if err != nil {
		return config, fmt.Errorf("build macos device config: %w", err)
	}

	// Platform configuration (macOS)
	platformConfig := vz.NewVZMacPlatformConfiguration()

	// Machine identifier (unique to this VM)
	machineID, err := loadOrCreateMachineIdentifier()
	if err != nil {
		return config, fmt.Errorf("machine identifier: %w", err)
	}
	platformConfig.SetMachineIdentifier(&machineID)

	// Hardware model from restore image's mostFeaturefulSupportedConfiguration
	hwModel, err := loadOrCreateHardwareModel()
	if err != nil {
		return config, fmt.Errorf("hardware model: %w", err)
	}
	platformConfig.SetHardwareModel(&hwModel)

	// Auxiliary storage (NVRAM, etc.)
	// Use UTM bundle's auxiliary storage path if set, otherwise default.
	auxStoragePath := filepath.Join(hc.VMDir, "aux.img")
	if utmAuxStoragePath != "" {
		auxStoragePath = utmAuxStoragePath
	}
	var auxStorage vz.VZMacAuxiliaryStorage
	if _, statErr := os.Stat(auxStoragePath); errors.Is(statErr, os.ErrNotExist) {
		if hc.Verbose {
			fmt.Println("  Creating auxiliary storage...")
		}
		var err error
		auxStorage, err = identityx.CreateMacAuxiliaryStorage(auxStoragePath, hwModel, true)
		if err != nil {
			return config, fmt.Errorf("failed to create auxiliary storage: %w", err)
		}
	} else {
		if hc.Verbose {
			fmt.Println("  Loading existing auxiliary storage...")
		}
		var err error
		auxStorage, err = identityx.LoadMacAuxiliaryStorage(auxStoragePath)
		if err != nil {
			return config, err
		}
	}
	if auxStorage.ID != 0 {
		platformConfig.SetAuxiliaryStorage(&auxStorage)
	}
	config.SetPlatform(&platformConfig.VZPlatformConfiguration)

	// Boot loader
	bootloader := vz.NewVZMacOSBootLoader()
	config.SetBootLoader(&bootloader.VZBootLoader)

	// Storage
	diskAttachment, err := createSystemDiskAttachmentWithCaching(diskImagePath, false)
	if err != nil {
		return config, fmt.Errorf("failed to create disk attachment: %w", err)
	}

	// Create block device custom config
	storageConfig := vz.NewVirtioBlockDeviceConfigurationWithAttachment(&diskAttachment)
	storageConfig.Retain()
	configx.SetStorageDevices(config, storageConfig)

	if hc.Verbose {
		for i, d := range displayConfigs {
			fmt.Printf("  Display %d: %dx%d @ %d PPI\n", i+1, d.Width, d.Height, d.PPI)
		}
	}

	// Network configuration not covered by vzkit's mechanical builder.
	if netConfig.Mode == NetworkModeFileHandle {
		networkDeviceConfig, err := CreateNetworkDeviceConfiguration(netConfig)
		if err != nil {
			return config, fmt.Errorf("create network device: %w", err)
		}
		if macAddr.ID != 0 {
			networkDeviceConfig.SetMACAddress(&macAddr)
		}
		configx.SetNetworkDevices(config, networkDeviceConfig)
	}

	// USB storage devices
	if len(usbDevices) > 0 {
		if minimalProfile {
			fmt.Println("warning: ignoring -usb devices with -runtime-profile minimal")
		} else {
			if err := AddUSBStorageToConfig(config, usbDevices); err != nil {
				return config, fmt.Errorf("add USB storage: %w", err)
			}
		}
	}

	// Serial console (for streaming output to stdout/stderr)
	if minimalProfile {
		if rc.SerialOutput != "none" {
			fmt.Println("warning: ignoring -serial with -runtime-profile minimal")
		}
	} else {
		serialConfig := createSerialConsoleConfig()
		if serialConfig.ID != 0 {
			configx.SetSerialPorts(config, serialConfig)
			if hc.Verbose {
				fmt.Println("  Serial console attached (output to stdout)")
			}
		}
	}

	// Clipboard sharing (SPICE agent over Virtio console)
	if minimalProfile {
		if rc.EnableClipboard {
			fmt.Println("warning: ignoring -clipboard with -runtime-profile minimal")
		}
	} else if rc.EnableClipboard {
		clipboardDevice, err := clipboard.NewConfig()
		if err != nil {
			fmt.Printf("  warning: clipboard: %v\n", err)
		} else if clipboardDevice.ID != 0 {
			config.SetConsoleDevices([]vz.VZConsoleDeviceConfiguration{
				vz.VZConsoleDeviceConfigurationFromID(clipboardDevice.ID),
			})
			if hc.Verbose {
				fmt.Println("  Clipboard sharing enabled (SPICE agent)")
			}
		}
	}

	if !minimalProfile {
		// Volume mounts (VirtioFS) - docker-style -v flag
		var allVirtioConfigs []vz.VZVirtioFileSystemDeviceConfiguration

		effectiveVolumes := getEffectiveVolumes()
		if len(effectiveVolumes) > 0 {
			volumeConfigs, err := createVolumeConfigs(effectiveVolumes)
			if err != nil {
				fmt.Printf("warning: volume config: %v\n", err)
			} else {
				allVirtioConfigs = append(allVirtioConfigs, volumeConfigs...)
			}
		}

		// Dedicated VirtioFS device for toolbar-managed shared folders,
		// created so the GUI can hotplug folders at runtime. Sandboxed
		// runs omit it.
		if sharedFoldersDeviceAllowed() {
			sharedFoldersDevice := createSharedFoldersDevice(effectiveSharedFolders(hc.VMDir))
			if sharedFoldersDevice.ID != 0 {
				allVirtioConfigs = append(allVirtioConfigs, sharedFoldersDevice)
			}
		}

		// Apply all VirtioFS configurations
		if len(allVirtioConfigs) > 0 {
			setDirectorySharingDevicesMulti(config, allVirtioConfigs)
		}
	} else {
		effectiveVolumes := getEffectiveVolumes()
		if len(effectiveVolumes) > 0 || len(LoadSharedFolders(hc.VMDir)) > 0 {
			fmt.Println("warning: ignoring shared folders/volumes with -runtime-profile minimal")
		}
	}

	if err := applyPrivateVMConfigurationWithRunConfig(config, rc); err != nil {
		return config, err
	}

	if _, err := config.ValidateWithError(); err != nil {
		return config, fmt.Errorf("validate configuration: %w", err)
	}

	return config, nil
}

// loadOrCreateMachineIdentifier loads an existing machine identifier or creates a new one.
func loadOrCreateMachineIdentifier() (vz.VZMacMachineIdentifier, error) {
	machineIDPath := filepath.Join(vmDir, "machine.id")

	// Check if we have a saved machine identifier
	if machineID, err := identityx.LoadMacMachineIdentifier(machineIDPath); err == nil {
		if verbose {
			fmt.Println("  Loaded existing machine identifier")
		}
		return machineID, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return vz.VZMacMachineIdentifier{}, err
	}

	// Create new machine identifier
	machineID := vz.NewVZMacMachineIdentifier()
	if verbose {
		fmt.Println("  Created new machine identifier")
	}

	// Save for future use
	if err := saveMachineIdentifier(machineID, machineIDPath); err != nil {
		fmt.Printf("  warning: could not save machine identifier: %v\n", err)
	}

	return machineID, nil
}

// saveMachineIdentifier saves the machine identifier data representation to a file.
func saveMachineIdentifier(machineID vz.VZMacMachineIdentifier, path string) error {
	return identityx.SaveMacMachineIdentifier(machineID, path)
}

// loadOrCreateMACAddress loads an existing MAC address or creates a new one.
func loadOrCreateMACAddress() vz.VZMACAddress {
	return loadOrCreateMACAddressForVM(vmDir)
}

func loadOrCreateMACAddressForVM(vmDirectory string) vz.VZMACAddress {
	macPath := filepath.Join(vmDirectory, "mac.address")

	if data, err := os.ReadFile(macPath); err == nil && len(data) > 0 {
		macStr := strings.TrimSpace(string(data))
		macAddr := vz.NewMACAddressWithString(macStr)
		if macAddr.ID != 0 {
			if verbose {
				fmt.Printf("  Loaded existing MAC address: %s\n", macStr)
			}
			return macAddr
		}
	}

	macAddr := vz.GetVZMACAddressClass().RandomLocallyAdministeredAddress()
	if verbose {
		fmt.Printf("  Created new MAC address: %s\n", macAddr.String())
	}

	if err := os.WriteFile(macPath, []byte(macAddr.String()+"\n"), 0644); err != nil {
		fmt.Printf("  warning: could not save MAC address: %v\n", err)
	}

	return macAddr
}

// loadOrCreateHardwareModel loads an existing hardware model or creates one from a restore image.
func loadOrCreateHardwareModel() (vz.VZMacHardwareModel, error) {
	hwModelPath := filepath.Join(vmDir, "hw.model")

	// Check if we have a saved hardware model
	if data, err := os.ReadFile(hwModelPath); err == nil {
		if verbose {
			fmt.Printf("  Found hw.model file: %s (%d bytes)\n", hwModelPath, len(data))
		}
		model, err := identityx.LoadMacHardwareModel(hwModelPath)
		if verbose {
			fmt.Printf("  Hardware model ID: %#x, Supported: %v\n", model.ID, model.ID != 0 && model.IsSupported())
		}
		if err != nil {
			return vz.VZMacHardwareModel{}, err
		}
		return model, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return vz.VZMacHardwareModel{}, fmt.Errorf("read hardware model: %w", err)
	}

	// Try to get hardware model from IPSW or fetch latest
	var restoreImage vz.VZMacOSRestoreImage
	var err error

	if ipswPath != "" {
		fmt.Printf("  Loading restore image from: %s\n", ipswPath)
		restoreImage, err = loadMacOSRestoreImageFromPath(ipswPath)
		if err != nil {
			return vz.VZMacHardwareModel{}, fmt.Errorf("load IPSW: %w", err)
		}
	} else {
		fmt.Println("  Fetching latest restore image info...")
		restoreImage, err = fetchLatestRestoreImageObject()
		if err != nil {
			return vz.VZMacHardwareModel{}, fmt.Errorf("fetch restore image: %w", err)
		}
	}

	// Get mostFeaturefulSupportedConfiguration from restore image
	configReqs := getMostFeaturefulSupportedConfiguration(restoreImage)
	if configReqs.ID == 0 {
		return vz.VZMacHardwareModel{}, fmt.Errorf("restore image has no supported configuration for this host")
	}

	// Get hardware model from configuration requirements
	model := getHardwareModel(&configReqs)
	if model.ID == 0 {
		return vz.VZMacHardwareModel{}, fmt.Errorf("failed to get hardware model from restore image")
	}

	if model.ID == 0 {
		return vz.VZMacHardwareModel{}, fmt.Errorf("hardware model is nil")
	}

	if !model.IsSupported() {
		return vz.VZMacHardwareModel{}, fmt.Errorf("hardware model not supported on this host")
	}

	// Save hardware model for future use
	if err := saveHardwareModel(model, hwModelPath); err != nil {
		fmt.Printf("  warning: could not save hardware model: %v\n", err)
	}

	if verbose {
		fmt.Printf("  Using hardware model from restore image (build: %s)\n", restoreImage.BuildVersion())
	}
	return model, nil
}

// saveHardwareModel saves the hardware model data representation to a file.
func saveHardwareModel(model vz.VZMacHardwareModel, path string) error {
	return identityx.SaveMacHardwareModel(model, path)
}

// createSharedFoldersDevice creates a VirtioFS device with a MultipleDirectoryShare
// for toolbar-managed shared folders. This device is always created so the GUI can
// hotplug folders at runtime without requiring -v flags at boot.
func createSharedFoldersDevice(folders []SharedFolderEntry) vz.VZVirtioFileSystemDeviceConfiguration {
	fsConfig := vz.NewVirtioFileSystemDeviceConfigurationWithTag(SharedFoldersVirtioFSTag)
	if fsConfig.ID == 0 {
		return fsConfig
	}
	fsConfig.Retain()

	// Build initial share from persisted toolbar folders.
	keys := make([]objectivec.IObject, 0, len(folders))
	values := make([]objectivec.IObject, 0, len(folders))
	for _, f := range folders {
		if _, err := os.Stat(f.Path); err != nil {
			fmt.Printf("warning: shared folder not found: %s\n", f.Path)
			continue
		}
		url := foundation.NewURLFileURLWithPath(f.Path)
		url.Retain()
		sharedDir := vz.NewSharedDirectoryWithURLReadOnly(url, f.ReadOnly)
		sharedDir.Retain()
		nsKey := objc.String(f.Tag)
		keys = append(keys, objectivec.ObjectFromID(nsKey))
		values = append(values, objectivec.ObjectFromID(sharedDir.ID))
		mode := "rw"
		if f.ReadOnly {
			mode = "ro"
		}
		fmt.Printf("Shared folder: %s -> %s/%s (%s)\n", f.Path, defaultSharedFoldersMountPoint, f.Tag, mode)
	}

	var dict foundation.NSDictionary
	if len(keys) > 0 {
		dict = newDictFromSlices(values, keys)
	} else {
		dict = foundation.NewNSDictionary()
	}
	share := vz.NewMultipleDirectoryShareWithDirectories(&dict)
	share.Retain()
	fsConfig.SetShare(&share.VZDirectoryShare)
	return fsConfig
}

// newDictFromSlices creates an NSDictionary from Go slices using the
// initWithObjects:forKeys:count: selector. The NSArray-based
// initWithObjects:forKeys: does not work with purego because objc.Send
// passes Go slices as raw pointers instead of converting them to NSArrays.
func newDictFromSlices(values, keys []objectivec.IObject) foundation.NSDictionary {
	count := len(values)
	if count == 0 {
		return foundation.NewNSDictionary()
	}
	// Extract raw objc IDs so we can pass a C array pointer.
	valIDs := make([]objc.ID, count)
	keyIDs := make([]objc.ID, count)
	for i := range values {
		valIDs[i] = values[i].GetID()
		keyIDs[i] = keys[i].GetID()
	}
	instance := objc.Send[objc.ID](objc.ID(objc.GetClass("NSDictionary")), objc.Sel("alloc"))
	rv := objc.Send[objc.ID](instance, objc.Sel("initWithObjects:forKeys:count:"),
		objc.CArray(valIDs), objc.CArray(keyIDs), uint(count))
	return foundation.NSDictionaryFromID(rv)
}

func setDirectorySharingDevicesMulti(config vz.VZVirtualMachineConfiguration, devices []vz.VZVirtioFileSystemDeviceConfiguration) {
	configx.SetDirectorySharingDevices(config, devices)
}

func startVMWithQueueForRun(vm vz.VZVirtualMachine, queue dispatch.Queue, bundle *RunBundle, metrics runMetricRecorder, rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	target := vmSelectionFromHostConfig(hc)
	if rc.GUI {
		return runVMWithGUI(vm, queue, bundle, metrics, rc, hc)
	}

	// Headless mode keeps an ordered-out VM window for GUI attach and
	// framebuffer screenshots. Initialize NSApplication before starting or
	// restoring the VM so resume paths do not bootstrap AppKit against a live VM.
	app := ensureAppReady(appkit.NSApplicationActivationPolicyAccessory)
	guiController, err := newHeadlessGUIController(app, target, vm, queue, nil, false, rc, hc)
	if err != nil {
		return fmt.Errorf("headless presentation: %w", err)
	}
	preparedHeadlessGUIController = guiController

	if err := startConfiguredVM(vm, queue, true, metrics, rc, hc); err != nil {
		preparedHeadlessGUIController = nil
		return err
	}

	return runVMHeadless(vm, queue, bundle, metrics, rc, hc)
}

func startConfiguredVM(vm vz.VZVirtualMachine, queue dispatch.Queue, pumpRunLoop bool, metrics runMetricRecorder, rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	// Handle boot-args - save to file for manual application inside guest
	if rc.BootArgs != "" {
		bootArgsPath := filepath.Join(hc.VMDir, "boot-args.txt")
		if err := os.WriteFile(bootArgsPath, []byte(rc.BootArgs+"\n"), 0644); err != nil {
			fmt.Printf("warning: could not save boot-args: %v\n", err)
		} else {
			fmt.Printf("Boot args saved to: %s\n", bootArgsPath)
			fmt.Printf("To apply inside guest: sudo nvram boot-args=\"%s\"\n", rc.BootArgs)
		}
	}

	// Try to restore from suspend state (UTM-style fast resume)
	if rc.SkipResume && hasSuspendStateForVM(hc.VMDir) {
		fmt.Println("Discarding saved suspend state and performing cold boot...")
		os.Remove(suspendStatePathForVM(hc.VMDir))
		os.Remove(suspendConfigPathForVM(hc.VMDir))
	}
	if hasSuspendStateForVM(hc.VMDir) && (windowsMode || vmconfig.DetectOSType(hc.VMDir) == "Windows") {
		fmt.Println("Windows suspend/resume is unsupported; moving aside stray suspend state and performing cold boot...")
		if err := moveAsideSuspendStateForVM(hc.VMDir, "windows-unsupported"); err != nil {
			return err
		}
	}
	if hasSuspendStateForVM(hc.VMDir) && !rc.SkipResume && runRequiresColdBootForRun(rc) {
		reason := coldBootReasonForRun(rc)
		fmt.Printf("%s requires a cold boot; moving aside saved suspend state...\n", reason)
		if err := moveAsideSuspendStateForVM(hc.VMDir, reason); err != nil {
			return err
		}
	}
	if canSaveRestore && !runRequiresColdBootForRun(rc) && hasSuspendStateForVM(hc.VMDir) {
		stateFile := suspendStatePathForVM(hc.VMDir)
		if err := checkSuspendConfigMatchForRun(rc, hc); err != nil {
			fmt.Printf("Cannot restore suspend state: %v\n", err)
			fmt.Println("Performing cold boot...")
			if err := moveAsideSuspendStateForVM(hc.VMDir, "config-mismatch"); err != nil {
				return err
			}
		} else {
			if info, err := os.Stat(stateFile); err == nil {
				fmt.Printf("Restoring VM from suspended state (%s)...\n", bytefmt.Size(info.Size()))
			} else {
				fmt.Println("Restoring VM from suspended state...")
			}
			if err := restoreAndResumeVM(vm, queue, hc); err == nil {
				setActiveBootSessionMode(bootSessionModeNormal)
				fmt.Println("VM resumed from saved state")
				os.Remove(suspendConfigPathForVM(hc.VMDir))
				return nil
			} else {
				fmt.Printf("Suspend restore failed: %v\n", err)
				fmt.Println("Performing cold boot...")
				if err := moveAsideSuspendStateForVM(hc.VMDir, "restore-failed"); err != nil {
					return err
				}
			}
		}
	}

	if summary := privateRuntimeSummaryForRun(rc); summary != "" {
		fmt.Printf("Starting virtual machine (%s)...\n", summary)
	} else {
		fmt.Println("Starting virtual machine...")
	}
	noteVMRuntimePhase(hc.VMDir, "starting", "awaiting-start")
	started := time.Now()
	startErr := beginVMStart(vm, queue, rc)
	diagDiskPath := rc.DiskPath
	if diagDiskPath == "" {
		diagDiskPath = filepath.Join(hc.VMDir, "disk.img")
	}
	if err := waitForVMStart(vm, queue, startErr, pumpRunLoop, vmStartDiagnostics{
		VMDir:       hc.VMDir,
		DiskPath:    diagDiskPath,
		QueueHandle: queue.Handle(),
		BootMode:    bootSessionModeString(currentBootSessionMode()),
		Recovery:    rc.RecoveryMode,
		Headless:    rc.Headless,
	}); err != nil {
		if metrics != nil {
			metrics.EmitMetricEvent("vm_start", started, err.Error(), nil)
		}
		if !printNSErrorSummary("VM start error", err) {
			fmt.Fprintf(os.Stderr, "error: vm start: %v\n", err)
		}
		// Check if the disk is still attached — a common cause of
		// "storage device attachment is invalid".
		diskFile := diskPath
		if diskFile == "" {
			diskFile = filepath.Join(hc.VMDir, "disk.img")
		}
		if _, found, _ := disk.FindAttachedDisk(diskFile); found {
			fmt.Println()
			fmt.Println("Hint: the disk image is still mounted from a previous inject/verify.")
			fmt.Println("  Run: ./cove disk-detach")
		} else if isVZStorageAttachmentError(err) {
			if lease := staleDiskLeaseForStart(hc.VMDir); lease != nil {
				fmt.Println()
				fmt.Printf("Hint: a stale Virtualization process (%s) is holding this VM's disk open.\n", lease.pidList())
				fmt.Printf("  Recover with: cove doctor clear-stale-locks %s\n", lease.Name)
			}
		}
		return fmt.Errorf("vm start failed: %w", err)
	}
	fmt.Println("VM started successfully")
	noteVMRuntimeState(hc.VMDir, "running")
	if metrics != nil {
		metrics.EmitMetricEvent("vm_start", started, "ok", nil)
	}
	return nil
}

func beginVMStart(vm vz.VZVirtualMachine, queue dispatch.Queue, rc vmrun.RunConfig) <-chan error {
	startErr := make(chan error, 1)
	startHandlerFn := func(err error) {
		startErr <- snapshotNSError(err)
	}

	if verbose {
		fmt.Printf("beginVMStart: queue=%#x currentState=%s recovery=%v\n",
			queue.Handle(), vmStateName(vz.VZVirtualMachineState(vm.State())), rc.RecoveryMode)
	}

	DispatchAsyncQueue(queue, func() {
		state := vz.VZVirtualMachineState(vm.State())
		switch state {
		case vz.VZVirtualMachineStateRunning:
			startErr <- nil
			return
		case vz.VZVirtualMachineStatePaused:
			if rc.RecoveryMode || privateMacStartOptionsEnabledForRun(rc) {
				startErr <- fmt.Errorf("private macOS boot options require a stopped VM; stop it first")
				return
			}
			setActiveBootSessionMode(bootSessionModeNormal)
			vm.ResumeWithCompletionHandler(startHandlerFn)
			return
		case vz.VZVirtualMachineStateStarting, vz.VZVirtualMachineStateResuming, vz.VZVirtualMachineStateRestoring:
			startErr <- errVMStartupInProgress
			return
		case vz.VZVirtualMachineStatePausing, vz.VZVirtualMachineStateStopping, vz.VZVirtualMachineStateSaving:
			startErr <- fmt.Errorf("vm busy in state %s", vmStateName(state))
			return
		}
		if rc.RecoveryMode {
			fmt.Println("Starting VM in recovery mode...")
			setActiveBootSessionMode(bootSessionModeRecovery)
			startVMWithRunConfig(vm, rc, startHandlerFn)
			return
		}
		if privateMacStartOptionsEnabledForRun(rc) {
			setActiveBootSessionMode(bootSessionModePrivateStart)
			startVMWithRunConfig(vm, rc, startHandlerFn)
			return
		}
		setActiveBootSessionMode(bootSessionModeNormal)
		vm.StartWithCompletionHandler(startHandlerFn)
	})

	return startErr
}

type vmStartDiagnostics struct {
	VMDir       string
	DiskPath    string
	QueueHandle uintptr
	BootMode    string
	Recovery    bool
	Headless    bool
}

func (d vmStartDiagnostics) String() string {
	diskPath := d.DiskPath
	if diskPath == "" && d.VMDir != "" {
		diskPath = filepath.Join(d.VMDir, "disk.img")
	}
	diskAttached := "unknown"
	if diskPath != "" {
		if _, found, _ := disk.FindAttachedDisk(diskPath); found {
			diskAttached = "yes"
		} else {
			diskAttached = "no"
		}
	}
	controlSocket := "unknown"
	if d.VMDir != "" {
		if isVMRunningAt(d.VMDir) {
			controlSocket = "connected"
		} else {
			controlSocket = "not connected"
		}
	}
	return fmt.Sprintf("queue=%#x boot_mode=%s recovery=%v headless=%v disk_attached=%s control_socket=%s",
		d.QueueHandle, d.BootMode, d.Recovery, d.Headless, diskAttached, controlSocket)
}

type vmStartWaitOptions struct {
	Timeout     time.Duration
	PollEvery   time.Duration
	PumpRunLoop bool
	Diagnostics vmStartDiagnostics
}

func waitForVMStart(vm vz.VZVirtualMachine, queue dispatch.Queue, startErr <-chan error, pumpRunLoop bool, diagnostics vmStartDiagnostics) error {
	return waitForVMStartPoll(startErr, func() (vz.VZVirtualMachineState, error) {
		return currentVMState(vm, queue)
	}, vmStartWaitOptions{
		Timeout:     startTimeout,
		PollEvery:   10 * time.Millisecond,
		PumpRunLoop: pumpRunLoop,
		Diagnostics: diagnostics,
	})
}

func waitForVMStartPoll(startErr <-chan error, poll func() (vz.VZVirtualMachineState, error), opts vmStartWaitOptions) error {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	pollEvery := opts.PollEvery
	if pollEvery <= 0 {
		pollEvery = 10 * time.Millisecond
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
	lastState := "unknown"
	lastPollErr := ""
	for {
		select {
		case err := <-startErr:
			if errors.Is(err, errVMStartupInProgress) {
				return waitForVMRunningPoll(poll, opts)
			}
			return err
		case <-deadline.C:
			if lastPollErr != "" {
				lastState = lastState + " (" + lastPollErr + ")"
			}
			return fmt.Errorf("VM start timeout — last state: %s; diagnostics: %s", lastState, opts.Diagnostics.String())
		case <-ticker.C:
			state, err := poll()
			if err == nil {
				lastState = vmstate.Label(state)
				lastPollErr = ""
				switch state {
				case vz.VZVirtualMachineStateRunning:
					return nil
				case vz.VZVirtualMachineStateError:
					return fmt.Errorf("vm entered error state during startup")
				case vz.VZVirtualMachineStateStopped:
					// Allow the in-flight start callback to report the failure.
				}
			} else {
				lastPollErr = err.Error()
			}
			if opts.PumpRunLoop {
				vzkit.RunRunLoopOnce()
			}
		}
	}
}

func waitForVMRunningPoll(poll func() (vz.VZVirtualMachineState, error), opts vmStartWaitOptions) error {
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	pollEvery := opts.PollEvery
	if pollEvery <= 0 {
		pollEvery = 10 * time.Millisecond
	}
	deadline := time.Now().Add(timeout)
	lastState := "unknown"
	lastPollErr := ""
	for time.Now().Before(deadline) {
		state, err := poll()
		if err != nil {
			lastPollErr = err.Error()
		} else {
			lastState = vmstate.Label(state)
			lastPollErr = ""
			switch state {
			case vz.VZVirtualMachineStateRunning:
				return nil
			case vz.VZVirtualMachineStateError:
				return fmt.Errorf("vm entered error state during startup")
			case vz.VZVirtualMachineStateStopped:
				return fmt.Errorf("vm returned to stopped state during startup")
			}
		}
		if opts.PumpRunLoop {
			vzkit.RunRunLoopOnce()
		}
		time.Sleep(pollEvery)
	}
	if lastPollErr != "" {
		lastState = lastState + " (" + lastPollErr + ")"
	}
	return fmt.Errorf("VM start timeout — last state: %s; diagnostics: %s", lastState, opts.Diagnostics.String())
}

func currentVMState(vm vz.VZVirtualMachine, queue dispatch.Queue) (vz.VZVirtualMachineState, error) {
	stateCh := make(chan vz.VZVirtualMachineState, 1)
	DispatchAsyncQueue(queue, func() {
		stateCh <- vz.VZVirtualMachineState(vm.State())
	})
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case state := <-stateCh:
		return state, nil
	case <-timer.C:
		return 0, fmt.Errorf("timed out checking VM state")
	}
}

// runVMHeadless runs the VM in headless mode with serial console and signal handling.
func runVMHeadless(vm vz.VZVirtualMachine, queue dispatch.Queue, bundle *RunBundle, metrics runMetricRecorder, rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	target := vmSelectionFromHostConfig(hc)
	// Put terminal in raw mode for serial console interaction
	var restoreTerminal func()
	if rc.SerialOutput == "stdout" {
		restoreTerminal = setRawMode()
	}

	app := ensureAppReady(appkit.NSApplicationActivationPolicyAccessory)

	sock := target.controlSocketPath()
	controlServer := NewControlServerWithVMDir(sock, target.Directory)
	controlServer.SetRunContext(rc, hc)
	controlServer.SetRunBundle(bundle)
	controlServer.SetMetricsRecorder(metrics)
	controlServer.SetVM(vm, queue)
	runtimeFeatures, err := newRuntimeFeatureState()
	if err != nil {
		if restoreTerminal != nil {
			restoreTerminal()
		}
		return fmt.Errorf("runtime features: %w", err)
	}
	controlServer.SetRuntimeFeatureState(runtimeFeatures)
	guiController := preparedHeadlessGUIController
	preparedHeadlessGUIController = nil
	if guiController == nil {
		guiController, err = newHeadlessGUIController(app, target, vm, queue, nil, false, rc, hc)
		if err != nil {
			if restoreTerminal != nil {
				restoreTerminal()
			}
			return fmt.Errorf("headless presentation: %w", err)
		}
	}
	guiController.setControlBindings(controlServer)
	controlServer.SetGUIController(guiController)
	if err := controlServer.Start(); err != nil {
		fmt.Printf("warning: control socket: %v\n", err)
	} else {
		fmt.Printf("Control socket: %s\n", sock)
		if verbose {
			fmt.Printf("  cove ctl -socket %s agent-ping\n", sock)
			fmt.Printf("  cove ctl -socket %s gui open\n", sock)
		}
	}
	if runHTTPAddr != "" {
		name := target.elevationLabel()
		ln, err := controlServer.StartHTTP(runHTTPAddr, name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: start http: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "cove HTTP API listening at http://%s\n", ln.Addr())
		}
	}
	startRuntimeFeatureServices(runtimeFeatures, vm, queue)
	startControlRuntimeInfrastructure(controlServer)
	if err := startConfiguredPortForwards(controlServer); err != nil {
		if restoreTerminal != nil {
			restoreTerminal()
		}
		return err
	}

	if !rc.RecoveryMode && rc.OS != vmrun.GuestWindows {
		go checkAgentAvailability(newControlServerAgentAvailabilityTarget(controlServer, target.Name))
	}

	// Auto-mount tagged volumes in guest if requested.
	if autoMountVolumes {
		ctx, cancelAutoMount := context.WithCancel(context.Background())
		defer cancelAutoMount()
		go autoMountTaggedVolumes(ctx, controlServer, getEffectiveVolumes())
	}

	var runErrMu sync.Mutex
	var runErr error
	setRunErr := func(err error) {
		if err == nil {
			return
		}
		runErrMu.Lock()
		if runErr == nil {
			runErr = err
		}
		runErrMu.Unlock()
	}
	getRunErr := func() error {
		runErrMu.Lock()
		defer runErrMu.Unlock()
		return runErr
	}
	var automationStopOnce sync.Once
	handleUnattendedError := func(err error) {
		if err == nil {
			return
		}
		wrapped := fmt.Errorf("unattended setup failed: %w", err)
		if !shouldStopOnAutomationFailureForRun(rc) {
			fmt.Fprintf(os.Stderr, "warning: %v\n", wrapped)
			return
		}
		automationStopOnce.Do(func() {
			setRunErr(wrapped)
			fmt.Fprintf(os.Stderr, "error: %v\n", wrapped)
			fmt.Fprintln(os.Stderr, "Stopping VM without suspend so the next run can cold boot cleanly.")
			hardStopVM(vm, queue)
		})
	}

	if rc.Unattended {
		go func() {
			handleUnattendedError(runUnattendedSetup(controlServer, rc))
		}()
	} else if rc.ProvisionUser != "" && shouldRunGUIAutomationForRun(target, rc) {
		go runProvisioningAutomation(controlServer, rc)
	} else if creds := resolveLoginScreenWatchdogCredentialsForRun(rc, target); creds.Valid() &&
		loginScreenWatchdogWanted(rc, hc.VMDir, canSaveRestore) {
		go runLoginScreenWatchdog(controlServer, creds)
	}

	// `-shell` (Linux only): pipe a guest shell to the host terminal once the
	// agent is up. Validation in validateLaunchOptions guarantees -linux and
	// not -headless. The session goroutine triggers VM shutdown on exit so
	// the user gets a single integrated session. We use an atomic.Pointer to
	// inject quitRuntime after it is defined below — the goroutine spends
	// seconds in waitForAgentReady before it can race the assignment, but
	// the atomic read keeps us correct under the race detector.
	var shellQuit atomic.Pointer[func()]
	var shellCancel context.CancelFunc
	if linuxShell && linuxMode {
		var shellCtx context.Context
		shellCtx, shellCancel = context.WithCancel(context.Background())
		go func() {
			err := runLinuxShellSession(shellCtx, controlServer)
			if err != nil {
				setRunErr(fmt.Errorf("guest shell: %w", err))
			}
			postDummyEvent(app)
			if fn := shellQuit.Load(); fn != nil {
				(*fn)()
			}
		}()
		defer shellCancel()
	}

	type vmStateUpdate struct {
		mu            sync.Mutex
		newState      vz.VZVirtualMachineState
		changed       bool
		terminate     bool
		signalCleanup bool
	}
	var stateUpdate vmStateUpdate
	stateUpdate.newState = -1

	monitorDone := make(chan struct{})
	var stopMonitorOnce sync.Once
	stopMonitor := func() {
		stopMonitorOnce.Do(func() {
			close(monitorDone)
		})
	}
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		var lastState vz.VZVirtualMachineState = -1
		for {
			select {
			case <-monitorDone:
				return
			case <-ticker.C:
			}
			state := vz.VZVirtualMachineState(vm.State())
			if state != lastState {
				lastState = state
				noteVMRuntimeState(target.Directory, vmstate.Label(state))
				stateUpdate.mu.Lock()
				stateUpdate.newState = state
				stateUpdate.changed = true
				stateUpdate.mu.Unlock()
			}
			if state == vz.VZVirtualMachineStateStopped || state == vz.VZVirtualMachineStateError {
				if vmBootTransitionInProgress() {
					// A restart or recovery boot is stopping the VM on
					// purpose; it will start it again.
					continue
				}
				stateUpdate.mu.Lock()
				if stateUpdate.signalCleanup {
					stateUpdate.mu.Unlock()
					return
				}
				stateUpdate.terminate = true
				stateUpdate.changed = true
				stateUpdate.mu.Unlock()
				return
			}
		}
	}()

	// Setup cleanup on exit — save state if possible, otherwise hard stop.
	var statusItem *VMStatusItemController
	var appLoopStop atomic.Bool
	// suspendSaved records that cleanup actually wrote a suspend state, and
	// cleanupBegan/cleanupDone let the exit path wait for an in-flight cleanup.
	// Without both, the exit path below would delete the state file cleanup just
	// saved — and could do so while the save was still running.
	var suspendSaved atomic.Bool
	var cleanupBegan atomic.Bool
	cleanupDone := make(chan struct{})
	cleanup := func() {
		defer close(cleanupDone)
		stopMonitor()
		stopControlRuntimeInfrastructure(controlServer)
		guiController.Shutdown()
		if restoreTerminal != nil {
			restoreTerminal()
		}
		if canSuspendVM(vm, queue) {
			fmt.Println("\nSuspending VM...")
			if err := suspendVM(vm, queue, rc, hc); err != nil {
				fmt.Printf("Suspend failed: %v, stopping VM...\n", err)
				hardStopVM(vm, queue)
			} else {
				suspendSaved.Store(true)
				fmt.Println("VM suspended")
			}
		} else {
			state, _ := currentVMState(vm, queue)
			if state == vz.VZVirtualMachineStateRunning || state == vz.VZVirtualMachineStatePaused {
				if mode := currentBootSessionMode(); mode != bootSessionModeNormal {
					fmt.Printf("\nStopping VM without suspend (%s mode)...\n", bootSessionModeString(mode))
				} else {
					fmt.Println("\nStopping VM...")
				}
				noteVMRuntimeState(target.Directory, "stopping")
				hardStopVM(vm, queue)
			}
		}
		closeSerialOutputFile()
		// Stop the event pump only once the suspend (or hard stop) has finished,
		// so the exit path can never race the save it is about to inspect.
		appLoopStop.Store(true)
		postDummyEvent(app)
	}
	var cleanupOnce sync.Once
	quitRuntime := func() {
		stateUpdate.mu.Lock()
		stateUpdate.signalCleanup = true
		stateUpdate.mu.Unlock()
		cleanupBegan.Store(true)
		cleanupOnce.Do(cleanup)
	}
	shellQuit.Store(&quitRuntime)
	statusItem = NewVMStatusItemController(app, vm, queue, controlServer, appkit.NSWindow{}, guiController, nil, quitRuntime, rc, hc)
	setupSignalHandler(func() {
		quitRuntime()
	})

	var scheduleTimer func()
	scheduleTimer = func() {
		foundation.GetTimerClass().ScheduledTimerWithTimeIntervalRepeatsBlock(
			0.033,
			false,
			func(_ *foundation.NSTimer) {
				stateUpdate.mu.Lock()
				if stateUpdate.changed {
					state := stateUpdate.newState
					terminate := stateUpdate.terminate
					stateUpdate.changed = false
					if state >= 0 {
						guiController.updateStateOnMain(state)
						statusItem.UpdateState(state)
					}
					if terminate {
						// The guest stopped on its own: any saved state predates
						// that shutdown and must not be restored. The VM stopping
						// says nothing about whether it is provisioned, so the
						// inject-succeeded marker is left alone.
						discardSuspendStateForVM(hc.VMDir)
						appLoopStop.Store(true)
						postDummyEvent(app)
						stateUpdate.mu.Unlock()
						return
					}
				}
				stateUpdate.mu.Unlock()
				scheduleTimer()
			},
		)
	}
	scheduleTimer()
	runAppEventLoopUntil(app, appLoopStop.Load)

	stopMonitor()
	stopControlRuntimeInfrastructure(controlServer)
	if statusItem != nil {
		statusItem.Shutdown()
	}
	guiController.shutdownOnMain()
	if restoreTerminal != nil {
		restoreTerminal()
	}
	// Wait out an in-flight cleanup before deciding the fate of the suspend
	// state: cleanup runs on the signal-handler goroutine and its saveMachineState
	// has a 120s budget, so removing the file here unsynchronized could tear a
	// save in progress.
	if cleanupBegan.Load() {
		<-cleanupDone
	}
	if !suspendSaved.Load() {
		// No state was saved on this exit (hard stop, failed suspend, or a guest
		// shutdown), so anything left on disk is stale.
		discardSuspendStateForVM(hc.VMDir)
	}
	closeSerialOutputFile()
	noteVMRuntimeState(target.Directory, "stopped")
	fmt.Println("VM stopped")
	return getRunErr()
}

// restoreAndResumeVM restores VM state from the suspend file and resumes execution.
// The VM must be in stopped state. After restore it enters paused state, then resume
// brings it back to running.
func restoreAndResumeVM(vm vz.VZVirtualMachine, queue dispatch.Queue, hc vmrun.HostConfig) error {
	if windowsMode {
		return windowsSuspendUnsupportedError("resume")
	}
	stateFile := suspendStatePathForVM(hc.VMDir)

	// Verify the VM is in the right state for restore.
	var currentState vz.VZVirtualMachineState
	stateCh := make(chan struct{})
	DispatchAsyncQueue(queue, func() {
		currentState = vz.VZVirtualMachineState(vm.State())
		close(stateCh)
	})
	stateTimer := time.NewTimer(5 * time.Second)
	defer stateTimer.Stop()
	select {
	case <-stateCh:
	case <-stateTimer.C:
		return fmt.Errorf("timed out checking VM state")
	}
	if currentState != vz.VZVirtualMachineStateStopped {
		return fmt.Errorf("vm must be stopped to restore (current: %s)", vmStateName(currentState))
	}

	restoreURL := foundation.NewURLFileURLWithPath(stateFile)
	restoreURL.Retain()

	// Restore state (VM must be stopped → becomes paused)
	errCh := make(chan error, 1)
	DispatchAsyncQueue(queue, func() {
		vm.RestoreMachineStateFromURLCompletionHandler(restoreURL, func(err error) {
			errCh <- snapshotNSError(err)
		})
	})

	restoreTimer := time.NewTimer(60 * time.Second)
	defer restoreTimer.Stop()
	select {
	case err := <-errCh:
		if err != nil {
			info, statErr := os.Lstat(stateFile)
			if statErr == nil {
				return fmt.Errorf("restore state (file mode=%s size=%d): %w", info.Mode(), info.Size(), err)
			}
			return fmt.Errorf("restore state (file metadata unavailable): %w", err)
		}
	case <-restoreTimer.C:
		return fmt.Errorf("restore state timed out")
	}

	// Resume (paused → running)
	resumeCh := make(chan error, 1)
	DispatchAsyncQueue(queue, func() {
		vm.ResumeWithCompletionHandler(func(err error) {
			resumeCh <- snapshotNSError(err)
		})
	})

	resumeTimer := time.NewTimer(30 * time.Second)
	defer resumeTimer.Stop()
	select {
	case err := <-resumeCh:
		if err != nil {
			return fmt.Errorf("resume after restore: %w", err)
		}
	case <-resumeTimer.C:
		return fmt.Errorf("resume timed out")
	}

	// Delete suspend file after successful restore (one-shot, like UTM)
	os.Remove(stateFile)
	return nil
}

// suspendVM pauses the VM and saves its state to the suspend file.
// After a successful save the VM can be restored on next launch.
func suspendVM(vm vz.VZVirtualMachine, queue dispatch.Queue, rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	if windowsMode || vmconfig.DetectOSType(hc.VMDir) == "Windows" {
		return windowsSuspendUnsupportedError("suspend")
	}
	// Pause the VM first
	pauseCh := make(chan error, 1)
	DispatchAsyncQueue(queue, func() {
		state := vz.VZVirtualMachineState(vm.State())
		if state == vz.VZVirtualMachineStatePaused {
			pauseCh <- nil
			return
		}
		if state != vz.VZVirtualMachineStateRunning {
			pauseCh <- fmt.Errorf("vm not running (state: %d)", state)
			return
		}
		vm.PauseWithCompletionHandler(func(err error) {
			pauseCh <- snapshotNSError(err)
		})
	})

	pauseTimer := time.NewTimer(30 * time.Second)
	defer pauseTimer.Stop()
	select {
	case err := <-pauseCh:
		if err != nil {
			return fmt.Errorf("pause: %w", err)
		}
	case <-pauseTimer.C:
		return fmt.Errorf("pause timed out")
	}

	// Save state to file
	stateFile := suspendStatePathForVM(hc.VMDir)
	saveURL := foundation.NewURLFileURLWithPath(stateFile)
	saveURL.Retain()

	saveCh := make(chan error, 1)
	DispatchAsyncQueue(queue, func() {
		saveMachineStateWithRunConfig(vm, saveURL, rc, func(err error) {
			saveCh <- snapshotNSError(err)
		})
	})

	saveTimer := time.NewTimer(120 * time.Second)
	defer saveTimer.Stop()
	select {
	case err := <-saveCh:
		if err != nil {
			os.Remove(stateFile) // Clean up partial file
			return fmt.Errorf("save state: %w", err)
		}
	case <-saveTimer.C:
		os.Remove(stateFile)
		return fmt.Errorf("save state timed out")
	}

	if info, err := os.Stat(stateFile); err == nil {
		fmt.Printf("VM state saved (%s)\n", bytefmt.Size(info.Size()))
	}

	// Save config fingerprint so we can detect mismatches on restore.
	saveSuspendConfigForRun(rc, hc)

	return nil
}

// hardStopVM forcibly stops the VM. Used as fallback when suspend fails.
func hardStopVM(vm vz.VZVirtualMachine, queue dispatch.Queue) {
	DispatchAsyncQueue(queue, func() {
		if !vm.CanStop() {
			return
		}
		vm.StopWithCompletionHandler(func(err error) {
			if err := snapshotNSError(err); err != nil && !isVZCannotStopError(err) {
				fmt.Fprintf(os.Stderr, "error: vm stop: %v\n", err)
			}
		})
	})
}

// runVMWithGUI shows a GUI window with the VM display and runs the NSApplication event loop.
func runVMWithGUI(vm vz.VZVirtualMachine, queue dispatch.Queue, bundle *RunBundle, metrics runMetricRecorder, rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	target := vmSelectionFromHostConfig(hc)
	// Transform the process into a foreground app so the window server
	// routes events to us. This is required for ForceDirectExecution
	// (bare binary) where SetActivationPolicy alone doesn't work.
	transformToForegroundApp()

	app := getSharedApp()
	app.SetActivationPolicy(appkit.NSApplicationActivationPolicyRegular)
	setAppIcon(&app)
	ensureAppLaunched(app)

	if launchOrder == "start-first" {
		if verbose {
			fmt.Println("GUI launch order: start-first")
		}
		if err := startConfiguredVM(vm, queue, true, metrics, rc, hc); err != nil {
			guiAlertPresenter(appkit.NSWindow{}, "VM Start Error", err)
			return err
		}
	} else if verbose {
		fmt.Println("GUI launch order: window-first")
	}

	// Create VM view
	vmView := newCopyDropVMView(hc.VMDir)
	vmView.SetVirtualMachine(&vm)
	vmView.SetCapturesSystemKeys(false) // start with system keys going to macOS; toggle via toolbar (Cmd+K)
	// Windows display-only drivers may not accept the window backing size.
	vmView.SetAutomaticallyReconfiguresDisplay(rc.OS != vmrun.GuestWindows)
	if verbose {
		fmt.Printf("VM view created: id=%#x autoReconfiguresDisplay=%v\n",
			vmView.ID, vmView.AutomaticallyReconfiguresDisplay())
	}

	// Create window with proper frame
	contentRect := corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 100, Y: 100},
		Size:   corefoundation.CGSize{Width: defaultWindowWidth, Height: defaultWindowHeight},
	}
	window := appkit.NewWindowWithContentRectStyleMaskBackingDefer(
		contentRect,
		appkit.NSWindowStyleMaskTitled|
			appkit.NSWindowStyleMaskClosable|
			appkit.NSWindowStyleMaskMiniaturizable|
			appkit.NSWindowStyleMaskResizable,
		appkit.NSBackingStoreBuffered,
		false,
	)
	// Ensure standard chrome is visible even if style defaults were lost.
	window.SetStyleMask(
		appkit.NSWindowStyleMaskTitled |
			appkit.NSWindowStyleMaskClosable |
			appkit.NSWindowStyleMaskMiniaturizable |
			appkit.NSWindowStyleMaskResizable,
	)
	window.SetContentMinSize(corefoundation.CGSize{Width: minWindowWidth, Height: minWindowHeight})
	window.SetTitleVisibility(appkit.NSWindowTitleVisible)
	window.SetTitlebarAppearsTransparent(false)
	// Set window title based on OS type and VM name
	osLabel := "macOS VM"
	if linuxMode {
		osLabel = "Linux VM"
	} else if windowsMode {
		osLabel = "Windows VM"
	}
	windowTitle := osLabel
	if target.Name != "" && target.Name != "default" {
		windowTitle = fmt.Sprintf("%s — %s", osLabel, target.Name)
	}
	lastWindowTitle := windowTitle
	window.SetTitle(lastWindowTitle)
	restoredFrame, frameAutosaveName := configureWindowFramePersistence(window)
	if verbose {
		if restoredFrame {
			fmt.Printf("Window frame restored from %q\n", frameAutosaveName)
		} else {
			fmt.Printf("No saved window frame for %q; using default layout\n", frameAutosaveName)
		}
	}

	// Set process name for Cmd-Tab display
	procName := "cove"
	if target.Name != "" && target.Name != "default" {
		procName = fmt.Sprintf("cove (%s)", target.Name)
	}
	foundation.GetProcessInfoClass().ProcessInfo().SetProcessName(procName)

	// Show VM name on the dock icon badge.
	if target.Name != "" && target.Name != "default" {
		dockTile := app.DockTile()
		dockTile.SetBadgeLabel(target.Name)
	}

	// Set the VM view frame to match the content rect
	vmViewAsNSView(vmView).SetFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 0, Y: 0},
		Size:   contentRect.Size,
	})

	window.SetContentView(vmViewAsNSView(vmView))
	if !restoredFrame {
		window.Center()
	}

	bootOverlayTitle, bootOverlaySubtitle, holdBootOverlay := bootOverlayMessageForRun(rc, target)

	// Add a boot overlay while the VM starts. First-boot login/provisioning
	// flows keep it visible until cove sees the daemon agent; if the user
	// session is still absent, the login watchdog needs to see the guest UI.
	var bootOverlay appkit.NSView
	currentState := vz.VZVirtualMachineState(vm.State())
	if currentState != vz.VZVirtualMachineStateRunning {
		bootOverlay = createBootOverlay(currentVMViewSize(vmView, contentRect.Size), bootOverlayTitle, bootOverlaySubtitle)
		vmViewAsNSView(vmView).AddSubview(&bootOverlay)
		// While the overlay is held through a long first-boot/provisioning wait,
		// pulse the subtitle so the dark screen reads as working, not frozen.
		if holdBootOverlay || bootOverlaySubtitle != "" {
			pulseMessageOverlaySubtitle(bootOverlay)
		}
	}

	// Show window and make VM view first responder for keyboard input.
	window.MakeKeyAndOrderFront(nil)
	window.MakeFirstResponder(vmViewAsNSView(vmView).NSResponder)
	app.Activate()

	if verbose {
		fmt.Println("VM display window opened.")
	}

	// Start control socket for screenshots, keyboard, mouse control
	sock := target.controlSocketPath()
	controlServer := NewControlServerWithVMDir(sock, target.Directory)
	controlServer.SetRunContext(rc, hc)
	controlServer.SetRunBundle(bundle)
	controlServer.SetMetricsRecorder(metrics)
	controlServer.SetWindowTitleBase(windowTitle)
	lastWindowTitle = controlServer.WindowTitle()
	window.SetTitle(lastWindowTitle)
	controlServer.SetVMViewWithWindow(vmView, window)
	controlServer.SetVM(vm, queue)
	runtimeFeatures, err := newRuntimeFeatureState()
	if err != nil {
		return fmt.Errorf("runtime features: %w", err)
	}
	controlServer.SetRuntimeFeatureState(runtimeFeatures)
	if err := controlServer.Start(); err != nil {
		fmt.Printf("warning: could not start control socket: %v\n", err)
	} else {
		fmt.Printf("Control socket: %s\n", sock)
		if verbose {
			fmt.Printf("  cove ctl -socket %s screenshot -o screen.jpg\n", sock)
			fmt.Printf("  TOKEN=$(cat %s)\n", GetControlTokenPathForVM(target.Directory))
			fmt.Printf("  echo '{\"type\":\"screenshot\",\"auth_token\":\"'$TOKEN'\"}' | nc -U %s\n", sock)
		}
	}
	if runHTTPAddr != "" {
		name := target.elevationLabel()
		ln, err := controlServer.StartHTTP(runHTTPAddr, name)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: start http: %v\n", err)
		} else {
			fmt.Fprintf(os.Stderr, "cove HTTP API listening at http://%s\n", ln.Addr())
		}
	}
	if launchOrder != "window-first" {
		startRuntimeFeatureServices(runtimeFeatures, vm, queue)
	}
	startControlRuntimeInfrastructure(controlServer)
	if err := startConfiguredPortForwards(controlServer); err != nil {
		return err
	}

	if !rc.RecoveryMode && rc.OS != vmrun.GuestWindows {
		go checkAgentAvailability(newControlServerAgentAvailabilityTarget(controlServer, target.Name))
	}

	// Create and attach toolbar
	vmToolbar := NewVMToolbar(window, vmView, vm, queue, controlServer, target.Directory, rc, hc)
	guiController := newAttachedGUIController(app, target, vm, queue, controlServer, window, vmView, vmToolbar, frameAutosaveName, rc, hc)
	controlServer.SetGUIController(guiController)

	// Setup main menu bar
	setupMainMenu(vmToolbar.delegateID)

	// Auto-mount tagged volumes in guest if requested.
	if autoMountVolumes {
		ctx, cancelAutoMount := context.WithCancel(context.Background())
		defer cancelAutoMount()
		go autoMountTaggedVolumes(ctx, controlServer, getEffectiveVolumes())
	}

	var runErrMu sync.Mutex
	var runErr error
	setRunErr := func(err error) {
		if err == nil {
			return
		}
		runErrMu.Lock()
		if runErr == nil {
			runErr = err
		}
		runErrMu.Unlock()
	}
	getRunErr := func() error {
		runErrMu.Lock()
		defer runErrMu.Unlock()
		return runErr
	}
	var automationStopOnce sync.Once
	handleUnattendedError := func(err error) {
		if err == nil {
			return
		}
		wrapped := fmt.Errorf("unattended setup failed: %w", err)
		if !shouldStopOnAutomationFailureForRun(rc) {
			fmt.Fprintf(os.Stderr, "warning: %v\n", wrapped)
			return
		}
		automationStopOnce.Do(func() {
			setRunErr(wrapped)
			fmt.Fprintf(os.Stderr, "error: %v\n", wrapped)
			fmt.Fprintln(os.Stderr, "Stopping VM without suspend so the next run can cold boot cleanly.")
			hardStopVM(vm, queue)
		})
	}

	var automationDone <-chan struct{}
	startAutomation := func(run func()) {
		done := make(chan struct{})
		automationDone = done
		go func() {
			defer close(done)
			run()
		}()
	}
	if rc.Unattended {
		startAutomation(func() {
			handleUnattendedError(runUnattendedSetup(controlServer, rc))
		})
	} else if rc.ProvisionUser != "" && shouldRunGUIAutomationForRun(target, rc) {
		startAutomation(func() { runProvisioningAutomation(controlServer, rc) })
	} else if creds := resolveLoginScreenWatchdogCredentialsForRun(rc, target); creds.Valid() &&
		loginScreenWatchdogWanted(rc, hc.VMDir, canSaveRestore) {
		// Disk inject already provisioned the user, but kcpassword auto-login
		// can still fail in headed boots. Watch for a login screen in the
		// background; if one appears, type the cached password.
		startAutomation(func() { runLoginScreenWatchdog(controlServer, creds) })
	}

	// Shared state for background → main thread communication.
	// Background goroutine writes state changes; the timer reads them on
	// the main thread. This avoids dispatching blocks to the main queue,
	// which can cause purego callback GC issues in long-running scenarios.
	type vmStateUpdate struct {
		mu            sync.Mutex
		newState      vz.VZVirtualMachineState
		changed       bool
		terminate     bool
		signalCleanup bool // set by signal handler to prevent state monitor from triggering app.Stop
	}
	var stateUpdate vmStateUpdate
	stateUpdate.newState = -1
	var startResult <-chan error
	if launchOrder == "window-first" {
		ch := make(chan error, 1)
		startResult = ch
		go func() {
			ch <- startConfiguredVM(vm, queue, false, metrics, rc, hc)
		}()
	}

	// Monitor VM state in background
	monitorDone := make(chan struct{})
	go func() {
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		var lastState vz.VZVirtualMachineState = -1
		for {
			select {
			case <-monitorDone:
				return
			case <-ticker.C:
			}
			state := vz.VZVirtualMachineState(vm.State())
			if state != lastState {
				if verbose {
					fmt.Printf("VM state transition: %s -> %s\n", vmStateName(lastState), vmStateName(state))
				}
				lastState = state
				noteVMRuntimeState(target.Directory, vmstate.Label(state))
				stateUpdate.mu.Lock()
				stateUpdate.newState = state
				stateUpdate.changed = true
				stateUpdate.mu.Unlock()
			}
			if state == vz.VZVirtualMachineStateStopped || state == vz.VZVirtualMachineStateError {
				if vmBootTransitionInProgress() {
					// A restart or recovery boot is stopping the VM on
					// purpose; it will start it again.
					continue
				}
				stateUpdate.mu.Lock()
				if stateUpdate.signalCleanup {
					// Signal handler is managing the exit; don't trigger app.Stop
					// which would cause runVMWithGUI to return and main() to
					// fall through to handleDefaultAction.
					stateUpdate.mu.Unlock()
					return
				}
				fmt.Println("VM stopped")
				stateUpdate.terminate = true
				stateUpdate.changed = true
				stateUpdate.mu.Unlock()
				return
			}
		}
	}()

	// Setup cleanup on window close / app quit — suspend if possible
	var statusItem *VMStatusItemController
	var appLoopStop atomic.Bool
	var (
		cleanupOnce          sync.Once
		cleanupDone          atomic.Bool
		forceStop            atomic.Bool
		terminating          atomic.Bool
		shouldTerminateReply atomic.Bool
		alertSheetActive     atomic.Bool
	)
	cleanup := func() {
		defer cleanupDone.Store(true)
		close(monitorDone)
		stopControlRuntimeInfrastructure(controlServer)
		if !forceStop.Load() && canSuspendVM(vm, queue) {
			fmt.Println("\nSuspending VM...")
			if err := suspendVM(vm, queue, rc, hc); err != nil {
				fmt.Printf("Suspend failed: %v, stopping VM...\n", err)
				hardStopVM(vm, queue)
			} else {
				fmt.Println("VM suspended (will resume on next launch)")
			}
		} else {
			if forceStop.Load() {
				discardSuspendStateForVM(hc.VMDir)
			}
			state, _ := currentVMState(vm, queue)
			if state == vz.VZVirtualMachineStateRunning || state == vz.VZVirtualMachineStatePaused {
				if mode := currentBootSessionMode(); mode != bootSessionModeNormal {
					fmt.Printf("\nStopping VM without suspend (%s mode)...\n", bootSessionModeString(mode))
				} else {
					fmt.Println("\nStopping VM...")
				}
				noteVMRuntimeState(target.Directory, "stopping")
				hardStopVM(vm, queue)
			}
		}
		closeSerialOutputFile()
		noteVMRuntimeState(target.Directory, "stopped")
	}
	doCleanup := func() { cleanupOnce.Do(cleanup) }
	quitRuntime := func() {
		appLoopStop.Store(true)
		stateUpdate.mu.Lock()
		stateUpdate.signalCleanup = true
		stateUpdate.mu.Unlock()
		saveWindowDisplayPlacement(window, frameAutosaveName)
		window.SaveFrameUsingName(frameAutosaveName)
		doCleanup()
		postDummyEvent(app)
	}
	statusItem = NewVMStatusItemController(app, vm, queue, controlServer, window, guiController, vmToolbar, quitRuntime, rc, hc)

	var closeController *windowCloseController
	closeController = &windowCloseController{
		vmState: func() (vz.VZVirtualMachineState, error) {
			return currentVMState(vm, queue)
		},
		canSuspend: func() bool {
			return canSuspendVM(vm, queue)
		},
		showAlert: func(canSuspend bool, onChoice func(windowCloseAction)) {
			if alertSheetActive.Swap(true) {
				return
			}
			alert := newWindowCloseAlert(canSuspend)
			alert.BeginSheetModalForWindowCompletionHandler(window, func(response appkit.NSModalResponse) {
				alertSheetActive.Store(false)
				onChoice(windowCloseActionForResponse(response, canSuspend))
			})
		},
		hideWindow: func() {
			if guiController != nil {
				_ = guiController.hideOnMain()
			} else {
				window.OrderOut(nil)
			}
		},
		closeWindow: func() {
			window.Close()
		},
		terminateApp: func() {
			app.Terminate(nil)
		},
		doCleanup:   doCleanup,
		quitRuntime: quitRuntime,
		cleanupDone: cleanupDone.Load,
		terminating: terminating.Load,
		setTerminating: func() {
			terminating.Store(true)
		},
		setForceStop: func() {
			forceStop.Store(true)
		},
		shutDown: func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			return gracefulWindowShutdown(ctx, func() error {
				if a, err := controlServer.getAgent(); err == nil {
					requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
					// Older agents require Force to select shutdown -h; this still asks the guest OS to halt.
					err := a.Shutdown(requestCtx, true)
					cancel()
					if err == nil {
						return nil
					}
				}
				result := make(chan error, 1)
				DispatchAsyncQueue(queue, func() {
					ok, err := vm.RequestStopWithError()
					if err == nil && !ok {
						err = errors.New("guest declined shutdown; resume a paused VM and retry")
					}
					result <- err
				})
				select {
				case err := <-result:
					return err
				case <-ctx.Done():
					return ctx.Err()
				}
			}, func() (vz.VZVirtualMachineState, error) { return currentVMState(vm, queue) })
		},
		clearTerminating: func() { terminating.Store(false) },
		shutdownFailed: func(err error) {
			alert := appkit.NewNSAlert()
			alert.SetMessageText("The virtual machine did not shut down.")
			alert.SetInformativeText(fmt.Sprintf("%v. Force Stop may lose unsaved work.", err))
			alert.AddButtonWithTitle("Keep Running")
			alert.AddButtonWithTitle("Force Stop")
			alert.BeginSheetModalForWindowCompletionHandler(window, func(response appkit.NSModalResponse) {
				if response == appkit.AlertSecondButtonReturn {
					closeController.HandleChoice(windowCloseForceStop)
				}
			})
		},
		replyTerminate: func() {
			if shouldTerminateReply.Load() {
				app.ReplyToApplicationShouldTerminate(false)
			}
		},
	}

	windowDelegate := appkit.NewNSWindowDelegate(appkit.NSWindowDelegateConfig{
		ShouldClose: func(_ appkit.NSWindow) bool {
			return closeController.ShouldClose()
		},
	})
	window.SetDelegate(windowDelegate)

	termCoordinator := &appTerminationCoordinator{
		cleanupDone:          &cleanupDone,
		terminating:          &terminating,
		shouldTerminateReply: &shouldTerminateReply,
		beforeCleanup: func() {
			stateUpdate.mu.Lock()
			stateUpdate.signalCleanup = true
			stateUpdate.mu.Unlock()
			saveWindowDisplayPlacement(window, frameAutosaveName)
			window.SaveFrameUsingName(frameAutosaveName)
		},
		doCleanup: doCleanup,
		replyTerminate: func() {
			app.ReplyToApplicationShouldTerminate(false)
		},
		stopLoop: func() {
			appLoopStop.Store(true)
			postDummyEvent(app)
		},
	}

	delegate := appkit.NewNSApplicationDelegate(appkit.NSApplicationDelegateConfig{
		ShouldTerminate: func(_ appkit.NSApplication) appkit.NSApplicationTerminateReply {
			return termCoordinator.ShouldTerminate()
		},
	})
	app.SetDelegate(delegate)
	setupSignalHandler(func() {
		stateUpdate.mu.Lock()
		stateUpdate.signalCleanup = true
		stateUpdate.mu.Unlock()
		doCleanup()
		appLoopStop.Store(true)
		postDummyEvent(app)
	})

	// A long-lived NSApplication.Run() traps on macOS 26 for this bare-binary
	// path, so keep the app responsive with the shared AppKit event pump.
	var overlayFadeStep int = -1 // -1 means not fading
	var pauseOverlay appkit.NSView
	var pauseOverlayLabelText string // label currently rendered by pauseOverlay
	var pauseFadeStep int = -1       // -1 means not fading; >0 means fading in; used for fade-out too
	var healthPollCounter int        // poll agent health every ~1s (30 frames)
	var lastHealthSubtitle string    // avoid redundant SetSubtitle calls
	// holdFrames bounds how long the boot overlay may stay held when the agent
	// never reports connected (e.g. agent not installed, or a stalled first
	// boot). Without this, a held overlay would linger forever. First-boot
	// provisioning (account creation + one auto-login reboot) completes well
	// inside this window; a healthy agent releases the hold far sooner via
	// bootOverlayReadyToFade. ~30 Hz * 180s.
	const maxBootOverlayHoldFrames = 30 * 180
	var bootOverlayHoldFrames int
	// Boot overlay fade gate inputs (see shouldFadeBootOverlay).
	var (
		bootOverlayAgentReady       bool // guest agent checked in
		bootOverlayGuestPainted     bool // guest framebuffer showed content
		bootOverlayPaintProbeWorks  bool // framebuffer sampling is usable here
		bootOverlayPaintPollCounter int  // sample the framebuffer ~1x/sec
	)

	removePauseOverlay := func() {
		if pauseOverlay.ID == 0 {
			return
		}
		objc.Send[objc.ID](pauseOverlay.ID, objc.Sel("removeFromSuperview"))
		pauseOverlay = appkit.NSView{}
		pauseOverlayLabelText = ""
		pauseFadeStep = -1
	}

	// Self-rescheduling one-shot timer handles state updates on the main
	// thread at ~30 Hz. Each invocation creates a fresh reflect frame via
	// purego's reflect.MakeFunc that is released when the callback returns.
	// This avoids the SIGTRAP crash caused by a long-lived repeating timer
	// whose persistent reflect.Value.call frame accumulates stale values
	// that GC mistakes for invalid pointers.
	var scheduleTimer func()
	scheduleTimer = func() {
		foundation.GetTimerClass().ScheduledTimerWithTimeIntervalRepeatsBlock(
			0.033, // ~30 Hz
			false, // one-shot: no persistent reflect frame
			func(_ *foundation.NSTimer) {
				if startResult != nil {
					select {
					case err := <-startResult:
						startResult = nil
						if err != nil {
							setRunErr(err)
							guiAlertPresenter(appkit.NSWindow{}, "VM Start Error", err)
							stateUpdate.mu.Lock()
							stateUpdate.terminate = true
							stateUpdate.changed = true
							stateUpdate.mu.Unlock()
						}
					default:
					}
				}

				// Apply pending state updates from background goroutine.
				stateUpdate.mu.Lock()
				if stateUpdate.changed {
					stateUpdate.changed = false
					if stateUpdate.newState >= 0 {
						vmToolbar.UpdateState(stateUpdate.newState)
						statusItem.UpdateState(stateUpdate.newState)
						controlServer.SetWindowTitleState(vmStateName(stateUpdate.newState))
						if stateUpdate.newState == vz.VZVirtualMachineStateRunning {
							startRuntimeFeatureServices(runtimeFeatures, vm, queue)
						}
						// The boot overlay fade is decided per frame below by
						// shouldFadeBootOverlay: reaching Running is necessary but
						// not sufficient, because the guest framebuffer is still
						// black for a long while after that on a cold boot.
					}
					if stateUpdate.terminate {
						// The guest stopped on its own; discard the state and the
						// fingerprint that describes it. Stopping is not evidence
						// that the VM became unprovisioned, so the inject-succeeded
						// marker is left alone.
						discardSuspendStateForVM(hc.VMDir)
						appLoopStop.Store(true)
						stateUpdate.mu.Unlock()
						removePauseOverlay()
						return // don't reschedule — app is stopping
					}
				}
				latestState := stateUpdate.newState
				stateUpdate.mu.Unlock()

				// Reconcile the pause overlay against the latest observed VM state
				// every frame rather than only on observed transitions. A
				// transition-driven overlay latches on screen whenever the edge that
				// would remove it is missed — the 500ms state poller can coalesce
				// Restoring -> Running into a single sample, or the update can be
				// dropped — leaving "Restoring..." painted over a live desktop
				// forever. Reconciling against the level is self-correcting.
				wantLabel, wantOverlay := pauseOverlayLabel(latestState)
				switch {
				case !wantOverlay:
					removePauseOverlay()
				case pauseOverlay.ID == 0:
					pauseOverlay = createPauseOverlay(currentVMViewSize(vmView, contentRect.Size), latestState)
					pauseOverlayLabelText = wantLabel
					objc.Send[objc.ID](pauseOverlay.ID, objc.Sel("setAlphaValue:"), 0.0)
					pauseFadeStep = 0 // start fade-in
					vmViewAsNSView(vmView).AddSubview(&pauseOverlay)
				case wantLabel != pauseOverlayLabelText:
					// Same overlay, new label: swap the view in place and keep the
					// current opacity so the text changes without a flash.
					alpha := 1.0
					if pauseFadeStep >= 0 && pauseFadeStep < pauseFadeFrames {
						alpha = float64(pauseFadeStep) / float64(pauseFadeFrames)
					}
					objc.Send[objc.ID](pauseOverlay.ID, objc.Sel("removeFromSuperview"))
					pauseOverlay = createPauseOverlay(currentVMViewSize(vmView, contentRect.Size), latestState)
					pauseOverlayLabelText = wantLabel
					objc.Send[objc.ID](pauseOverlay.ID, objc.Sel("setAlphaValue:"), alpha)
					vmViewAsNSView(vmView).AddSubview(&pauseOverlay)
				}

				if title := controlServer.WindowTitle(); title != "" && title != lastWindowTitle {
					lastWindowTitle = title
					window.SetTitle(title)
				}

				select {
				case <-automationDone:
					automationDone = nil
					if holdBootOverlay && bootOverlay.ID != 0 && overlayFadeStep == -1 {
						holdBootOverlay = false
						overlayFadeStep = 15
					}
				default:
				}

				// Animate boot overlay fade-out.
				if overlayFadeStep >= 0 && bootOverlay.ID != 0 {
					alpha := float64(overlayFadeStep) / float64(bootOverlayFadeFrames)
					objc.Send[objc.ID](bootOverlay.ID, objc.Sel("setAlphaValue:"), alpha)
					overlayFadeStep--
					if overlayFadeStep < 0 {
						objc.Send[objc.ID](bootOverlay.ID, objc.Sel("removeFromSuperview"))
					}
				}

				// Animate pause overlay fade-in.
				if pauseFadeStep >= 0 && pauseOverlay.ID != 0 {
					if pauseFadeStep < pauseFadeFrames {
						pauseFadeStep++
						alpha := float64(pauseFadeStep) / float64(pauseFadeFrames)
						objc.Send[objc.ID](pauseOverlay.ID, objc.Sel("setAlphaValue:"), alpha)
					}
				}

				// Poll agent health ~1x/sec and update window subtitle.
				healthPollCounter++
				if healthPollCounter >= 30 {
					healthPollCounter = 0
					subtitle := controlServer.AgentHealthSummary()
					if subtitle != lastHealthSubtitle {
						lastHealthSubtitle = subtitle
						window.SetSubtitle(subtitle)
					}
					if holdBootOverlay && bootOverlay.ID != 0 && overlayFadeStep == -1 && bootOverlayReadyToFade(subtitle) {
						holdBootOverlay = false
						bootOverlayAgentReady = true
						// Record a completed first boot so later launches of this VM
						// don't hold the overlay again. Only a fade that means the
						// account exists counts: the hold also releases when the
						// daemon reports in before provisioning has created it.
						if bootOverlayFirstBootComplete(subtitle) {
							markFirstBootOverlayShownForVM(target)
						}
					}
				}

				// Decide the boot overlay fade against the level, not against a
				// single state transition. Reaching Running only means the
				// virtualization started; the guest framebuffer stays black well
				// past that on a cold boot, so also require an actually painted
				// guest frame. Bounded by maxBootOverlayHoldFrames: a guest that
				// never paints (or an agent that never connects) still gets the
				// screen back rather than being stuck behind a dark overlay.
				if bootOverlay.ID != 0 && overlayFadeStep == -1 {
					bootOverlayHoldFrames++
					// Sample the guest framebuffer ~1x/sec until it shows content.
					if latestState == vz.VZVirtualMachineStateRunning && !bootOverlayGuestPainted {
						bootOverlayPaintPollCounter++
						if bootOverlayPaintPollCounter >= 30 {
							bootOverlayPaintPollCounter = 0
							painted, ok := probeGuestPainted(controlServer)
							bootOverlayPaintProbeWorks = ok
							if painted {
								bootOverlayGuestPainted = true
							}
						}
					}
					if shouldFadeBootOverlay(bootOverlayFadeInput{
						vmRunning:        latestState == vz.VZVirtualMachineStateRunning,
						holdForFirstBoot: holdBootOverlay,
						agentReady:       bootOverlayAgentReady,
						paintProbeWorks:  bootOverlayPaintProbeWorks,
						guestPainted:     bootOverlayGuestPainted,
						heldFrames:       bootOverlayHoldFrames,
						maxHoldFrames:    maxBootOverlayHoldFrames,
					}) {
						holdBootOverlay = false
						overlayFadeStep = bootOverlayFadeFrames
					}
				}

				// Reschedule for next frame.
				scheduleTimer()
			},
		)
	}
	scheduleTimer()

	runAppEventLoopUntil(app, appLoopStop.Load)
	stopControlRuntimeInfrastructure(controlServer)
	if statusItem != nil {
		statusItem.Shutdown()
	}

	return getRunErr()
}

// transformToForegroundApp tells the window server that this process is a
// foreground GUI application so it receives window events and appears in
// Cmd+Tab.
//
// Uses NSApplication.setActivationPolicy(.regular) followed by
// NSRunningApplication.current.activate(options:). The previous
// implementation used the deprecated Carbon TransformProcessType API
// which causes a SIGTRAP on macOS 26.
func transformToForegroundApp() {
	app := getSharedApp()
	app.SetActivationPolicy(appkit.NSApplicationActivationPolicyRegular)

	// NSRunningApplication.currentApplication.activate(options:)
	runningAppCls := objc.GetClass("NSRunningApplication")
	if runningAppCls == 0 {
		return
	}
	currentApp := objc.Send[objc.ID](objc.ID(runningAppCls), objc.Sel("currentApplication"))
	if currentApp == 0 {
		return
	}
	// NSApplicationActivateIgnoringOtherApps = 1 << 1 = 2
	objc.Send[bool](currentApp, objc.Sel("activateWithOptions:"), uintptr(2))
}

// shouldRunGUIAutomation reports whether GUI provisioning automation should
// run based on the selected -provision-strategy.
//
// When running a VM (not installing), the "disk" strategy is not applicable
// because disk provisioning requires pre-boot disk manipulation. In this case,
// we auto-upgrade to GUI automation so that -provision-user works as expected
// without requiring -provision-strategy gui.
func shouldRunGUIAutomationForRun(target vmSelection, rc vmrun.RunConfig) bool {
	switch rc.ProvisionStrategy {
	case "gui":
		return true
	case "auto":
		return !didInjectSucceedForVM(target)
	case "disk":
		// During "run", disk provisioning is not applicable — auto-upgrade to GUI.
		if !rc.InstallVM {
			if verbose {
				fmt.Println("[provision] auto-upgrading strategy from disk to gui (disk only applies during install)")
			}
			return true
		}
		return false
	default:
		return false
	}
}

func bootOverlayMessageForRun(rc vmrun.RunConfig, target vmSelection) (title, subtitle string, hold bool) {
	if currentBootSessionMode() != bootSessionModeNormal {
		return "Booting...", "", false
	}
	if rc.Unattended {
		return "Preparing macOS", "Running first-boot automation.", true
	}
	if rc.ProvisionUser != "" && shouldRunGUIAutomationForRun(target, rc) {
		return "Preparing macOS", "Completing user setup.", true
	}
	if creds := resolveLoginScreenWatchdogCredentialsForRun(rc, target); creds.Valid() {
		return "Preparing macOS", "Waiting for macOS to start and sign in.", true
	}
	// A VM provisioned via the injected LaunchDaemon (the default `cove up` /
	// `inject` path) self-creates the user and reboots once on first boot. That
	// whole window — agent start, account creation, the auto-login reboot — has no
	// useful guest UI, so hold the overlay across it instead of fading to a blank
	// screen the instant the VM reaches Running. The hold self-releases as soon as
	// the guest agent connects (see bootOverlayReadyToFade), so on an
	// already-set-up VM it only lingers for the few seconds until the agent reports
	// in; a hard timeout in the run loop guards the case where no agent ever
	// connects. The agent is injected by default, so a provisioned VM will connect.
	// Skip the hold when this run resumes a saved suspend state: the guest is
	// already past first boot (usually sitting at the desktop), so holding a
	// dark "Preparing macOS" overlay over a live session is just wrong. Skip it
	// too once a first boot has already been covered, tracked by its own marker
	// rather than by consuming the inject-succeeded marker — that one records
	// that the VM is provisioned and is read by `up`, `inject`, the GUI
	// automation strategy and the login watchdog.
	if didInjectSucceedForVM(target) && !runWillResumeFromSuspend(rc, target) && !didShowFirstBootOverlayForVM(target) {
		return "Preparing macOS", "Creating your account and signing in...", true
	}
	if !runWillResumeFromSuspend(rc, target) {
		// A cold boot shows nothing at all for a long time — the guest
		// framebuffer stays black well past the point where the VM reports
		// Running. Say so instead of implying something is wrong.
		return "Booting...", "Cold boot: the guest display can stay black for a minute or two.", false
	}
	return "Booting...", "", false
}

// runWillResumeFromSuspend reports whether this run restores the VM from a
// saved suspend state instead of booting it.
func runWillResumeFromSuspend(rc vmrun.RunConfig, target vmSelection) bool {
	if rc.SkipResume || runRequiresColdBootForRun(rc) {
		return false
	}
	return hasSuspendStateForVM(target.Directory)
}

func bootOverlayReadyToFade(agentSummary string) bool {
	if currentBootSessionMode() != bootSessionModeNormal {
		return true
	}
	if strings.HasPrefix(agentSummary, "daemon connected") {
		return true
	}
	switch agentSummary {
	case "Agent: connected", "Agent: connected (no user session)":
		return true
	default:
		return false
	}
}

// bootOverlayFirstBootComplete reports whether agentSummary means first boot
// genuinely finished — the user agent is up, which on the injected-provisioning
// path implies the account was created and logged in.
//
// This is deliberately stricter than bootOverlayReadyToFade, which also releases
// the hold for "no user session" and for a bare daemon connection. Those are
// good enough to stop covering the screen, but they can be reported before the
// injected daemon has created the account, so they must not record first boot as
// done for later launches.
func bootOverlayFirstBootComplete(agentSummary string) bool {
	return agentSummary == "Agent: connected"
}

func currentVMViewSize(vmView vz.VZVirtualMachineView, fallback corefoundation.CGSize) corefoundation.CGSize {
	bounds := vmViewAsNSView(vmView).Bounds().Size
	if bounds.Width > 0 && bounds.Height > 0 {
		return bounds
	}
	return fallback
}

// createBootOverlay creates a dark overlay shown over the VM view while the VM starts up.
func createBootOverlay(size corefoundation.CGSize, title, subtitle string) appkit.NSView {
	return createMessageOverlay(size, title, subtitle, 0.08, 0.88, 22)
}

func createMessageOverlay(size corefoundation.CGSize, title, subtitle string, white, alpha, fontSize float64) appkit.NSView {
	frame := corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 0, Y: 0},
		Size:   size,
	}
	overlay := appkit.NewViewWithFrame(frame)
	objc.Send[objc.ID](overlay.ID, objc.Sel("setWantsLayer:"), true)
	objc.Send[objc.ID](overlay.ID, objc.Sel("setAutoresizingMask:"), uint(2|16))

	backdrop := newHUDVisualEffectView(frame)
	objc.Send[objc.ID](backdrop.ID, objc.Sel("setAutoresizingMask:"), uint(2|16))
	overlay.AddSubview(&backdrop.NSView)

	tintAlpha := alpha
	if tintAlpha <= 0 || tintAlpha > 0.85 {
		tintAlpha = 0.72
	}
	if layer := objc.Send[objc.ID](overlay.ID, objc.Sel("layer")); layer != 0 {
		objc.Send[objc.ID](layer, objc.Sel("setBackgroundColor:"), cgColorDisplayP3(coveColorCanvas.withAlpha(tintAlpha)))
	}

	if title == "" {
		title = "Working..."
	}

	cardWidth := 420.0
	if maxW := size.Width - 48.0; maxW > 180.0 && cardWidth > maxW {
		cardWidth = maxW
	}
	titleHeight := 28.0
	subtitleHeight := 20.0
	spinnerSize := 16.0
	cardHeight := 112.0
	if subtitle != "" {
		cardHeight = 138.0
	}
	cardFrame := corefoundation.CGRect{
		Origin: corefoundation.CGPoint{
			X: (size.Width - cardWidth) / 2,
			Y: (size.Height - cardHeight) / 2,
		},
		Size: corefoundation.CGSize{Width: cardWidth, Height: cardHeight},
	}

	card := appkit.NewViewWithFrame(cardFrame)
	styleDeepHarborCard(card, coveColorSurfaceRaised.withAlpha(0.88), coveColorStrokeSubtle, coveCornerRadiusCard, coveBorderWidthSubtle)
	objc.Send[objc.ID](card.ID, objc.Sel("setAutoresizingMask:"), uint(1|4|8|32))
	overlay.AddSubview(&card)

	spinnerY := cardHeight - 24.0 - spinnerSize
	spinner := newDeepHarborSpinner(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: (cardWidth - spinnerSize) / 2, Y: spinnerY},
		Size:   corefoundation.CGSize{Width: spinnerSize, Height: spinnerSize},
	})
	card.AddSubview(&spinner.NSView)

	titleSize := fontSize
	if titleSize <= 0 || titleSize > 20 {
		titleSize = 18
	}
	fontClass := appkit.GetNSFontClass()
	label := appkit.NewTextFieldLabelWithString(title)
	label.SetFont(fontClass.SystemFontOfSizeWeight(titleSize, 0.2))
	label.SetAlignment(appkit.NSTextAlignmentCenter)
	objc.Send[objc.ID](label.ID, objc.Sel("setTextColor:"), nsColorDisplayP3(coveColorContent.withAlpha(0.96)))
	objc.Send[objc.ID](label.ID, objc.Sel("setBezeled:"), false)
	objc.Send[objc.ID](label.ID, objc.Sel("setDrawsBackground:"), false)
	objc.Send[objc.ID](label.ID, objc.Sel("setEditable:"), false)
	titleY := spinnerY - 12.0 - titleHeight
	label.SetFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 20, Y: titleY},
		Size:   corefoundation.CGSize{Width: cardWidth - 40, Height: titleHeight},
	})
	objc.Send[objc.ID](label.ID, objc.Sel("setTag:"), messageOverlayTitleTag)
	card.AddSubview(&label.NSView)

	if subtitle != "" {
		subtitleLabel := appkit.NewTextFieldLabelWithString(subtitle)
		subtitleLabel.SetFont(fontClass.SystemFontOfSizeWeight(13, 0.0))
		subtitleLabel.SetAlignment(appkit.NSTextAlignmentCenter)
		objc.Send[objc.ID](subtitleLabel.ID, objc.Sel("setTextColor:"), nsColorDisplayP3(coveColorContentSecondary))
		objc.Send[objc.ID](subtitleLabel.ID, objc.Sel("setBezeled:"), false)
		objc.Send[objc.ID](subtitleLabel.ID, objc.Sel("setDrawsBackground:"), false)
		objc.Send[objc.ID](subtitleLabel.ID, objc.Sel("setEditable:"), false)
		subtitleLabel.SetFrame(corefoundation.CGRect{
			Origin: corefoundation.CGPoint{X: 20, Y: titleY - 6.0 - subtitleHeight},
			Size:   corefoundation.CGSize{Width: cardWidth - 40, Height: subtitleHeight},
		})
		objc.Send[objc.ID](subtitleLabel.ID, objc.Sel("setTag:"), messageOverlaySubtitleTag)
		card.AddSubview(&subtitleLabel.NSView)
	}

	addMessageOverlayDismissButton(overlay, size)
	return overlay
}

// messageOverlayTitleTag and messageOverlaySubtitleTag identify the title and
// subtitle labels within an overlay view so they can be retrieved via
// -viewWithTag: (to update text in place, or to start a subtitle pulse) without
// threading the labels out of createMessageOverlay.
const (
	messageOverlayTitleTag    = 0x7C0E4
	messageOverlaySubtitleTag = 0x7C0E5
)

// updateMessageOverlayText sets the overlay's title and subtitle text in place,
// reusing the existing labels instead of rebuilding the overlay. This keeps any
// running subtitle pulse (see pulseMessageOverlaySubtitle) uninterrupted, so a
// frequently-updated overlay (install progress, which ticks every percent) pulses
// smoothly rather than restarting the animation on each update. A label is left
// untouched if it does not exist (e.g. the overlay was created without a subtitle).
func updateMessageOverlayText(overlay appkit.NSView, title, subtitle string) {
	if overlay.ID == 0 {
		return
	}
	if title != "" {
		if label := objc.Send[objc.ID](overlay.ID, objc.Sel("viewWithTag:"), messageOverlayTitleTag); label != 0 {
			objc.Send[objc.ID](label, objc.Sel("setStringValue:"), objc.String(title))
		}
	}
	if subtitle != "" {
		if label := objc.Send[objc.ID](overlay.ID, objc.Sel("viewWithTag:"), messageOverlaySubtitleTag); label != 0 {
			objc.Send[objc.ID](label, objc.Sel("setStringValue:"), objc.String(subtitle))
		}
	}
}

// pulseMessageOverlaySubtitle starts a gentle, indefinitely-repeating opacity
// pulse on the overlay's subtitle label, signalling that a long wait (install or
// first-boot provisioning) is making progress rather than frozen. It is a no-op
// if the overlay has no subtitle. The animation runs on the render server, so it
// costs no per-frame Go work and is unaffected by main-thread load. Removing the
// subtitle from its superview (overlay teardown) cancels it automatically.
func pulseMessageOverlaySubtitle(overlay appkit.NSView) {
	if overlay.ID == 0 {
		return
	}
	subtitle := objc.Send[objc.ID](overlay.ID, objc.Sel("viewWithTag:"), messageOverlaySubtitleTag)
	if subtitle == 0 {
		return
	}
	objc.Send[objc.ID](subtitle, objc.Sel("setWantsLayer:"), true)
	layer := objc.Send[objc.ID](subtitle, objc.Sel("layer"))
	if layer == 0 {
		return
	}
	anim := objc.Send[objc.ID](
		objc.ID(objc.GetClass("CABasicAnimation")),
		objc.Sel("animationWithKeyPath:"),
		objc.String("opacity"),
	)
	if anim == 0 {
		return
	}
	// Gentle range and a slow ~2.2s breath (1.1s each way) so it reads as a calm
	// "alive" pulse, not a blink. The 0.55 floor keeps the text legible at the dim
	// end rather than nearly vanishing.
	fromValue := objc.Send[objc.ID](objc.ID(objc.GetClass("NSNumber")), objc.Sel("numberWithDouble:"), 0.55)
	toValue := objc.Send[objc.ID](objc.ID(objc.GetClass("NSNumber")), objc.Sel("numberWithDouble:"), 1.0)
	objc.Send[objc.ID](anim, objc.Sel("setFromValue:"), fromValue)
	objc.Send[objc.ID](anim, objc.Sel("setToValue:"), toValue)
	objc.Send[objc.ID](anim, objc.Sel("setDuration:"), 1.1)
	objc.Send[objc.ID](anim, objc.Sel("setAutoreverses:"), true)
	// HUGE_VALF — repeat forever; the animation dies with the layer.
	objc.Send[objc.ID](anim, objc.Sel("setRepeatCount:"), float32(3.4028235e38))
	// Ease in/out so the pulse breathes rather than blinks.
	timing := objc.Send[objc.ID](
		objc.ID(objc.GetClass("CAMediaTimingFunction")),
		objc.Sel("functionWithName:"),
		objc.String("easeInEaseOut"),
	)
	if timing != 0 {
		objc.Send[objc.ID](anim, objc.Sel("setTimingFunction:"), timing)
	}
	objc.Send[objc.ID](layer, objc.Sel("addAnimation:forKey:"), anim, objc.String("covePulse"))
}

var (
	messageOverlayDismissOnce     sync.Once
	messageOverlayDismissDelegate objc.ID
)

func messageOverlayDismissTarget() objc.ID {
	messageOverlayDismissOnce.Do(func() {
		cls, err := objc.RegisterClass(
			"CoveMessageOverlayDismissDelegate",
			objc.GetClass("NSObject"),
			nil, nil,
			[]objc.MethodDef{
				{Cmd: objc.RegisterName("dismissMessageOverlay:"), Fn: dismissMessageOverlay},
			},
		)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: could not register message overlay dismiss delegate: %v\n", err)
			return
		}
		messageOverlayDismissDelegate = objc.Send[objc.ID](objc.ID(cls), objc.Sel("alloc"))
		messageOverlayDismissDelegate = objc.Send[objc.ID](messageOverlayDismissDelegate, objc.Sel("init"))
	})
	if messageOverlayDismissDelegate == 0 {
		return 0
	}
	return messageOverlayDismissDelegate
}

func dismissMessageOverlay(_ objc.ID, _ objc.SEL, sender objc.ID) {
	overlay := objc.Send[objc.ID](sender, objc.Sel("superview"))
	if overlay == 0 {
		return
	}
	objc.Send[struct{}](overlay, objc.Sel("removeFromSuperview"))
}

func addMessageOverlayDismissButton(overlay appkit.NSView, size corefoundation.CGSize) {
	target := messageOverlayDismissTarget()
	if target == 0 {
		return
	}
	buttonSize := 22.0
	margin := 14.0
	button := appkit.NewButtonWithTitleTargetAction("x", objectivec.ObjectFromID(target), objc.Sel("dismissMessageOverlay:"))
	button.SetFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: size.Width - buttonSize - margin, Y: size.Height - buttonSize - margin},
		Size:   corefoundation.CGSize{Width: buttonSize, Height: buttonSize},
	})
	button.SetFont(appkit.GetNSFontClass().SystemFontOfSizeWeight(13, -0.2))
	objc.Send[objc.ID](button.ID, objc.Sel("setBordered:"), true)
	objc.Send[objc.ID](button.ID, objc.Sel("setBezelStyle:"), int(1))
	objc.Send[objc.ID](button.ID, objc.Sel("setShowsBorderOnlyWhileMouseInside:"), true)
	objc.Send[objc.ID](button.ID, objc.Sel("setToolTip:"), objc.String("Dismiss overlay"))
	objc.Send[objc.ID](button.ID, objc.Sel("setAlphaValue:"), 0.55)
	objc.Send[objc.ID](button.ID, objc.Sel("setAutoresizingMask:"), uint(1|4))
	overlay.AddSubview(&button.NSView)
}

// pauseFadeFrames is the pause overlay fade-in length, ~0.33s at 30 Hz.
const pauseFadeFrames = 10

// pauseOverlayLabel reports the text the pause overlay should show for state,
// and whether the overlay belongs on screen at all. It is the single source of
// truth for the overlay: any state that is not paused-like yields ("", false),
// so a caller reconciling against it can never leave a stale overlay behind.
func pauseOverlayLabel(state vz.VZVirtualMachineState) (string, bool) {
	switch state {
	case vz.VZVirtualMachineStatePaused:
		return "Paused", true
	case vz.VZVirtualMachineStateSaving:
		return "Saving...", true
	case vz.VZVirtualMachineStateRestoring:
		return "Restoring...", true
	}
	return "", false
}

func createPauseOverlay(size corefoundation.CGSize, state vz.VZVirtualMachineState) appkit.NSView {
	frame := corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 0, Y: 0},
		Size:   size,
	}
	overlay := appkit.NewViewWithFrame(frame)
	objc.Send[objc.ID](overlay.ID, objc.Sel("setWantsLayer:"), true)
	objc.Send[objc.ID](overlay.ID, objc.Sel("setAutoresizingMask:"), 2|16)

	backdrop := newHUDVisualEffectView(frame)
	objc.Send[objc.ID](backdrop.ID, objc.Sel("setAutoresizingMask:"), uint(2|16))
	objc.Send[objc.ID](backdrop.ID, objc.Sel("setAlphaValue:"), 0.72)
	overlay.AddSubview(&backdrop.NSView)

	if layer := objc.Send[objc.ID](overlay.ID, objc.Sel("layer")); layer != 0 {
		objc.Send[objc.ID](layer, objc.Sel("setBackgroundColor:"), cgColorDisplayP3(coveColorCanvas.withAlpha(0.45)))
	}

	text, ok := pauseOverlayLabel(state)
	if !ok {
		text = "Paused"
	}

	cardWidth := 220.0
	cardHeight := 64.0
	card := appkit.NewViewWithFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{
			X: (size.Width - cardWidth) / 2,
			Y: (size.Height - cardHeight) / 2,
		},
		Size: corefoundation.CGSize{Width: cardWidth, Height: cardHeight},
	})
	styleDeepHarborCard(card, coveColorSurfaceRaised.withAlpha(0.88), coveColorStrokeSubtle, coveCornerRadiusCard, coveBorderWidthSubtle)
	objc.Send[objc.ID](card.ID, objc.Sel("setAutoresizingMask:"), uint(1|4|8|32))
	overlay.AddSubview(&card)

	label := appkit.NewTextFieldLabelWithString(text)
	fontClass := appkit.GetNSFontClass()
	label.SetFont(fontClass.SystemFontOfSizeWeight(20, 0.25))
	label.SetAlignment(appkit.NSTextAlignmentCenter)
	objc.Send[objc.ID](label.ID, objc.Sel("setTextColor:"), nsColorDisplayP3(coveColorContent.withAlpha(0.95)))
	objc.Send[objc.ID](label.ID, objc.Sel("setBezeled:"), false)
	objc.Send[objc.ID](label.ID, objc.Sel("setDrawsBackground:"), false)
	objc.Send[objc.ID](label.ID, objc.Sel("setEditable:"), false)
	label.SetFrame(corefoundation.CGRect{
		Origin: corefoundation.CGPoint{X: 16, Y: (cardHeight - 28) / 2},
		Size:   corefoundation.CGSize{Width: cardWidth - 32, Height: 28},
	})
	card.AddSubview(&label.NSView)
	return overlay
}
