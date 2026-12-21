package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/cove/internal/vmconfig"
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
	SandboxLevel     string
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
}

// hardenedPlan is the run configuration a hardened run forces.
type hardenedPlan struct {
	SandboxLevel     SandboxLevel
	Network          string
	Disposable       bool
	RollbackSnapshot string
	SkipResume       bool
}

// planHardenedRun validates in against the hardened-run rules and
// returns the settings to apply. It is pure so it can be table-tested
// and is idempotent: feeding a plan's own output back in succeeds.
func planHardenedRun(in hardenedInput) (hardenedPlan, error) {
	level, err := ParseSandboxLevel(in.SandboxLevel)
	if err != nil {
		return hardenedPlan{}, err
	}
	if level == SandboxLevelUnset {
		// minimal keeps vsock, which carries cove exec and results.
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
	if len(rejected) > 0 {
		return hardenedPlan{}, fmt.Errorf("-hardened does not allow %s", strings.Join(rejected, ", "))
	}

	snapshot := strings.TrimSpace(in.FromDiskSnapshot)
	if snapshot != "" {
		if err := validateSnapshotName(snapshot); err != nil {
			return hardenedPlan{}, err
		}
	}
	return hardenedPlan{
		SandboxLevel:     level,
		Network:          "none",
		Disposable:       snapshot == "",
		RollbackSnapshot: snapshot,
		SkipResume:       true,
	}, nil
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
	if hostContainment {
		// -host-containment overrides -sandbox-level in
		// currentSandboxPolicy; keep the stricter level.
		sandboxLevel = string(SandboxLevelHostContainment)
	}
	plan, err := planHardenedRun(hardenedInput{
		SandboxLevel:     sandboxLevel,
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
	})
	if err != nil {
		return err
	}
	sandboxLevel = string(plan.SandboxLevel)
	networkMode = plan.Network
	disposableMode = plan.Disposable
	rollbackSnapshotName = plan.RollbackSnapshot
	skipResume = plan.SkipResume
	enableClipboard = false
	return nil
}

// hardenedScrubFiles are removed from a hardened clone before boot.
// cloneOptionalFiles copies them from the source VM.
var hardenedScrubFiles = []string{loginScreenCredentialsFile, "shared_folders.json"}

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

// hardenedSourceStopped reports an error if the source VM is running.
// A linked clone of a running VM's disk is not crash-consistent.
func hardenedSourceStopped(sourceDir string, hooks RunHooks) error {
	lock, err := acquireRuntimeRunLock(sourceDir, hooks)
	if err != nil {
		if errors.Is(err, ErrRunLockHeld) {
			return fmt.Errorf("-hardened: source VM in %s is running; stop it first (cove ctl -vm <name> stop)", sourceDir)
		}
		return fmt.Errorf("-hardened: probe source run.lock: %w", err)
	}
	return lock.Release()
}
