package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	agentstate "github.com/tmc/cove/internal/agent"
	"github.com/tmc/cove/internal/vmconfig"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

// VerifyResult holds the verification status for a single file
type VerifyResult struct {
	Path     string
	Exists   bool
	OwnerUID int
	OwnerGID int
	Mode     os.FileMode
	Expected string // expected ownership like "root:wheel"
	Status   string // "OK", "MISSING", "WRONG_OWNER"
}

// handleVerify verifies provisioning files in a VM disk
func handleVerify(args []string) error {
	return handleVerifyWithOutput(args, os.Stdout)
}

func handleVerifyWithOutput(args []string, w io.Writer) error {
	if len(args) > 0 && args[0] == "host" {
		return handleDoctorHost(args[1:], w)
	}
	if len(args) > 0 && args[0] == "vm-processes" {
		return handleDoctorVMProcesses(args[1:], w)
	}
	if len(args) > 0 && args[0] == "clear-stale-locks" {
		return handleDoctorClearStaleLocks(args[1:], w)
	}
	if len(args) > 0 && args[0] == "qemu" {
		return handleDoctorQEMU(args[1:], w)
	}
	if len(args) > 0 && args[0] == "windows" {
		return handleDoctorWindows(args[1:], w)
	}
	if len(args) > 0 && args[0] == "windows-vz" {
		return handleDoctorWindowsVZ(args[1:], w)
	}
	if len(args) > 0 && args[0] == "tcc-preauth" {
		return runPreAuth(args[1:])
	}
	if len(args) > 0 && args[0] == "tcc-network-volumes" {
		return runTCCNetworkVolumes(args[1:])
	}
	if len(args) > 0 && args[0] == "tcc-fda" {
		return runTCCFDAAuthorize(args[1:])
	}
	if len(args) > 0 && args[0] == "sckit-preauth" {
		return runSCKitPreAuth(args[1:])
	}
	if len(args) > 0 && args[0] == "sckit-spike" {
		return runSCKitSpike(args[1:])
	}
	fs, verboseFlag, fixFlag, tccPathFlag, vmFlag := newVerifyFlagSet()

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	if *verboseFlag {
		provisionVerbose = true
	}

	danglingCount, danglingErr := verifyDanglingSymlinks(w, *fixFlag)
	if danglingErr != nil {
		fmt.Fprintf(os.Stderr, "warning: dangling symlinks: %v\n", danglingErr)
	}

	if _, staleTarget, isStale := vmconfig.StaleActiveLink(); isStale {
		fmt.Fprintf(w, "Active VM pointer is stale: %s points to missing %s\n  set active VM with: cove vm set <name>\n\n", vmconfig.CurrentLink(), staleTarget)
	}

	// Check if VM is running.
	target := currentVMSelection()
	if *vmFlag != "" || vmName != "" {
		name := vmName
		if *vmFlag != "" {
			name = *vmFlag
		}
		var err error
		target, err = requireExistingVMSelection("verify", name)
		if err != nil {
			return err
		}
	} else if target.Directory == "" {
		if resolvedName, resolvedDir, err := resolveTargetVM(VMResolveOptions{
			Command: "doctor",
			Stderr:  io.Discard,
		}); err == nil {
			target = vmSelection{Directory: resolvedDir, Name: resolvedName}
		}
	}

	if *fixFlag && target.Directory == "" && danglingCount > 0 {
		return nil
	}

	if windowsQEMUCTLVM(target.Directory) {
		return verifyWindowsQEMUVM(target)
	}
	sock := target.controlSocketPath()
	if isVMRunning(sock) {
		if agentstate.Platform(target.Directory) == agentstate.PlatformMacOS {
			reportHostTCCPreAuthState(w)
		}
		return verifyRunningForVM(target, sock, *verboseFlag, *tccPathFlag)
	}

	return verifyStoppedForVM(target, *verboseFlag, *fixFlag)
}

// verifyDanglingSymlinks reports dangling VM symlinks and, when fix is set
// and the user confirms, removes them. It returns the number found.
func verifyDanglingSymlinks(w io.Writer, fix bool) (int, error) {
	dangling := vmconfig.DanglingVMSymlinks()
	if len(dangling) == 0 {
		return 0, nil
	}
	var removable []vmconfig.DanglingSymlink
	fmt.Fprintf(w, "Dangling VM symlinks: %d dangling symlink(s) found in %s and %s\n", len(dangling), vmconfig.BaseDir(), vmconfig.BundleDir())
	for _, sym := range dangling {
		if sym.Volume != "" {
			fmt.Fprintf(w, "  - %s -> %s (volume %s not mounted; kept)\n", sym.Path, sym.Target, sym.Volume)
			continue
		}
		fmt.Fprintf(w, "  - %s -> %s (missing)\n", sym.Path, sym.Target)
		removable = append(removable, sym)
	}
	if len(removable) == 0 {
		fmt.Fprintln(w)
		return len(dangling), nil
	}
	if !fix {
		fmt.Fprintln(w, "  run 'cove doctor --fix' to remove dangling symlinks")
		fmt.Fprintln(w)
		return len(dangling), nil
	}
	if !confirmStdinIsTerminal() {
		fmt.Fprintln(w, "  not removed: run 'cove doctor --fix' from a terminal to confirm")
		fmt.Fprintln(w)
		return len(dangling), nil
	}
	fmt.Fprintf(confirmStderr, "Remove %d dangling symlink(s)? [y/N] ", len(removable))
	line, _ := bufio.NewReader(confirmStdin).ReadString('\n')
	if answer := strings.TrimSpace(line); answer != "y" && answer != "Y" {
		fmt.Fprintln(w, "  not removed")
		fmt.Fprintln(w)
		return len(dangling), nil
	}
	removed, err := vmconfig.RemoveDanglingSymlinks(removable)
	for _, sym := range removed {
		fmt.Fprintf(w, "  - removed: %s\n", sym.Path)
	}
	fmt.Fprintln(w)
	if err != nil {
		return len(dangling), fmt.Errorf("remove dangling symlinks: %w", err)
	}
	return len(dangling), nil
}

// reportHostTCCPreAuthState prints a concise summary of the host
// Apple Events services that have not been pre-flighted, hinting at
// `cove doctor tcc-preauth` if any service is still pending. It is
// silent when every service is already recorded as granted.
func reportHostTCCPreAuthState(w io.Writer) {
	path, err := DefaultTCCStatePath()
	if err != nil {
		return
	}
	state, err := LoadTCCState(path)
	if err != nil {
		return
	}
	writeHostTCCPreAuthReport(w, state, hostTCCServices)
}

func writeHostTCCPreAuthReport(w io.Writer, state *TCCState, services []tccPreAuthService) {
	pending := make([]string, 0, len(services))
	for _, svc := range services {
		entry, ok := state.HostEntry(svc.ID)
		if !ok || entry.Result == TCCResultUnknown {
			pending = append(pending, svc.Target)
		}
	}
	if len(pending) == 0 {
		return
	}
	fmt.Fprintf(w, "Host TCC pre-auth: %d service(s) not yet preflighted: %s\n", len(pending), strings.Join(pending, ", "))
	fmt.Fprintln(w, "  run 'cove doctor tcc-preauth' to handle these prompts at a predictable time")
	fmt.Fprintln(w)
}

func newVerifyFlagSet() (*flag.FlagSet, *bool, *bool, *string, *string) {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	verboseFlag := fs.Bool("v", false, "Verbose output")
	fixFlag := fs.Bool("fix", false, "Attempt to fix issues automatically")
	tccPathFlag := fs.String("tcc-path", "", "Guest path to use for Full Disk Access probe (default: first non-system /Volumes mount)")
	vmFlag := fs.String("vm", "", "VM name")
	fs.BoolVar(&enableClipboard, "clipboard", enableClipboard, "Check guest tools for clipboard sharing")
	fs.Usage = func() {
		printVerifyUsage(fs.Output(), fs)
	}
	return fs, verboseFlag, fixFlag, tccPathFlag, vmFlag
}

func printVerifyUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintf(w, `Usage: cove doctor [options]
       cove doctor host [-json]
       cove doctor vm-processes
       cove doctor tcc-fda [-check] [-tcc-path /Volumes/work] [-export-profile file]
       cove doctor tcc-network-volumes [-vm name] [-enable|-disable]
       cove doctor clear-stale-locks [vm] [-n]
       cove doctor qemu [-json]
       cove doctor windows-vz [-json]

Diagnose VM health: provisioning, agent, and file ownership.

Use cove doctor host before creating a first VM to check host readiness.
Use cove doctor qemu before installing Windows with -windows-backend qemu.
Use cove doctor windows-vz before experimenting with -windows-backend vz.

When the VM is running, doctor checks via the control socket and guest agent.
When stopped, it mounts the disk and inspects files directly.
For Windows QEMU VMs, doctor checks qemu metadata, monitor, VNC, forwarded
agent endpoints, guest credentials, and firewall state.

With --fix, doctor attempts to repair issues automatically:
  - inject a missing vz-agent binary and LaunchDaemon
  - fix file ownership (requires admin privileges)

Options:
`)
	fs.PrintDefaults()
	fmt.Fprintf(w, `
Examples:
  cove doctor host
  cove doctor host -json
  cove doctor vm-processes
  cove doctor tcc-fda -tcc-path /Volumes/work
  cove doctor clear-stale-locks
  cove doctor qemu
  cove doctor qemu -json
  cove doctor windows-vz
  cove doctor windows-vz -json
  cove doctor -vm windows-qemu
  cove doctor
  cove doctor --fix
  cove doctor --tcc-path /Volumes/work
  cove doctor -v
`)
}

// isVMRunning checks if the VM control socket is alive.
func isVMRunning(sock string) bool {
	if _, err := os.Stat(sock); os.IsNotExist(err) {
		return false
	}
	conn, err := net.DialTimeout("unix", sock, 2*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func verifyRunningForVM(target vmSelection, sock string, verbose bool, tccProbePath string) error {
	fmt.Println("=== Verifying VM (Running) ===")
	fmt.Printf("VM: %s\n", target.Directory)
	fmt.Printf("Control socket: %s\n\n", sock)

	allOK := true

	// 1. Check VM status.
	req := &controlpb.ControlRequest{Type: "status"}
	resp, err := ctlSendRequest(sock, req, 5*time.Second, "status")
	if err != nil {
		fmt.Printf("  VM status: error (%v)\n", err)
		allOK = false
	} else if resp.Success {
		fmt.Printf("  VM status: OK\n")
	}

	// 2. Check agent.
	agentOK := false
	pingReq := &controlpb.ControlRequest{Type: "agent-ping"}
	pingResp, err := ctlSendRequest(sock, pingReq, 5*time.Second, "agent-ping")
	if err != nil {
		fmt.Printf("  Agent: not reachable (%v)\n", err)
	} else if !pingResp.Success {
		fmt.Printf("  Agent: not reachable (%s)\n", pingResp.Error)
	} else {
		fmt.Printf("  Agent: connected\n")
		agentOK = true
		if err := agentstate.MarkVerifiedForSocket(sock, agentstate.SourceVerify); err != nil && verbose {
			fmt.Printf("warning: record guest agent capability: %v\n", err)
		}
	}

	if !agentOK {
		fmt.Println()
		fmt.Println("  Agent is not running. To inject:")
		fmt.Println("    1. Stop the VM")
		fmt.Println("    2. ./cove inject -agent")
		fmt.Println("    3. ./cove run")
		allOK = false
	}

	// 3. If agent is available, check files inside guest.
	if agentOK {
		fmt.Println()
		fmt.Println("Guest file checks (via agent):")

		for _, probe := range verifyRunningGuestProbes(agentstate.Platform(target.Directory)) {
			execReq := &controlpb.ControlRequest{
				Type: "agent-exec",
				Command: &controlpb.ControlRequest_AgentExec{
					AgentExec: &controlpb.AgentExecCommand{
						Args: probe.args,
					},
				},
			}
			execResp, err := ctlSendRequest(sock, execReq, 5*time.Second, "agent-exec")
			if agentExecExitOK(execResp, err) {
				fmt.Printf("  + %s: %s\n", probe.desc, probe.ok)
			} else {
				fmt.Printf("  - %s: %s\n", probe.desc, probe.missing)
				allOK = false
			}
		}

		if agentstate.Platform(target.Directory) == agentstate.PlatformMacOS {
			fmt.Println()
			if !verifyTCCFDAProbe(sock, tccProbePath, verbose) {
				allOK = false
			}
			verifyTCCAppleEventsProbe(sock)
		}
	}

	reportProxyRecoveryState(os.Stdout, target.Directory, &allOK)
	fmt.Println()
	if allOK {
		fmt.Println("Verification passed")
	} else {
		fmt.Println("Verification completed with issues")
	}
	return nil
}

type verifyRunningGuestProbe struct {
	desc    string
	args    []string
	ok      string
	missing string
}

func verifyRunningGuestProbes(platform string) []verifyRunningGuestProbe {
	switch platform {
	case agentstate.PlatformLinux:
		probes := []verifyRunningGuestProbe{
			{
				desc:    "Agent binary",
				args:    []string{"test", "-f", "/usr/local/bin/vz-agent"},
				ok:      "present",
				missing: "not found (/usr/local/bin/vz-agent)",
			},
			{
				desc: "Agent service",
				args: []string{"sh", "-lc", strings.Join([]string{
					"test -f /etc/systemd/system/vz-agent.service",
					"test -x /etc/init.d/vz-agent",
				}, " || ")},
				ok:      "present",
				missing: "not found (/etc/systemd/system/vz-agent.service or /etc/init.d/vz-agent)",
			},
			{
				desc: "Agent service status",
				args: []string{"sh", "-lc", strings.Join([]string{
					"command -v systemctl >/dev/null 2>&1 && systemctl is-active vz-agent",
					"command -v rc-service >/dev/null 2>&1 && rc-service vz-agent status",
				}, " || ")},
				ok:      "active",
				missing: "not active",
			},
			{
				desc: "Provisioning completed marker",
				args: []string{"sh", "-lc", strings.Join([]string{
					"test -f /etc/cove-provisioned",
					"test -f /var/lib/cove-setup.done",
					"test -f /etc/cloud/cloud-init.disabled",
				}, " || ")},
				ok:      "present",
				missing: "not found (/etc/cove-provisioned, /var/lib/cove-setup.done, or /etc/cloud/cloud-init.disabled)",
			},
			{
				desc:    "vz-agent process",
				args:    []string{"pgrep", "-f", "/usr/local/bin/vz-agent"},
				ok:      "running",
				missing: "not running",
			},
		}
		if enableClipboard {
			probes = append(probes, verifyRunningGuestProbe{
				desc: "Guest tools (clipboard)",
				args: []string{"sh", "-lc", strings.Join([]string{
					"command -v spice-vdagent",
					"test -f /usr/bin/spice-vdagent",
					"test -f /usr/local/bin/spice-vdagent",
				}, " || ")},
				ok:      "spice-vdagent present",
				missing: "not found; clipboard sharing requires spice-vdagent (run 'cove provision -guest-tools')",
			})
		}
		return probes
	default:
		probes := []verifyRunningGuestProbe{
			{
				desc:    "Agent binary",
				args:    []string{"test", "-f", "/usr/local/bin/vz-agent"},
				ok:      "present",
				missing: "not found (/usr/local/bin/vz-agent)",
			},
			{
				desc:    "Agent LaunchDaemon",
				args:    []string{"test", "-f", "/Library/LaunchDaemons/com.tmc.cove.vz-agent.plist"},
				ok:      "present",
				missing: "not found (/Library/LaunchDaemons/com.tmc.cove.vz-agent.plist)",
			},
			{
				desc:    "Provisioning completed marker",
				args:    []string{"test", "-f", "/private/var/db/.vz-provisioned"},
				ok:      "present",
				missing: "not found (/private/var/db/.vz-provisioned)",
			},
			{
				desc:    "Setup Assistant skip marker",
				args:    []string{"test", "-f", "/private/var/db/.AppleSetupDone"},
				ok:      "present",
				missing: "not found (/private/var/db/.AppleSetupDone)",
			},
			{
				desc:    "vz-agent process",
				args:    []string{"pgrep", "-x", "vz-agent"},
				ok:      "running",
				missing: "not running",
			},
		}
		if enableClipboard {
			probes = append(probes, verifyRunningGuestProbe{
				desc: "Guest tools (clipboard)",
				args: []string{"sh", "-lc", strings.Join([]string{
					"command -v spice-vdagent",
					"test -f /Library/LaunchDaemons/com.utmapp.spice-vdagentd.plist",
					"test -f /usr/local/bin/spice-vdagent",
				}, " || ")},
				ok:      "spice-vdagent present",
				missing: "not found; clipboard sharing requires spice-vdagent (run 'cove provision -guest-tools')",
			})
		}
		return probes
	}
}

func agentExecExitOK(resp *controlpb.ControlResponse, err error) bool {
	if err != nil || resp == nil || !resp.Success {
		return false
	}
	result := resp.GetAgentExecResult()
	return result != nil && result.GetExitCode() == 0
}

// ErrVMDiskImageMissing is returned by verifyStoppedForVM when the
// VM directory has no disk.img. Callers can branch on this with
// errors.Is to surface a "run 'cove install' first" hint without
// matching the literal message.
var ErrVMDiskImageMissing = errors.New("vm disk image not found")

func verifyStoppedForVM(target vmSelection, verbose, fix bool) error {
	if err := refuseHardenedMount(target.Directory); err != nil {
		return err
	}
	platform := agentstate.Platform(target.Directory)
	if platform == agentstate.PlatformLinux {
		linuxDiskPath := target.linuxDiskPath()
		if _, err := os.Stat(linuxDiskPath); err == nil {
			return fmt.Errorf("stopped Linux verification is not implemented for %s; boot the VM and run 'cove -vm %s verify'", linuxDiskPath, target.elevationLabel())
		}
		if _, err := os.Stat(linuxDiskPath); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("stat linux disk image: %w", err)
		}
	}
	diskPath := target.diskPath()
	if _, err := os.Stat(diskPath); os.IsNotExist(err) {
		return fmt.Errorf("%w: %s\nRun 'cove install' first to create a VM", ErrVMDiskImageMissing, diskPath)
	}
	if platform == agentstate.PlatformMacOS {
		reportHostTCCPreAuthState(os.Stdout)
	}

	if err := checkDiskNotMounted(diskPath); err != nil {
		return err
	}

	fmt.Println("=== Verifying Provisioning Files (Disk) ===")
	fmt.Printf("VM: %s\n\n", target.Directory)

	mountPoint, device, dataPartition, err := attachAndMountDataVolumeHook(diskPath)
	if err != nil {
		return fmt.Errorf("mount data volume: %w", err)
	}
	defer detachDiskForPath(device, diskPath)

	// Check if provisioning already completed (self-cleaning scripts are gone).
	provisionedMarker := filepath.Join(mountPoint, "private", "var", "db", ".vz-provisioned")
	provisioned := false
	if _, statErr := os.Stat(provisionedMarker); statErr == nil {
		provisioned = true
	}

	// Provision plist/script are only required if provisioning hasn't run yet.
	provisionRequired := !provisioned

	filesToVerify := []struct {
		relativePath string
		expected     string
		required     bool
		description  string
	}{
		{"Library/LaunchDaemons/com.tmc.cove.provision.plist", "root:wheel", provisionRequired, "LaunchDaemon plist"},
		{"private/var/db/vz-provision.sh", "root:wheel", provisionRequired, "Provisioning script"},
		{"private/var/db/.AppleSetupDone", "any", false, "Setup Assistant skip marker"},
		{"private/etc/kcpassword", "root:wheel", false, "Auto-login password (kcpassword)"},
		{"Library/Preferences/com.apple.loginwindow.plist", "root:wheel", false, "Login window preferences"},
		{autoLoginScriptRelativePath, "root:wheel", false, "Auto-login repair script"},
		{autoLoginLaunchDaemonRelativePath, "root:wheel", false, "Auto-login repair LaunchDaemon"},
		{"private/var/db/.vz-provisioned", "any", false, "Provisioning completed marker"},
		{"private/var/db/vz-guest-tools.pkg", "root:wheel", false, "SPICE guest tools package (pending install)"},
		{"private/var/db/.vz-guest-tools-installed", "any", false, "SPICE guest tools installed marker"},
		{"Library/LaunchDaemons/com.utmapp.spice-vdagentd.plist", "root:wheel", false, "SPICE guest tools LaunchDaemon"},
		{"usr/local/bin/spice-vdagent", "root:wheel", false, "SPICE guest tools binary (spice-vdagent)"},
		{"usr/local/bin/vz-agent", "root:wheel", false, "Guest agent binary (vz-agent)"},
		{"Library/LaunchDaemons/com.tmc.cove.vz-agent.plist", "root:wheel", false, "Guest agent LaunchDaemon"},
	}

	var results []VerifyResult
	allOK := true
	criticalFail := false

	for _, f := range filesToVerify {
		fullPath := filepath.Join(mountPoint, f.relativePath)
		result := VerifyResult{
			Path:     f.relativePath,
			Expected: f.expected,
		}

		info, err := os.Stat(fullPath)
		if os.IsNotExist(err) {
			result.Exists = false
			if f.required {
				result.Status = "MISSING (required)"
				criticalFail = true
			} else {
				result.Status = "not present"
			}
		} else if err != nil {
			result.Status = fmt.Sprintf("error: %v", err)
			allOK = false
		} else {
			result.Exists = true
			result.Mode = info.Mode()

			if stat, ok := info.Sys().(*syscall.Stat_t); ok {
				result.OwnerUID = int(stat.Uid)
				result.OwnerGID = int(stat.Gid)

				if f.expected == "root:wheel" {
					if result.OwnerUID == 0 && result.OwnerGID == 0 {
						result.Status = "OK"
					} else {
						result.Status = fmt.Sprintf("WRONG_OWNER (uid=%d gid=%d, need root:wheel)", result.OwnerUID, result.OwnerGID)
						allOK = false
						if f.required {
							criticalFail = true
						}
					}
				} else {
					result.Status = fmt.Sprintf("OK (uid=%d gid=%d)", result.OwnerUID, result.OwnerGID)
				}
			} else {
				result.Status = "OK (ownership check unavailable)"
			}
		}

		results = append(results, result)
	}

	// Print results
	fmt.Println("File Verification Results:")
	fmt.Println(strings.Repeat("-", 80))
	for _, r := range results {
		statusIcon := "+"
		if strings.HasPrefix(r.Status, "MISSING") || strings.HasPrefix(r.Status, "WRONG_OWNER") {
			statusIcon = "!"
		} else if r.Status == "not present" {
			statusIcon = "-"
		}
		fmt.Printf("%s %s\n", statusIcon, r.Path)
		fmt.Printf("    %s: %s\n", r.Expected, r.Status)
	}
	fmt.Println(strings.Repeat("-", 80))

	// Check for missing agent.
	agentBinPath := filepath.Join(mountPoint, "usr", "local", "bin", "vz-agent")
	agentPlistPath := filepath.Join(mountPoint, "Library", "LaunchDaemons", "com.tmc.cove.vz-agent.plist")
	agentMissing := false
	if _, err := os.Stat(agentBinPath); os.IsNotExist(err) {
		agentMissing = true
	}
	if _, err := os.Stat(agentPlistPath); os.IsNotExist(err) {
		agentMissing = true
	}

	guestToolsMissing := false
	if enableClipboard && !guestToolsInstalledOnDisk(mountPoint) {
		guestToolsMissing = true
	}

	// Collect paths needing ownership fix.
	var badOwnerPaths []string
	for _, r := range results {
		if strings.HasPrefix(r.Status, "WRONG_OWNER") {
			badOwnerPaths = append(badOwnerPaths, filepath.Join(mountPoint, r.Path))
		}
	}

	reportProxyRecoveryState(os.Stdout, target.Directory, &allOK)
	if enableClipboard {
		fmt.Println()
		if guestToolsMissing {
			fmt.Println("  - Guest tools (clipboard): not found; clipboard sharing requires spice-vdagent (run 'cove provision -guest-tools')")
		} else {
			fmt.Println("  + Guest tools (clipboard): spice-vdagent present")
		}
	}
	fmt.Println()
	if criticalFail {
		fmt.Println("VERIFICATION FAILED: Critical files missing or have wrong ownership")
	} else if !allOK || agentMissing || guestToolsMissing {
		fmt.Println("VERIFICATION WARNING: Issues found")
	} else {
		fmt.Println("VERIFICATION PASSED: All files present with correct ownership")
	}

	if provisioned {
		fmt.Println()
		fmt.Println("Note: Provisioning has already completed (found .vz-provisioned marker)")
	}

	// --fix: attempt repairs.
	if fix && (agentMissing || len(badOwnerPaths) > 0) {
		fmt.Println()
		fmt.Println("=== Applying Fixes ===")

		if agentMissing {
			fmt.Println("Injecting vz-agent...")
			// Build agent binary to temp.
			tmpBinary := filepath.Join(os.TempDir(), agentBinaryName)
			defer os.Remove(tmpBinary)
			if err := buildAgentBinary(tmpBinary); err != nil {
				fmt.Printf("  Agent build failed: %v\n", err)
			} else {
				// Write plist to temp.
				tmpPlist := filepath.Join(os.TempDir(), agentLaunchDaemonLabel+".plist")
				defer os.Remove(tmpPlist)
				os.WriteFile(tmpPlist, []byte(agentLaunchDaemonPlist), 0644)

				binDir := filepath.Join(mountPoint, "usr", "local", "bin")
				binPath := filepath.Join(binDir, agentBinaryName)
				daemonDir := filepath.Join(mountPoint, "Library", "LaunchDaemons")
				plistPath := filepath.Join(daemonDir, agentLaunchDaemonLabel+".plist")

				em := &elevatedManifest{
					RemountOwners: []string{dataPartition},
					MkdirAll:      []string{binDir, daemonDir},
					CopyFiles: []elevatedCopy{
						{Src: tmpBinary, Dst: binPath, Mode: "0755", Owner: "root:wheel"},
						{Src: tmpPlist, Dst: plistPath, Mode: "0644", Owner: "root:wheel"},
					},
					RemoveFiles: agentLegacyRemovals(mountPoint),
				}
				if err := runElevated(em, elevationPrompt(
					fmt.Sprintf("Re-provision VM %q: fix file ownership.", target.elevationLabel()),
				)); err != nil {
					fmt.Printf("  Agent inject failed: %v\n", err)
				} else {
					fmt.Println("  Agent injected successfully")
				}
			}
		}
		if len(badOwnerPaths) > 0 {
			fmt.Printf("Fixing ownership on %d file(s)...\n", len(badOwnerPaths))
			if err := fixOwnershipWithSudoForVM(target, badOwnerPaths, dataPartition); err != nil {
				fmt.Printf("  Ownership fix failed: %v\n", err)
			} else {
				fmt.Println("  Ownership fixed")
			}
		}

		fmt.Println()
		fmt.Println("Fixes applied. Re-run 'doctor' to verify.")
	} else if !fix && (agentMissing || len(badOwnerPaths) > 0) {
		fmt.Println()
		fmt.Println("To fix issues automatically:")
		fmt.Println("  ./cove doctor --fix")
	}

	if criticalFail && !fix {
		return fmt.Errorf("verification failed: critical issues found\n  run 'cove doctor --fix' to attempt automatic repair")
	}
	return nil
}

func reportProxyRecoveryState(w io.Writer, vmDirectory string, allOK *bool) {
	if _, err := os.Stat(proxyStatePath(vmDirectory)); err != nil {
		return
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Warning: guest proxy recovery is pending")
	for _, line := range proxyRecoveryLines(vmDirectory) {
		fmt.Fprintf(w, "  %s\n", line)
	}
	if allOK != nil {
		*allOK = false
	}
}

func guestToolsInstalledOnDisk(mountPoint string) bool {
	paths := []string{
		filepath.Join(mountPoint, "private", "var", "db", "vz-guest-tools.pkg"),
		filepath.Join(mountPoint, "private", "var", "db", ".vz-guest-tools-installed"),
		filepath.Join(mountPoint, "Library", "LaunchDaemons", "com.utmapp.spice-vdagentd.plist"),
		filepath.Join(mountPoint, "usr", "local", "bin", "spice-vdagent"),
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}
