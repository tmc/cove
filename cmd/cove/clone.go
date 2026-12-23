// clone.go - VM cloning functionality

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/apfs"
	identityx "github.com/tmc/apple/x/vzkit/identity"
	networkx "github.com/tmc/apple/x/vzkit/network"
	platformx "github.com/tmc/apple/x/vzkit/platform"
	"github.com/tmc/cove/internal/checkpoint"
	"github.com/tmc/cove/internal/mutationguard"
	"github.com/tmc/cove/internal/vmconfig"
	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/wintransport"
)

// ErrCloneSourceNotFound is returned by CloneVM when the source VM
// directory does not exist or fails the vmconfig.Validate check.
var ErrCloneSourceNotFound = errors.New("clone source VM not found")

// ErrCloneTargetExists is returned by CloneVM when the target VM
// directory already exists. Callers can branch on this with errors.Is
// to offer overwrite/rename guidance.
var ErrCloneTargetExists = errors.New("clone target VM already exists")

// CloneOptions configures VM cloning behavior.
type CloneOptions struct {
	Source         string // Source VM name
	Target         string // Target VM name
	Linked         bool   // Use APFS clonefile for the primary disk image (copy-on-write)
	CopyMachineID  bool   // Keep same machine identity (default: false)
	SourceDiskPath string // Override the source system disk path; empty uses the source VM disk
}

// CloneVM creates a copy of a VM.
func CloneVM(opts CloneOptions) error {
	guard, err := mutationguard.Acquire(coveRoot())
	if err != nil {
		return fmt.Errorf("guard vm clone: %w", err)
	}
	defer guard.Release()
	return cloneVMLocked(guard, opts)
}

func cloneVMLocked(guard *mutationguard.Guard, opts CloneOptions) error {
	if err := guard.Check(coveRoot()); err != nil {
		return err
	}
	// Validate source exists
	srcPath := vmconfig.Path(opts.Source)
	if !vmconfig.Validate(srcPath) {
		return fmt.Errorf("%w: %s", ErrCloneSourceNotFound, opts.Source)
	}

	// Validate target doesn't exist
	dstPath := vmconfig.Path(opts.Target)
	if _, err := os.Stat(dstPath); !os.IsNotExist(err) {
		return fmt.Errorf("%w: %s", ErrCloneTargetExists, opts.Target)
	}

	release, err := checkpoint.AcquireRead(srcPath)
	if err != nil {
		return fmt.Errorf("protect clone source: %w", err)
	}
	defer release()

	fmt.Printf("Cloning %s -> %s\n", opts.Source, opts.Target)

	// Create target directory
	if err := os.MkdirAll(dstPath, 0755); err != nil {
		return fmt.Errorf("create target dir: %w", err)
	}
	if err := vmconfig.EnsureCompatibilityAliasWithGuard(opts.Target, dstPath, guard); err != nil {
		os.RemoveAll(dstPath)
		return fmt.Errorf("create target compatibility alias: %w", err)
	}

	sourceOS := vmconfig.DetectOSType(srcPath)
	if sourceOS == "Windows" && filepath.Base(vmconfig.WindowsDiskPath(srcPath)) != "windows-disk.img" {
		os.RemoveAll(dstPath)
		return fmt.Errorf("windows cloning requires a VZ windows-disk.img")
	}
	filesToCopy := cloneRequiredFiles(sourceOS)

	for _, f := range filesToCopy {
		srcFile := filepath.Join(srcPath, f.name)
		if f.useClone && opts.SourceDiskPath != "" {
			srcFile = opts.SourceDiskPath
		}
		dstFile := filepath.Join(dstPath, f.name)

		// Skip machine.id if we're generating a new one
		if (f.name == "machine.id" || f.name == "linux-machine.id" || f.name == "windows-machine.id") && !opts.CopyMachineID {
			continue
		}

		if _, err := os.Stat(srcFile); os.IsNotExist(err) {
			if f.required {
				// Clean up and fail
				os.RemoveAll(dstPath)
				return fmt.Errorf("required file missing: %s", f.name)
			}
			continue
		}

		var err error
		if opts.Linked && f.useClone {
			fmt.Printf("  Cloning (CoW): %s\n", f.name)
			err = cloneFile(srcFile, dstFile)
			if err != nil {
				fmt.Fprintf(os.Stderr, "warning: CoW clone failed for %s: %v (falling back to full copy)\n", f.name, err)
				err = copyFile(srcFile, dstFile)
			}
		} else {
			fmt.Printf("  Copying: %s\n", f.name)
			err = copyFile(srcFile, dstFile)
		}

		if err != nil {
			os.RemoveAll(dstPath)
			return fmt.Errorf("copy %s: %w", f.name, err)
		}
	}

	// Generate new machine ID if not copying.
	if !opts.CopyMachineID {
		fmt.Println("  Generating new machine ID")
		var err error
		switch sourceOS {
		case "Linux":
			err = generateLinuxMachineID(dstPath)
		case "Windows":
			err = generateGenericMachineID(filepath.Join(dstPath, "windows-machine.id"))
		default:
			err = generateMachineID(dstPath)
		}
		if err != nil {
			os.RemoveAll(dstPath)
			return fmt.Errorf("generate machine ID: %w", err)
		}
	}

	// Copy optional files (boot-args.txt, control.token, etc.)
	optionalFiles := cloneOptionalFiles(sourceOS)
	for _, f := range optionalFiles {
		srcFile := filepath.Join(srcPath, f)
		dstFile := filepath.Join(dstPath, f)
		if _, err := os.Stat(srcFile); err == nil {
			copyFile(srcFile, dstFile)
		}
	}
	if sourceOS != "Linux" && !opts.CopyMachineID {
		if err := generateMACAddress(dstPath); err != nil {
			os.RemoveAll(dstPath)
			return fmt.Errorf("generate mac address: %w", err)
		}
	}

	// Remove suspend state and cached guest IP from clone for deterministic cold boot.
	os.Remove(filepath.Join(dstPath, "suspend.vmstate"))
	os.Remove(filepath.Join(dstPath, windowsVZGuestIPFileName))

	if sourceOS == "Windows" {
		if err := rotateClonedWindowsCredentials(srcPath, dstPath, opts.Source); err != nil {
			os.RemoveAll(dstPath)
			return fmt.Errorf("rotate cloned windows credentials: %w", err)
		}
	}

	fmt.Println("Clone complete.")
	return nil
}

func rotateClonedWindowsCredentials(srcPath, dstPath, sourceName string) error {
	// Ensure no parent credential artifacts remain in the cloned VM directory.
	for _, rel := range []string{
		"control.token",
		"token",
		"PUSH.URL",
		wintransport.DisplayEndpointFile,
		winsetup.ProvisionPasswordFile,
		"agent-daemon.token",
		"agent-user.token",
		"tls",
	} {
		_ = os.RemoveAll(filepath.Join(dstPath, rel))
	}

	var parentDisplayPin, parentDaemonPin string
	if ep, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(srcPath)); err == nil {
		parentDisplayPin = ep.CertSHA256
	}
	if pin, err := wintransport.ReadAgentPin(srcPath, wintransport.AgentRoleDaemon); err == nil {
		parentDaemonPin = pin
	}

	if _, _, _, err := wintransport.RotateDisplayEndpoint(dstPath, "https://"+vzDisplayDefault); err != nil {
		return fmt.Errorf("rotate display endpoint: %w", err)
	}
	if _, err := wintransport.RotateAgentCredentials(dstPath); err != nil {
		return fmt.Errorf("rotate agent credentials: %w", err)
	}
	if _, err := winsetup.EnsureProvisionPassword(dstPath); err != nil {
		return fmt.Errorf("generate windows password: %w", err)
	}
	return wintransport.WriteRotationRequired(dstPath, wintransport.RotationRequired{
		ParentVM:         sourceName,
		ParentDisplayPin: parentDisplayPin,
		ParentDaemonPin:  parentDaemonPin,
		Reason:           "cloned/forked guest disk retains parent credentials until rotated inside guest",
	})
}

func checkWindowsCloneCredentialsReady(vmDir string) error {
	if vmDir == "" {
		return nil
	}
	state, err := wintransport.ReadRotationRequired(vmDir)
	if err != nil {
		return fmt.Errorf("check clone credential rotation state: %w", err)
	}
	if state == nil {
		return nil
	}
	if state.ParentDisplayPin != "" {
		if ep, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(vmDir)); err == nil && ep.CertSHA256 == state.ParentDisplayPin {
			return fmt.Errorf("cloned windows VM still shares parent display certificate pin; rotate endpoints before use")
		}
	}
	if state.ParentDaemonPin != "" {
		if pin, err := wintransport.ReadAgentPin(vmDir, wintransport.AgentRoleDaemon); err == nil && pin == state.ParentDaemonPin {
			return fmt.Errorf("cloned windows VM still shares parent agent certificate pin; rotate credentials before use")
		}
	}
	if state.ParentVM != "" {
		parentDir := vmconfig.Path(state.ParentVM)
		if isRunLockHeld(parentDir) {
			return fmt.Errorf("cloned windows VM has unrotated guest credentials while parent %q is running; rotate guest credentials and remove %s before simultaneous use", state.ParentVM, wintransport.RotationRequiredFile)
		}
	}
	return nil
}

func cloneRequiredFiles(sourceOS string) []struct {
	name     string
	required bool
	useClone bool
} {
	switch sourceOS {
	case "Windows":
		return []struct {
			name     string
			required bool
			useClone bool
		}{
			{"windows-disk.img", true, true},
			{"windows-machine.id", false, false},
		}
	case "Linux":
		return []struct {
			name     string
			required bool
			useClone bool
		}{
			{"linux-disk.img", true, true},
			{"linux-machine.id", false, false},
		}
	default:
		return []struct {
			name     string
			required bool
			useClone bool
		}{
			{"disk.img", true, true},
			{"aux.img", true, false},
			{"hw.model", true, false},
			{"machine.id", false, false},
		}
	}
}

func cloneOptionalFiles(sourceOS string) []string {
	if sourceOS == "Windows" {
		// Never copy parent secrets (control.token, display tokens, TLS keys,
		// agent tokens, or windows-password) into a Windows clone/fork.
		return []string{"boot-args.txt", "config.json", "shared_folders.json", "efi.nvram", "mac.address", hardenedMarkerFile}
	}
	files := []string{"boot-args.txt", "control.token", "config.json", "shared_folders.json", loginScreenCredentialsFile, hardenedMarkerFile}
	if sourceOS == "Linux" {
		files = append(files, "efi.nvram", "linux-installed", "cloud-init.iso", "vmlinuz", "initrd", linuxRootUUIDFileName, linuxRootDeviceFileName)
	} else {
		files = append(files, "mac.address")
	}
	return files
}

// cloneFile uses APFS clonefile for copy-on-write cloning.
func cloneFile(src, dst string) error {
	return apfs.CloneFile(src, dst)
}

// SupportsClonefile checks whether the directory at path supports APFS
// clonefile (copy-on-write). Returns false if the filesystem is not APFS
// or clonefile is otherwise unavailable.
func SupportsClonefile(dir string) bool {
	probe := filepath.Join(dir, ".clonefile-probe")
	f, err := os.CreateTemp(dir, ".clonefile-probe-*")
	if err != nil {
		return false
	}
	src := f.Name()
	f.Close()
	defer os.Remove(src)

	err = apfs.CloneFile(src, probe)
	os.Remove(probe)
	return err == nil
}

// copyFile is defined in ipsw.go

// generateMachineID creates a new machine identifier for a VM.
func generateMachineID(vmPath string) error {
	return identityx.CreateMacMachineIdentifier(filepath.Join(vmPath, "machine.id"))
}

func generateMACAddress(vmPath string) error {
	return networkx.CreateRandomMACAddress(filepath.Join(vmPath, "mac.address"))
}

func generateLinuxMachineID(vmPath string) error {
	return generateGenericMachineID(filepath.Join(vmPath, "linux-machine.id"))
}

func generateGenericMachineID(machineIDPath string) error {
	machineID := vz.NewVZGenericMachineIdentifier()
	if machineID.ID == 0 {
		return fmt.Errorf("failed to create generic machine identifier")
	}
	return platformx.SaveGenericMachineIdentifier(machineID, machineIDPath)
}
