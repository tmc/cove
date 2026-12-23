package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmquota"
	"github.com/tmc/cove/internal/vmrun"
)

// Hardened runs boot a throwaway clone of a stopped VM for untrusted
// workloads: no network device, no host shares, no autologin
// credentials, no suspend resume, and no host listeners. The vsock
// device stays so the host can drive the guest agent.
var (
	hardenedRun      bool
	fromDiskSnapshot string
)

// hardenedInput is the subset of run flags that a hardened run checks.
type hardenedInput struct {
	Guest            vmrun.GuestOS
	SandboxLevel     string
	HostContainment  bool
	Network          string
	NetworkExplicit  bool
	Volumes          int
	ShareDir         string
	WindowsShareDir  string
	Disk             string
	ISO              string
	Kernel           string
	Initrd           string
	USBDevices       int
	BlockDevices     int
	PortForwards     int
	Proxy            string
	HTTP             string
	VNC              bool
	GDB              bool
	Clipboard        bool
	ProvisionUser    string
	ForkFrom         string
	FromDiskSnapshot string
	Serial           string // -serial value
	SerialExplicit   bool
	Rosetta          bool // explicit -rosetta
	Pprof            string
	IPSW             string // install media: a hardened run boots an installed clone
	ForceInstall     bool
	ForceDFU         bool
}

// hardenedPlan is the run configuration a hardened run forces.
type hardenedPlan struct {
	SandboxLevel     SandboxLevel
	Network          string
	Disposable       bool
	RollbackSnapshot string
	SkipResume       bool
	Serial           string
}

// planHardenedRun validates in against the hardened-run rules and
// returns the settings to apply. It is pure so it can be table-tested
// and is idempotent: feeding a plan's own output back in succeeds.
func planHardenedRun(in hardenedInput) (hardenedPlan, error) {
	if err := checkHardenedGuest(in.Guest); err != nil {
		return hardenedPlan{}, err
	}
	level, err := ParseSandboxLevel(in.SandboxLevel)
	if err != nil {
		return hardenedPlan{}, err
	}
	// A hardened run promises cove exec, which needs vsock. Only
	// minimal keeps vsock, so every other explicit level is a conflict,
	// never silently overridden.
	switch {
	case in.HostContainment && level != SandboxLevelUnset && level != SandboxLevelHostContainment:
		return hardenedPlan{}, fmt.Errorf("-host-containment conflicts with -sandbox-level %s", level)
	case in.HostContainment || level == SandboxLevelHostContainment:
		return hardenedPlan{}, errors.New("-hardened keeps vsock for cove exec; -host-containment removes it")
	case level == SandboxLevelStrict:
		return hardenedPlan{}, errors.New("-hardened keeps vsock for cove exec; -sandbox-level strict removes it")
	case level == SandboxLevelUnset && strings.TrimSpace(in.SandboxLevel) != "":
		return hardenedPlan{}, fmt.Errorf("-hardened does not allow -sandbox-level %s", strings.TrimSpace(in.SandboxLevel))
	case level == SandboxLevelUnset:
		level = SandboxLevelMinimal
	}

	var rejected []string
	reject := func(cond bool, flag string) {
		if cond {
			rejected = append(rejected, flag)
		}
	}
	network := strings.ToLower(strings.TrimSpace(in.Network))
	reject(in.NetworkExplicit && network != "" && network != "none", "-network "+network)
	reject(in.Volumes > 0, "-vol")
	reject(strings.TrimSpace(in.ShareDir) != "", "-share-dir")
	reject(in.WindowsShareDir != "", "-windows-shared-dir")
	reject(in.Disk != "", "-disk")
	reject(in.ISO != "", "-iso")
	reject(in.Kernel != "", "-kernel")
	reject(in.Initrd != "", "-initrd")
	reject(in.USBDevices > 0, "-usb")
	reject(in.BlockDevices > 0, "-block")
	reject(in.PortForwards > 0, "-port-forward")
	reject(strings.TrimSpace(in.Proxy) != "", "-proxy")
	reject(strings.TrimSpace(in.HTTP) != "", "-http")
	reject(in.VNC, "-vnc")
	reject(in.GDB, "-gdb")
	reject(in.Clipboard, "-clipboard")
	reject(strings.TrimSpace(in.ProvisionUser) != "", "-provision-user")
	reject(strings.TrimSpace(in.ForkFrom) != "", "-fork-from")
	serial := vmrun.NormalizeSerial(in.Serial)
	reject(serial != "stdout" && serial != "none", "-serial <path>")
	reject(in.Rosetta, "-rosetta")
	reject(strings.TrimSpace(in.Pprof) != "", "-pprof (or VZMAC_PPROF)")
	reject(strings.TrimSpace(in.IPSW) != "", "-ipsw")
	reject(in.ForceInstall, "-force")
	reject(in.ForceDFU, "-force-dfu")
	if len(rejected) > 0 {
		return hardenedPlan{}, fmt.Errorf("-hardened does not allow %s", strings.Join(rejected, ", "))
	}

	snapshot := strings.TrimSpace(in.FromDiskSnapshot)
	if snapshot != "" {
		if err := validateSnapshotName(snapshot); err != nil {
			return hardenedPlan{}, err
		}
	}
	// The serial console writes guest bytes to the host terminal in
	// raw mode and reads host stdin. Keep it only if asked for.
	if !in.SerialExplicit {
		serial = "none"
	}
	return hardenedPlan{
		SandboxLevel:     level,
		Network:          "none",
		Disposable:       snapshot == "",
		RollbackSnapshot: snapshot,
		SkipResume:       true,
		Serial:           serial,
	}, nil
}

// checkHardenedGuest reports an error unless guest has hardened-run
// support: device plans, boot checks and control admission exist only
// in the macOS and Linux runners.
func checkHardenedGuest(guest vmrun.GuestOS) error {
	switch guest {
	case vmrun.GuestMacOS, vmrun.GuestLinux:
		return nil
	}
	return fmt.Errorf("-hardened supports macOS and Linux guests, not %s", guest)
}

// applyHardenedRun expands -hardened and -from-disk-snapshot into the
// global run flags. It runs before the sandbox policy is applied and
// may run more than once.
func applyHardenedRun() error {
	if !hardenedRun {
		if strings.TrimSpace(fromDiskSnapshot) != "" {
			if err := validateSnapshotName(fromDiskSnapshot); err != nil {
				return err
			}
			if disposableMode {
				return errors.New("-from-disk-snapshot already creates a disposable clone; drop -disposable")
			}
			rollbackSnapshotName = strings.TrimSpace(fromDiskSnapshot)
		}
		return nil
	}
	plan, err := planHardenedRun(hardenedInput{
		Guest:            currentGuestOS(),
		SandboxLevel:     sandboxLevel,
		HostContainment:  hostContainment,
		Network:          networkMode,
		NetworkExplicit:  flagWasSet("network") || flagWasSet("net"),
		Volumes:          len(volumes),
		ShareDir:         shareDir,
		WindowsShareDir:  windowsSharedDirFlag,
		Disk:             diskPath,
		ISO:              isoPath,
		Kernel:           kernelPath,
		Initrd:           initrdPath,
		USBDevices:       len(usbDevices),
		BlockDevices:     len(blockDevices),
		PortForwards:     len(startupPortForwards),
		Proxy:            proxyURL,
		HTTP:             runHTTPAddr,
		VNC:              vncEnabled(),
		GDB:              debugStubEnabled(),
		Clipboard:        enableClipboard && flagWasSet("clipboard"),
		ProvisionUser:    provisionUser,
		ForkFrom:         ephemeralForkParent,
		FromDiskSnapshot: fromDiskSnapshot,
		Serial:           serialOutput,
		SerialExplicit:   flagWasSet("serial"),
		Rosetta:          enableRosetta && flagWasSet("rosetta"),
		Pprof:            pprofRequestedAddr(),
		IPSW:             ipswPath,
		ForceInstall:     forceInstall,
		ForceDFU:         forceDFU,
	})
	if err != nil {
		return err
	}
	sandboxLevel = string(plan.SandboxLevel)
	networkMode = plan.Network
	disposableMode = plan.Disposable
	rollbackSnapshotName = plan.RollbackSnapshot
	skipResume = plan.SkipResume
	serialOutput = plan.Serial
	enableClipboard = false
	enableRosetta = false
	return nil
}

// hardenedScrubFiles are removed from a hardened clone before boot.
// cloneOptionalFiles copies them from the source VM. Removing
// control.token makes the clone's control server generate its own,
// so the source VM's token does not drive the hardened guest.
var hardenedScrubFiles = []string{loginScreenCredentialsFile, "shared_folders.json", controlTokenFileName}

// hardenedMarkerFile marks a VM directory that booted an untrusted
// workload. Such a directory may only run again with -hardened.
// cloneOptionalFiles copies it, so clones of it stay marked.
const hardenedMarkerFile = "hardened.marker"

// checkHardenedBoot is checkHardenedMarker for the boot functions,
// which install, up and utm call without runVMWithConfig. It also
// refuses a hardened boot of an unmarked directory: only a clone that
// prepareHardenedClone scrubbed may boot under -hardened.
func checkHardenedBoot(dir string, hardened bool) error {
	if !hardened {
		return checkHardenedMarker(dir, false)
	}
	if _, err := os.Stat(filepath.Join(dir, hardenedMarkerFile)); err != nil {
		return fmt.Errorf("-hardened boots only a hardened clone made by cove run -hardened; %s is not one", dir)
	}
	return nil
}

// checkHardenedMarker refuses to run a marked VM directory without
// -hardened.
func checkHardenedMarker(dir string, hardened bool) error {
	if hardened || dir == "" {
		return nil
	}
	_, err := os.Stat(filepath.Join(dir, hardenedMarkerFile))
	switch {
	case err == nil:
		return fmt.Errorf("%s ran an untrusted workload under -hardened; run it only with -hardened, or delete the VM", dir)
	case os.IsNotExist(err):
		return nil
	default:
		return fmt.Errorf("check %s: %w", hardenedMarkerFile, err)
	}
}

// refuseHardenedMount reports an error if dir holds a VM that ran an
// untrusted workload under -hardened. Its disk holds a filesystem the
// guest wrote; mounting it on the host makes the host kernel parse it
// and cove follow paths inside it, often as root.
func refuseHardenedMount(dir string) error {
	if dir == "" {
		return nil
	}
	_, err := os.Stat(filepath.Join(dir, hardenedMarkerFile))
	switch {
	case err == nil:
		return fmt.Errorf("%s ran an untrusted workload under -hardened; cove will not mount its disk on the host; delete the VM", dir)
	case os.IsNotExist(err):
		return nil
	default:
		return fmt.Errorf("check %s: %w", hardenedMarkerFile, err)
	}
}

// prepareHardenedClone removes host-credential and host-share state
// from a hardened run's clone and reports what it found on the source.
// It never writes to the source VM directory.
func prepareHardenedClone(w io.Writer, sourceDir, cloneDir string) error {
	if w == nil {
		w = io.Discard
	}
	if _, err := os.Stat(loginScreenCredentialsPath(sourceDir)); err == nil {
		fmt.Fprintf(w, "warning: %s holds plaintext login credentials; hardened clone will not use them\n", loginScreenCredentialsPath(sourceDir))
	}
	// Plain stat: hasSuspendStateForVM deletes corrupt state files.
	if _, err := os.Stat(suspendStatePathForVM(sourceDir)); err == nil {
		fmt.Fprintf(w, "Hardened run: ignoring saved suspend state in %s (left untouched); clone cold boots\n", sourceDir)
	}
	for _, name := range hardenedScrubFiles {
		if err := os.Remove(filepath.Join(cloneDir, name)); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("hardened clone: remove %s: %w", name, err)
		}
	}
	marker := "cove: this VM ran an untrusted workload under -hardened\n"
	if err := os.WriteFile(filepath.Join(cloneDir, hardenedMarkerFile), []byte(marker), 0o644); err != nil {
		return fmt.Errorf("hardened clone: write marker: %w", err)
	}
	cfg, err := vmconfig.Load(cloneDir)
	if err != nil {
		return fmt.Errorf("hardened clone: load config: %w", err)
	}
	if len(cfg.Volumes) > 0 {
		fmt.Fprintf(w, "Hardened run: dropping %d saved volume mount(s) from clone config\n", len(cfg.Volumes))
		cfg.Volumes = nil
		if err := vmconfig.Save(cloneDir, cfg); err != nil {
			return fmt.Errorf("hardened clone: save config: %w", err)
		}
	}
	return nil
}

// Tests replace these.
var (
	hardenedQuotaSupported = vmquota.APFSQuotaSupported
	applyHardenedQuota     = vmquota.ApplyAPFSQuota
)

// hardenedQuotaHeadroomGB is added to the clone's size for files the
// run writes beside the disk: logs, the control token, NVRAM growth.
const hardenedQuotaHeadroomGB = 1

// limitHardenedClone puts an APFS directory quota on a hardened clone.
// Its disk is a copy-on-write clone, so every block the guest writes
// allocates a new host block; without a quota a guest can fill the
// host volume up to the virtual disk size. The quota is the clone's
// logical size (the full virtual disk plus aux and NVRAM files) plus
// headroom, so the guest can still use its whole disk.
//
// A missing quota is reported, not fatal: the guest's writes stay
// bounded by the virtual disk size, which a -hardened run cannot
// change, and refusing would make -hardened unusable on hosts whose
// diskutil has no setQuota verb.
func limitHardenedClone(w io.Writer, cloneDir string) {
	gb, err := hardenedQuotaGB(cloneDir)
	if err != nil {
		fmt.Fprintf(w, "warning: hardened clone: no disk quota: %v\n", err)
		return
	}
	if !hardenedQuotaSupported() {
		fmt.Fprintf(w, "warning: hardened clone: this host has no APFS directory quotas; the guest can use up to %d GB of host disk\n", gb)
		return
	}
	if err := applyHardenedQuota(cloneDir, gb); err != nil {
		fmt.Fprintf(w, "warning: hardened clone: no disk quota; the guest can use up to %d GB of host disk: %v\n", gb, err)
	}
}

// hardenedQuotaGB returns the quota for a hardened clone in GB: the
// logical size of its files, rounded up, plus headroom. diskutil reads
// the quota's "g" suffix as 10^9 bytes, so the unit here is the same.
func hardenedQuotaGB(cloneDir string) (uint64, error) {
	var total uint64
	err := filepath.WalkDir(cloneDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		total += uint64(info.Size())
		return nil
	})
	if err != nil {
		return 0, fmt.Errorf("size clone: %w", err)
	}
	const gb = 1e9
	return (total+gb-1)/gb + hardenedQuotaHeadroomGB, nil
}

// lockHardenedSource takes the source VM's run lock, failing if the
// source is running. The caller holds it until the clone is made: a
// linked clone of a running VM's disk is not crash-consistent.
func lockHardenedSource(sourceDir string, hooks RunHooks) (*RunLock, error) {
	lock, err := acquireRuntimeRunLock(sourceDir, hooks)
	if err != nil {
		if errors.Is(err, ErrRunLockHeld) {
			return nil, fmt.Errorf("-hardened: source VM in %s is running; stop it first (cove ctl -vm <name> stop)", sourceDir)
		}
		return nil, fmt.Errorf("-hardened: probe source run.lock: %w", err)
	}
	return lock, nil
}
