// agent_inject.go - Cross-compile and inject the vz-agent binary into a VM disk.
//
// The vz-agent daemon runs inside the guest as a LaunchDaemon and exposes a
// GRPC API over vsock port 1024. The host connects via VZVirtioSocketDevice.
//
// Injection writes two files to the Data volume:
//
//   - /usr/local/bin/vz-agent (the binary)
//   - /Library/LaunchDaemons/com.tmc.cove.vz-agent.plist (the LaunchDaemon)
//
// The LaunchDaemon is configured with KeepAlive=true so launchd restarts
// the agent if it crashes. It runs as root to allow user management and
// file operations across the guest filesystem.

package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/codesign"

	agentstate "github.com/tmc/cove/internal/agent"
	"github.com/tmc/cove/internal/wintransport"
	agentpb "github.com/tmc/cove/proto/agentpb"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

// agentBinaryName is the name of the guest agent binary.
const agentBinaryName = "vz-agent"

// agentLaunchDaemonLabel is the launchd label for the guest agent daemon (root, port 1024).
const agentLaunchDaemonLabel = "com.tmc.cove.vz-agent"

// agentLaunchAgentLabel is the launchd label for the guest user agent (user session, port 1025).
const agentLaunchAgentLabel = "com.tmc.cove.vz-agent-user"

const (
	agentUpgradeReconnectInitialDelay = 5 * time.Second
	agentUpgradeReconnectAttempts     = 30
	agentUpgradeReconnectDelay        = 3 * time.Second
	agentUpgradeReconnectTimeout      = 10 * time.Second
)

// buildAgentBinary cross-compiles the vz-agent binary for the guest.
// It targets the appropriate OS/arch with CGO disabled for a static binary.
func buildAgentBinary(outputPath string) error {
	targetOS := "darwin"
	if linuxMode {
		targetOS = "linux"
	}
	return buildAgentBinaryForOS(outputPath, targetOS)
}

func buildAgentBinaryForOS(outputPath, targetOS string) error {
	agentPkg := "github.com/tmc/cove/cmd/vz-agent"

	moduleDir, err := findCoveModuleDir()
	if err != nil {
		return fmt.Errorf("locate cove module: %w (run cove from a checkout, or set COVE_SRC to the checkout directory)", err)
	}

	cmd := exec.Command("go", "build", "-buildvcs=false", "-ldflags", agentBuildLDFlagsForOS(targetOS), "-o", outputPath, agentPkg)
	cmd.Dir = moduleDir
	cmd.Env = agentBuildEnv(targetOS, "arm64", os.Getenv("COVE_SRC") == "" && coveModuleVersion() != "")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	if verbose {
		fmt.Printf("Building %s (%s/arm64) from %s...\n", agentBinaryName, targetOS, moduleDir)
	}
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build agent: %w", err)
	}
	if verbose {
		fmt.Printf("Built: %s\n", outputPath)
	}

	if targetOS == "darwin" {
		if err := signAgentBinary(outputPath); err != nil {
			return fmt.Errorf("codesign agent binary: %w", err)
		}
	}
	return nil
}

func agentBuildLDFlags() string {
	return agentBuildLDFlagsForOS("")
}

func agentBuildLDFlagsForOS(targetOS string) string {
	info := resolvedVersion()
	flags := fmt.Sprintf("-X main.version=%s -X main.commit=%s -X main.date=%s", hostVersion(), info.Commit, info.Date)
	if targetOS == "windows" {
		flags += " -H=windowsgui"
	}
	return flags
}

// COVE_AGENT_SIGN_IDENTITY selects a host keychain signing identity for Darwin
// guest agents. Reuse the identity across upgrades; signing does not grant FDA.
func signAgentBinary(path string) error {
	identity := os.Getenv("COVE_AGENT_SIGN_IDENTITY")
	if identity == "" {
		return codesignAdHoc(path)
	}
	if err := codesign.SignBinary(path, codesign.SignOptions{
		Identity:   identity,
		Identifier: agentLaunchDaemonLabel,
		Force:      true,
	}); err != nil {
		return fmt.Errorf("sign agent with identity %q: %w", identity, err)
	}
	if verbose {
		fmt.Printf("Signed: %s (identity %s)\n", path, identity)
	}
	return nil
}

// codesignAdHoc applies an ad-hoc signature to a Mach-O binary. macOS
// Sequoia and later kill unsigned binaries at exec time via amfid, so
// the guest agent must be signed before being copied into the VM disk.
func codesignAdHoc(path string) error {
	if err := codesign.SignBinary(path, codesign.SignOptions{
		Force: true,
	}); err != nil {
		return err
	}
	if verbose {
		fmt.Printf("Signed: %s (ad-hoc)\n", path)
	}
	return nil
}

// findCoveModuleDir locates the guest agent source. COVE_SRC overrides the
// version used to build Cove, the current module, and the GOPATH checkout.
func findCoveModuleDir() (string, error) {
	if env := os.Getenv("COVE_SRC"); env != "" {
		if _, err := os.Stat(filepath.Join(env, "go.mod")); err == nil {
			return env, nil
		}
		return "", fmt.Errorf("COVE_SRC=%s does not contain go.mod", env)
	}

	if version := coveModuleVersion(); version != "" {
		return downloadCoveModuleDir(version)
	}

	if dir, err := goListModuleDir(""); err == nil {
		return dir, nil
	}

	gopath := os.Getenv("GOPATH")
	if gopath == "" {
		if home, err := os.UserHomeDir(); err == nil {
			gopath = filepath.Join(home, "go")
		}
	}
	for _, name := range []string{"cove", "vz-macos"} {
		if gopath == "" {
			break
		}
		candidate := filepath.Join(gopath, "src", "github.com", "tmc", name)
		if dir, err := goListModuleDir(candidate); err == nil {
			return dir, nil
		}
	}

	return "", fmt.Errorf("cove module not found in working directory, GOPATH, or COVE_SRC")
}

func coveModuleVersion() string {
	info, ok := debug.ReadBuildInfo()
	if !ok || info.Main.Path != "github.com/tmc/cove" || info.Main.Version == "(devel)" {
		return ""
	}
	return info.Main.Version
}

func agentBuildEnv(targetOS, targetArch string, versioned bool) []string {
	env := append(os.Environ(), "CGO_ENABLED=0", "GOOS="+targetOS, "GOARCH="+targetArch)
	if versioned {
		env = append(env, "GOWORK=off")
	}
	return env
}

func downloadCoveModuleDir(version string) (string, error) {
	const module = "github.com/tmc/cove"
	cmd := exec.Command("go", "mod", "download", "-json", module+"@"+version)
	cmd.Env = append(os.Environ(), "GOWORK=off")
	out, err := cmd.Output()
	var result struct {
		Dir   string
		Error string
	}
	if err != nil {
		if json.Unmarshal(out, &result) == nil && result.Error != "" {
			return "", fmt.Errorf("download cove %s: %s", version, result.Error)
		}
		return "", fmt.Errorf("download cove %s: %w", version, err)
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return "", fmt.Errorf("read cove module location: %w", err)
	}
	if _, err := os.Stat(filepath.Join(result.Dir, "cmd", "vz-agent", "main.go")); result.Dir == "" || err != nil {
		return "", fmt.Errorf("cove %s module has no guest agent source", version)
	}
	return result.Dir, nil
}

func goListModuleDir(workingDir string) (string, error) {
	cmd := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/tmc/cove")
	if workingDir != "" {
		cmd.Dir = workingDir
	}
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" {
		return "", fmt.Errorf("empty module dir")
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return "", fmt.Errorf("module dir has no go.mod: %s", dir)
	}
	return dir, nil
}

// provisionAgent provisions the guest agent into the VM, choosing between
// the running-VM (vsock) path and the offline-disk (mount) path automatically.
// Idempotent: if the running VM already has the same agent version, returns
// without rebuilding.
func provisionAgent() error {
	if err := denyAppleAppSandboxHostAccess("provision-agent"); err != nil {
		return err
	}
	target := currentVMSelection()
	if vmName != "" {
		var err error
		target, err = requireExistingVMSelection("provision-agent", vmName)
		if err != nil {
			return err
		}
	}
	return provisionAgentForVM(target)
}

func provisionAgentForVM(target vmSelection) error {
	sock := target.controlSocketPath()
	if isVMRunning(sock) {
		fmt.Println("Updating agent in running VM via vsock...")
		return provisionAgentRunning(sock)
	}
	fmt.Println("Mounting disk for offline injection...")
	return injectAgentOnlyForVM(target)
}

func handleAgentUpgradeCommand(args []string) error {
	fs := flag.NewFlagSet("agent-upgrade", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	vmFlag := fs.String("vm", "", "VM name")
	fs.Usage = func() {
		printAgentUpgradeUsage(os.Stderr)
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: cove agent-upgrade [-vm <name>]")
	}
	target := currentVMSelection()
	name := vmName
	if *vmFlag != "" {
		name = *vmFlag
	}
	if name != "" {
		var err error
		target, err = requireExistingVMSelection("agent-upgrade", name)
		if err != nil {
			return err
		}
	}
	return upgradeAgentForVM(target)
}

func upgradeAgentForVM(target vmSelection) error {
	if windowsQEMUCTLVM(target.Directory) || windowsVZCTLVM(target.Directory) {
		if err := checkWindowsCloneCredentialsReady(target.Directory); err != nil {
			return err
		}
		return upgradeWindowsAgent(target.Directory)
	}
	return upgradeAgentAt(target.controlSocketPath())
}

// provisionAgentRunning provisions the agent into a running VM via the
// existing vsock connection. If the agent is reachable and its version
// matches the host, returns success without rebuilding (fast path). On
// version mismatch it builds, pushes, and restarts the agent in place.
func provisionAgentRunning(sock string) error {
	pingReq := &controlpb.ControlRequest{Type: "agent-ping"}
	resp, err := ctlSendRequest(sock, pingReq, 5*time.Second, "agent-ping")
	if err != nil {
		return fmt.Errorf("agent not reachable on running vm: %w\n  the vm is running but the guest agent is not responding\n  try: cove run -gui (then log in and check /var/log/vz-agent.log)\n  or stop the vm and re-run this command for offline injection", err)
	}
	if resp.Error != "" {
		return fmt.Errorf("agent ping failed: %s", resp.Error)
	}
	guestVer := ""
	if r := resp.GetAgentPing(); r != nil {
		guestVer = r.Version
	}
	hostVer := hostVersion()
	if agentstate.VersionsEqual(hostVer, guestVer) {
		fmt.Printf("Agent already up to date (version %s).\n", guestVer)
		if err := agentstate.MarkVerifiedForSocket(sock, agentstate.SourceProvision); err != nil && verbose {
			fmt.Printf("warning: record guest agent capability: %v\n", err)
		}
		return nil
	}
	fmt.Printf("Agent version %s != host %s, upgrading...\n", guestVer, hostVer)
	return upgradeAgentAt(sock)
}

// injectAgentOnlyForVM mounts the VM disk and injects the vz-agent binary,
// LaunchDaemon plist (port 1024), and LaunchAgent plist (port 1025).
// No user provisioning is performed.
func injectAgentOnlyForVM(target vmSelection) error {
	if err := refuseHardenedMount(target.Directory); err != nil {
		return err
	}
	if err := checkVMNotRunningAt(target.Directory); err != nil {
		return err
	}
	diskPath := target.diskPath()
	if _, err := os.Stat(diskPath); os.IsNotExist(err) {
		linuxDisk := target.linuxDiskPath()
		if _, lerr := os.Stat(linuxDisk); lerr == nil {
			return fmt.Errorf("offline agent inject is not supported for Linux VMs (found %s)\n  Linux VMs install the agent via cloud-init at install time.\n  Options:\n    - Reinstall: cove install -linux\n    - Boot the VM and install the agent over SSH manually\n    - Track the embedded-cidata fix at task #17",
				linuxDisk)
		}
		return fmt.Errorf("disk image not found: %s\nRun 'cove install' first to create a VM", diskPath)
	}

	// In restricted environments (Claude Code, sandboxed shell), we cannot
	// show the macOS authorization dialog, hold a disk mount across user
	// action, or guarantee temp files survive cleanup defers. Build the
	// agent and a self-contained installer script into a stable location
	// the user can re-run by hand, then bail with clear instructions. The
	// generated script does its own mount + copy + detach.
	if restrictedEnvironment() && os.Getuid() != 0 && !helperInstalled() {
		return injectAgentOnlyRestricted(target, diskPath)
	}

	if err := checkDiskNotMounted(diskPath); err != nil {
		return err
	}

	fmt.Println("=== Provisioning Guest Agent ===")

	// Build the agent binary to a temp location first (no disk mount needed).
	tmpBinary := filepath.Join(os.TempDir(), agentBinaryName)
	defer os.Remove(tmpBinary)
	if err := buildAgentBinary(tmpBinary); err != nil {
		return err
	}

	// Write plists to temp locations.
	tmpDaemonPlist := filepath.Join(os.TempDir(), agentLaunchDaemonLabel+".plist")
	defer os.Remove(tmpDaemonPlist)
	if err := os.WriteFile(tmpDaemonPlist, []byte(agentLaunchDaemonPlist), 0644); err != nil {
		return fmt.Errorf("write temp daemon plist: %w", err)
	}
	tmpAgentPlist := filepath.Join(os.TempDir(), agentLaunchAgentLabel+".plist")
	defer os.Remove(tmpAgentPlist)
	if err := os.WriteFile(tmpAgentPlist, []byte(agentLaunchAgentPlist), 0644); err != nil {
		return fmt.Errorf("write temp agent plist: %w", err)
	}

	// Mount the Data volume.
	mountPoint, device, dataPart, err := attachAndMountDataVolume(diskPath)
	if err != nil {
		return fmt.Errorf("mount data volume: %w", err)
	}
	defer detachDiskForPath(device, diskPath)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		fmt.Println("\nInterrupted — detaching disk before exit...")
		detachDiskForPath(device, diskPath)
		os.Exit(1)
	}()
	defer signal.Stop(sigCh)

	binDir := filepath.Join(mountPoint, "usr", "local", "bin")
	binPath := filepath.Join(binDir, agentBinaryName)
	daemonDir := filepath.Join(mountPoint, "Library", "LaunchDaemons")
	agentDir := filepath.Join(mountPoint, "Library", "LaunchAgents")
	daemonPlistPath := filepath.Join(daemonDir, agentLaunchDaemonLabel+".plist")
	agentPlistPath := filepath.Join(agentDir, agentLaunchAgentLabel+".plist")

	legacyPresent := agentLegacyRemovalsPresent(mountPoint)

	if os.Getuid() != 0 {
		fmt.Println()
		fmt.Println("Administrator privileges required to inject the guest agent.")
		fmt.Println()
		fmt.Println("  What this will do:")
		fmt.Printf("    - Copy vz-agent binary to %s (owner: root:wheel)\n", binPath)
		fmt.Printf("    - Write LaunchDaemon plist to %s (owner: root:wheel)\n", daemonPlistPath)
		fmt.Printf("    - Write user agent plist to %s\n", agentPlistPath)
		for _, p := range legacyPresent {
			fmt.Printf("    - Remove obsolete agent plist %s\n", p)
		}
		fmt.Println()
	}

	em := agentInjectManifest(mountPoint, dataPart, tmpBinary, tmpDaemonPlist, tmpAgentPlist)
	if err := runElevated(em, elevationPrompt(
		fmt.Sprintf("Install guest agent into VM %q.", target.elevationLabel()),
	)); err != nil {
		return fmt.Errorf("agent inject: %w", err)
	}

	info, err := os.Stat(binPath)
	if err != nil {
		return fmt.Errorf("stat installed agent binary: %w", err)
	}
	fmt.Printf("Written: %s (%s, %d bytes)\n", binPath, runtime.GOARCH, info.Size())
	fmt.Printf("Written: %s\n", daemonPlistPath)
	fmt.Printf("Written: %s\n", agentPlistPath)
	for _, p := range legacyPresent {
		fmt.Printf("Removed legacy: %s\n", p)
	}

	fmt.Println()
	fmt.Println("=== Agent Provisioning Complete ===")
	fmt.Println("  - vz-agent daemon installed (vsock port 1024, root)")
	fmt.Println("  - vz-agent user agent installed (vsock port 1025, user session)")
	fmt.Printf("Run the VM with: ./cove%s run\n", target.hintFlag())
	if err := agentstate.SetRequested(target.Directory, agentstate.DetectPlatform(target.Directory), true, agentstate.SourceProvision); err != nil {
		fmt.Printf("warning: save guest agent config: %v\n", err)
	}
	return nil
}

// agentInjectManifest builds the privileged operation for offline agent
// injection: install the current binary and plists, then remove every known
// obsolete agent plist from earlier label generations. The removals ride in
// the same manifest as the copies, so legacy artifacts are only dropped when
// the current install supersedes them — if a copy fails, nothing is removed.
func agentInjectManifest(mountPoint, dataPart, tmpBinary, tmpDaemonPlist, tmpAgentPlist string) *elevatedManifest {
	binDir := filepath.Join(mountPoint, "usr", "local", "bin")
	daemonDir := filepath.Join(mountPoint, "Library", "LaunchDaemons")
	agentDir := filepath.Join(mountPoint, "Library", "LaunchAgents")
	return &elevatedManifest{
		RemountOwners: []string{dataPart},
		MkdirAll:      []string{binDir, daemonDir, agentDir},
		CopyFiles: []elevatedCopy{
			{Src: tmpBinary, Dst: filepath.Join(binDir, agentBinaryName), Mode: "0755", Owner: "root:wheel"},
			{Src: tmpDaemonPlist, Dst: filepath.Join(daemonDir, agentLaunchDaemonLabel+".plist"), Mode: "0644", Owner: "root:wheel"},
			{Src: tmpAgentPlist, Dst: filepath.Join(agentDir, agentLaunchAgentLabel+".plist"), Mode: "0644", Owner: "root:wheel"},
		},
		RemoveFiles: agentLegacyRemovals(mountPoint),
	}
}

// injectAgentOnlyRestricted handles agent injection when cove is running in
// a restricted environment (sandboxed shell, no controlling tty for password
// dialog). It builds the agent and writes a self-contained installer script
// into ~/.vz/pending-elevation/<timestamp>/ that the user can re-run by hand
// in a real terminal. The script does its own mount + copy + detach.
func injectAgentOnlyRestricted(target vmSelection, diskPath string) error {
	fmt.Println("=== Provisioning Guest Agent (restricted environment) ===")
	fmt.Println("Detected sandboxed environment; preparing self-contained installer.")

	stagingRoot := filepath.Join(os.Getenv("HOME"), ".vz", "pending-elevation")
	if err := os.MkdirAll(stagingRoot, 0755); err != nil {
		return fmt.Errorf("create staging root: %w", err)
	}
	staging, err := os.MkdirTemp(stagingRoot, "agent-")
	if err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}

	binPath := filepath.Join(staging, agentBinaryName)
	if err := buildAgentBinary(binPath); err != nil {
		return err
	}

	daemonPlistPath := filepath.Join(staging, agentLaunchDaemonLabel+".plist")
	if err := os.WriteFile(daemonPlistPath, []byte(agentLaunchDaemonPlist), 0644); err != nil {
		return fmt.Errorf("write daemon plist: %w", err)
	}
	agentPlistPath := filepath.Join(staging, agentLaunchAgentLabel+".plist")
	if err := os.WriteFile(agentPlistPath, []byte(agentLaunchAgentPlist), 0644); err != nil {
		return fmt.Errorf("write agent plist: %w", err)
	}

	scriptPath := filepath.Join(staging, "install.sh")
	script := fmt.Sprintf(`#!/bin/bash
# cove agent installer — generated for %s
# Run this with sudo. It mounts the VM disk, copies the agent and plists
# with root:wheel ownership, then detaches the disk.
set -euo pipefail

DISK=%q
STAGE=%q

if [ "$(id -u)" != "0" ]; then
  echo "must run as root: sudo bash $0" >&2
  exit 1
fi

# Pre-flight: another process (usually a running cove VM) holding the disk
# will make hdiutil attach fail with a cryptic "Resource temporarily
# unavailable". Name the holder so the user knows what to stop.
HOLDERS=$({ /usr/sbin/lsof -- "$DISK" 2>/dev/null || true; } | /usr/bin/awk 'NR>1 {print $2":"$1}' | sort -u)
if [ -n "$HOLDERS" ]; then
  echo "cannot attach VM disk for offline agent injection: $DISK" >&2
  echo "disk is open by another process:" >&2
  for h in $HOLDERS; do
    pid=${h%%:*}
    cmd=${h#*:}
    elapsed=$(/bin/ps -o etime= -p "$pid" 2>/dev/null | tr -d ' ')
    if [ -n "$elapsed" ]; then
      echo "  pid=$pid cmd=$cmd elapsed=$elapsed" >&2
    else
      echo "  pid=$pid cmd=$cmd" >&2
    fi
  done
  echo >&2
  echo "stop the VM (or kill the cove process) and re-run this script." >&2
  exit 1
fi

# Pre-flight: check for a stale hdiutil attach from a crashed cove. If the
# disk is already attached we cannot safely continue, but detaching might
# clobber live state — tell the user and let them decide.
STALE_NODE=$(/usr/bin/hdiutil info 2>/dev/null | /usr/bin/awk -v d="$DISK" '
  $0 ~ /^image-path/ { path=$0; sub(/^image-path[ \t]*:[ \t]*/, "", path) }
  $1 == "/dev/disk" && path == d { print $1; exit }
  /^\/dev\/disk[0-9]+/ && path == d { print $1; exit }
')
if [ -n "$STALE_NODE" ]; then
  echo "cannot attach VM disk for offline agent injection: $DISK" >&2
  echo "a stale hdiutil attach already exists at $STALE_NODE" >&2
  echo "(probably from a previous crashed cove). If nothing is using it, detach with:" >&2
  echo "  sudo hdiutil detach $STALE_NODE" >&2
  echo "then re-run this script." >&2
  exit 1
fi

echo "==> Attaching disk: $DISK"
if diskutil image attach --help >/dev/null 2>&1; then
  ATTACH=(diskutil image attach --noMount --plist)
  DETACH=(diskutil eject)
else
  ATTACH=(hdiutil attach -nomount -plist)
  DETACH=(hdiutil detach)
fi
ATTACH_OUT=$("${ATTACH[@]}" "$DISK") || {
  echo "attach VM disk for offline agent injection failed ($DISK):" >&2
  echo "$ATTACH_OUT" >&2
  # Re-scan for a stale attach that appeared between pre-flight and attach.
  STALE_NODE=$(/usr/bin/hdiutil info 2>/dev/null | /usr/bin/awk -v d="$DISK" '
    $0 ~ /^image-path/ { path=$0; sub(/^image-path[ \t]*:[ \t]*/, "", path) }
    /^\/dev\/disk[0-9]+/ && path == d { print $1; exit }
  ')
  if [ -n "$STALE_NODE" ]; then
    echo >&2
    echo "stale attach detected at $STALE_NODE — detach with:" >&2
    echo "  sudo hdiutil detach $STALE_NODE" >&2
  fi
  exit 1
}

DEVICE=$(echo "$ATTACH_OUT" | /usr/bin/plutil -convert xml1 -o - - | \
  /usr/bin/awk '/<key>dev-entry<\/key>/{getline; gsub(/.*<string>|<\/string>.*/,""); print; exit}')
if [ -z "${DEVICE:-}" ]; then
  echo "could not determine device node from attach output" >&2
  echo "$ATTACH_OUT" >&2
  exit 1
fi
DEVICE="/dev/${DEVICE#/dev/}"
case "$DEVICE" in
  /dev/disk[0-9]*) ;;
  *) echo "invalid device: $DEVICE" >&2; exit 1 ;;
esac
cleanup() {
  echo "==> Detaching $DEVICE"
  "${DETACH[@]}" "$DEVICE"
}
trap cleanup EXIT

echo "==> Container device: $DEVICE"

# Limit discovery to synthesized containers backed by this image.
CONTAINERS=$(diskutil list | awk -v disk="${DEVICE#/dev/}" '
  /^\/dev\/disk/ { container=$1 }
  $1 == "Physical" && $2 == "Store" && $3 ~ ("^" disk "s[0-9]+$") { print container }
')
DATA_PART=""
for container in $CONTAINERS; do
  DATA_PART=$(diskutil list "$container" | awk '/APFS Volume.*Data/ {print $NF; exit}')
  if [ -n "$DATA_PART" ]; then
    break
  fi
done
if [ -z "$DATA_PART" ]; then
  echo "could not find Data volume in $DEVICE" >&2
  exit 1
fi
echo "==> Data partition: /dev/$DATA_PART"

diskutil mount /dev/"$DATA_PART" >/dev/null
MOUNT=$(diskutil info /dev/"$DATA_PART" | awk -F: '/Mount Point/ {gsub(/^ +/,"",$2); print $2; exit}')
if [ -z "$MOUNT" ]; then
  echo "could not determine mount point for /dev/$DATA_PART" >&2
  exit 1
fi
echo "==> Mount point: $MOUNT"

diskutil enableOwnership /dev/"$DATA_PART"
mount -uo owners /dev/"$DATA_PART"

BIN_DIR="$MOUNT/usr/local/bin"
DAEMON_DIR="$MOUNT/Library/LaunchDaemons"
AGENT_DIR="$MOUNT/Library/LaunchAgents"
mkdir -p "$BIN_DIR" "$DAEMON_DIR" "$AGENT_DIR"

cp "$STAGE/%s" "$BIN_DIR/%s"
chmod 755 "$BIN_DIR/%s"
chown root:wheel "$BIN_DIR/%s"
echo "    wrote $BIN_DIR/%s"

cp "$STAGE/%s" "$DAEMON_DIR/%s"
chmod 644 "$DAEMON_DIR/%s"
chown root:wheel "$DAEMON_DIR/%s"
echo "    wrote $DAEMON_DIR/%s"

cp "$STAGE/%s" "$AGENT_DIR/%s"
chmod 644 "$AGENT_DIR/%s"
chown root:wheel "$AGENT_DIR/%s"
echo "    wrote $AGENT_DIR/%s"

%s
echo
echo "=== Agent injection complete ==="
echo "Boot the VM with: cove%s run"
`,
		target.elevationLabel(),
		diskPath,
		staging,
		agentBinaryName, agentBinaryName, agentBinaryName, agentBinaryName, agentBinaryName,
		agentLaunchDaemonLabel+".plist", agentLaunchDaemonLabel+".plist",
		agentLaunchDaemonLabel+".plist", agentLaunchDaemonLabel+".plist",
		agentLaunchDaemonLabel+".plist",
		agentLaunchAgentLabel+".plist", agentLaunchAgentLabel+".plist",
		agentLaunchAgentLabel+".plist", agentLaunchAgentLabel+".plist",
		agentLaunchAgentLabel+".plist",
		agentLegacyRemoveScript(),
		target.hintFlag(),
	)
	if err := os.WriteFile(scriptPath, []byte(script), 0755); err != nil {
		return fmt.Errorf("write installer script: %w", err)
	}

	if err := agentstate.SetRequested(target.Directory, agentstate.DetectPlatform(target.Directory), true, agentstate.SourceProvision); err != nil && verbose {
		fmt.Printf("warning: save guest agent config: %v\n", err)
	}

	fmt.Println()
	fmt.Println("Cannot complete injection here (no terminal for password dialog).")
	fmt.Println("All build steps done; run this in a real terminal to finish:")
	fmt.Println()
	fmt.Printf("  sudo bash %s\n", scriptPath)
	fmt.Println()
	fmt.Println("The script is self-contained: it mounts the disk, copies the signed")
	fmt.Println("agent + plists with root:wheel ownership, then detaches the disk.")
	fmt.Println()
	fmt.Printf("Staging directory (safe to delete after success): %s\n", staging)
	fmt.Println()
	fmt.Println("To skip this step in the future, install the cove helper once:")
	fmt.Println("  sudo cove helper install")
	return errRestrictedNoElevation
}

// Guest-agent availability polling budget. A cold-booting macOS guest can
// take several minutes to reach launchd's daemon start, so the poll window is
// generous and backs off rather than giving up after a handful of tries.
var (
	agentAvailabilityBootGrace   = 20 * time.Second
	agentAvailabilityWindow      = 8 * time.Minute
	agentAvailabilityMinInterval = 5 * time.Second
	agentAvailabilityMaxInterval = 30 * time.Second
)

// shouldWarnAgentUnavailable reports whether the loud "agent is not running"
// advice should be printed. A VM whose agent was verified at some point in
// the past is assumed to still have it installed: failing to connect now is
// transient (guest still booting, vsock not up yet), not evidence of absence.
func shouldWarnAgentUnavailable(connected, previouslyVerified bool) bool {
	return !connected && !previouslyVerified
}

// checkAgentAvailability runs in the background after VM start. It waits for
// the guest to reach Running state, allows time for the OS to boot, then
// polls for the vz-agent over a multi-minute window with backoff. It returns
// early whenever the VM leaves the Running state.
func checkAgentAvailability(target runtimeAgentAvailabilityTarget) {
	checkAgentAvailabilityContext(context.Background(), target)
}

func checkAgentAvailabilityContext(ctx context.Context, target runtimeAgentAvailabilityTarget) {
	if target == nil {
		return
	}

	// Wait for the VM to reach Running state (up to 60s).
	running := false
	for i := 0; i < 120 && !running; i++ {
		if !agentAvailabilitySleep(ctx, 500*time.Millisecond) {
			return
		}
		state, err := target.currentVMState()
		if err != nil {
			return
		}
		switch state {
		case vz.VZVirtualMachineStateRunning:
			running = true
		case vz.VZVirtualMachineStateStopped, vz.VZVirtualMachineStateError:
			return // VM stopped before we could check
		}
	}
	if !running {
		return
	}

	// Allow time for the guest OS to boot and launchd to start daemons.
	if !agentAvailabilitySleep(ctx, agentAvailabilityBootGrace) {
		return
	}

	deadline := time.Now().Add(agentAvailabilityWindow)
	interval := agentAvailabilityMinInterval
	var lastErr error
	for {
		if _, err := target.getAgent(); err == nil {
			vmDirectory := target.effectiveVMDir()
			if err := agentstate.MarkVerified(vmDirectory, agentstate.DetectPlatform(vmDirectory), agentstate.SourceRuntime, time.Now()); err != nil && verbose {
				fmt.Printf("warning: record guest agent capability: %v\n", err)
			}
			if verbose {
				fmt.Println("Guest agent: connected")
			}
			return
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			break
		}
		// Stop polling as soon as the VM is no longer running.
		state, err := target.currentVMState()
		if err != nil {
			return
		}
		if state != vz.VZVirtualMachineStateRunning && state != vz.VZVirtualMachineStateStarting {
			return
		}
		if !agentAvailabilitySleep(ctx, interval) {
			return
		}
		if interval < agentAvailabilityMaxInterval {
			interval *= 2
			if interval > agentAvailabilityMaxInterval {
				interval = agentAvailabilityMaxInterval
			}
		}
	}

	vmDirectory := target.effectiveVMDir()
	if !shouldWarnAgentUnavailable(false, agentstate.Verified(vmDirectory)) {
		if verbose {
			fmt.Printf("Guest agent: not reachable after %s; it was verified previously, assuming it is still starting (last error: %v)\n",
				agentAvailabilityWindow, lastErr)
		}
		return
	}

	fmt.Println()
	fmt.Printf("Note: vz-agent did not respond within %s of boot.\n", agentAvailabilityWindow)
	fmt.Println("  The agent enables remote command execution, file transfer, and SSH control.")
	fmt.Println("  It has never connected for this VM, so it is likely not installed.")
	fmt.Println()
	exe := "./cove"
	vmFlag := target.vmHintFlag()
	if agentstate.DetectPlatform(vmDirectory) == agentstate.PlatformMacOS {
		fmt.Println("  To fix, stop the VM and re-provision:")
		fmt.Println()
		fmt.Printf("    %s%s provision -user <username> -skip-setup-assistant\n", exe, vmFlag)
		fmt.Println()
		fmt.Println("  Or to provision just the agent:")
	} else {
		fmt.Println("  To fix, stop the VM and provision the agent:")
	}
	fmt.Println()
	fmt.Printf("    %s%s provision-agent\n", exe, vmFlag)
	fmt.Println()
}

// agentAvailabilitySleep sleeps for d, reporting false if ctx was cancelled.
func agentAvailabilitySleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// upgradeAgent builds a new vz-agent binary and deploys it to a running VM
// via the control socket. It copies the binary, restarts the service, and
// verifies the new version is running.
func upgradeAgentAt(sock string) error {
	// Check current agent version.
	pingReq := &controlpb.ControlRequest{Type: "agent-ping"}
	resp, err := ctlSendRequest(sock, pingReq, 5*time.Second, "agent-ping")
	if err != nil {
		return fmt.Errorf("agent not reachable (is the VM running?): %w", err)
	}
	oldVersion := ""
	if r := resp.GetAgentPing(); r != nil {
		oldVersion = r.Version
	}
	fmt.Printf("Current agent version: %s\n", oldVersion)
	guestOS := ""
	infoReq := &controlpb.ControlRequest{Type: "agent-info"}
	if infoResp, err := ctlSendRequest(sock, infoReq, 10*time.Second, "agent-info"); err == nil && infoResp.Error == "" {
		if info := infoResp.GetAgentInfo(); info != nil {
			guestOS = info.GetOs()
		}
	}
	if isWindowsGuestOS(guestOS) {
		return fmt.Errorf("use cove agent-upgrade -vm <name> with a provisioned Windows VM")
	}
	targetOS := agentBuildTargetOS(guestOS)

	// Build new agent binary.
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("upgrade workspace: %w", err)
	}
	workRoot := filepath.Join(home, "tmp", "vz-macos", time.Now().Format("20060102")+"-agent-upgrade")
	if err := os.MkdirAll(workRoot, 0700); err != nil {
		return fmt.Errorf("upgrade workspace: %w", err)
	}
	workDir, err := os.MkdirTemp(workRoot, "cove-agent-upgrade-")
	if err != nil {
		return fmt.Errorf("upgrade workspace: %w", err)
	}
	defer os.RemoveAll(workDir)
	tmpBinary := filepath.Join(workDir, agentBinaryName)
	if err := buildAgentBinaryForOS(tmpBinary, targetOS); err != nil {
		return err
	}

	// Stage through the existing streaming RPC; the installed agent need not
	// implement the newer copy publication helper.
	absPath, _ := filepath.Abs(tmpBinary)
	fmt.Println("Copying agent to guest...")
	cpReq := &controlpb.ControlRequest{
		Type: "agent-upgrade-stage",
		Command: &controlpb.ControlRequest_AgentCp{
			AgentCp: &controlpb.AgentCopyCommand{
				HostPath: absPath,
				ToGuest:  true,
				Mode:     0755,
			},
		},
	}
	resp, err = ctlSendRequest(sock, cpReq, 2*time.Minute, "agent-upgrade-stage")
	if err != nil {
		return fmt.Errorf("copy agent: %w", err)
	}
	if resp.Error != "" {
		return fmt.Errorf("copy agent: %s", resp.Error)
	}
	if !resp.Success || resp.GetAgentFile() == nil {
		return fmt.Errorf("upgrade staging returned no path")
	}
	guestTmpPath := resp.GetAgentFile().Message
	if !filepath.IsAbs(guestTmpPath) || filepath.Base(guestTmpPath) != "vz-agent" || !strings.HasPrefix(filepath.Base(filepath.Dir(guestTmpPath)), "cove-agent-upgrade.") {
		return fmt.Errorf("invalid upgrade stage path")
	}
	defer func() {
		req := &controlpb.ControlRequest{Type: "agent-exec", Command: &controlpb.ControlRequest_AgentExec{AgentExec: &controlpb.AgentExecCommand{Args: []string{"/bin/sh", "-c", `rm -f "$1"; rmdir "$2"`, "cove-upgrade-cleanup", guestTmpPath, filepath.Dir(guestTmpPath)}}}}
		ctlSendRequest(sock, req, 5*time.Second, "agent-exec")
	}()
	fmt.Println("Copied.")

	installReq := &controlpb.ControlRequest{
		Type: "agent-exec",
		Command: &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args: []string{"sh", "-c", guestAgentUpgradeInstallScript(guestTmpPath, "/usr/local/bin/"+agentBinaryName)},
			},
		},
	}
	resp, err = ctlSendRequest(sock, installReq, 30*time.Second, "agent-exec")
	if err != nil {
		return fmt.Errorf("install agent: %w", err)
	}
	if resp.Error != "" {
		return fmt.Errorf("install agent: %s", resp.Error)
	}
	if r := resp.GetAgentExecResult(); r != nil && r.ExitCode != 0 {
		return fmt.Errorf("install agent: %s", strings.TrimSpace(r.Stderr))
	}
	fmt.Println("Installed.")

	if isLinuxGuestOS(guestOS) {
		fmt.Println("Restarting agent daemon (port 1024)...")
		execReq := &controlpb.ControlRequest{
			Type: "agent-exec",
			Command: &controlpb.ControlRequest_AgentExec{
				AgentExec: &controlpb.AgentExecCommand{
					Args: linuxAgentRestartCommand(),
				},
			},
		}
		ctlSendRequest(sock, execReq, 10*time.Second, "agent-exec")
	} else {
		// Restart the user agent (port 1025) before the daemon — once we kickstart
		// the daemon below, the connection drops and we lose the chance to send
		// further commands. The bounce script reads the GUI user's uid from the
		// console owner so it works even when no specific user was provisioned.
		// Both labels are bounced via launchctl kickstart -k.
		fmt.Println("Restarting user agent service (port 1025)...")
		bounceUserAgent := &controlpb.ControlRequest{
			Type: "agent-exec",
			Command: &controlpb.ControlRequest_AgentExec{
				AgentExec: &controlpb.AgentExecCommand{
					Args: []string{
						"sh", "-c",
						fmt.Sprintf(`uid=$(stat -f %%u /dev/console); `+
							`if [ -n "$uid" ] && [ "$uid" != "0" ]; then `+
							`  launchctl kickstart -k "gui/$uid/%s"; `+
							`fi`, agentLaunchAgentLabel),
					},
				},
			},
		}
		userResp, err := ctlSendRequest(sock, bounceUserAgent, 10*time.Second, "agent-exec")
		if err != nil {
			return fmt.Errorf("user agent restart outcome unknown; reconcile service state before retrying: %w", err)
		}
		if !userResp.Success {
			return fmt.Errorf("restart user agent: %s", userResp.Error)
		}
		result := userResp.GetAgentExecResult()
		if result == nil {
			return fmt.Errorf("user agent restart returned no result")
		}
		if result.ExitCode != 0 {
			return fmt.Errorf("restart user agent: exit %d: %s", result.ExitCode, strings.TrimSpace(result.Stderr))
		}

		// Restart the agent daemon via launchctl kickstart.
		fmt.Println("Restarting agent daemon (port 1024)...")
		execReq := &controlpb.ControlRequest{
			Type: "agent-exec",
			Command: &controlpb.ControlRequest_AgentExec{
				AgentExec: &controlpb.AgentExecCommand{
					Args: []string{"launchctl", "kickstart", "-k", "system/" + agentLaunchDaemonLabel},
				},
			},
		}
		// The kickstart kills the agent, so the connection may drop — that's expected.
		ctlSendRequest(sock, execReq, 10*time.Second, "agent-exec")
	}

	// Wait for the service manager to restart the agent.
	fmt.Println("Waiting for new agent...")
	reconnectDeadline := time.Now().Add(agentUpgradeReconnectInitialDelay + agentUpgradeReconnectAttempts*agentUpgradeReconnectDelay)
	time.Sleep(agentUpgradeReconnectInitialDelay)

	// Reconnect: the old vsock connection is dead, force a new one.
	connectReq := &controlpb.ControlRequest{Type: "agent-connect"}
	var connected bool
	for attempt := 0; attempt < agentUpgradeReconnectAttempts; attempt++ {
		remaining := time.Until(reconnectDeadline)
		if remaining <= 0 {
			break
		}
		resp, err = ctlSendRequestUntil(sock, connectReq, agentUpgradeReconnectTimeout, "agent-connect", reconnectDeadline)
		if err == nil && resp.Error == "" {
			connected = true
			break
		}
		fmt.Printf("  reconnect attempt %d...\n", attempt+1)
		if remaining := time.Until(reconnectDeadline); remaining > 0 {
			time.Sleep(min(agentUpgradeReconnectDelay, remaining))
		}
	}
	if !connected {
		return fmt.Errorf("%s", agentUpgradeReconnectTimeoutMessage())
	}

	resp, err = ctlSendRequest(sock, pingReq, 10*time.Second, "agent-ping")
	if err != nil {
		return fmt.Errorf("agent ping unavailable after upgrade; reconcile installed version and process state with read-only checks before another upgrade: %w", err)
	}
	if resp.Error != "" {
		return fmt.Errorf("agent ping failed: %s", resp.Error)
	}
	newVersion := ""
	if r := resp.GetAgentPing(); r != nil {
		newVersion = r.Version
	}
	if err := agentstate.MarkVerifiedForSocket(sock, agentstate.SourceUpgrade); err != nil && verbose {
		fmt.Printf("warning: record guest agent capability: %v\n", err)
	}
	fmt.Printf("Upgraded: %s → %s\n", oldVersion, newVersion)
	return nil
}

func upgradeWindowsAgent(vmDir string) error {
	var address, userAddress string
	var daemonPort, userPort int
	if windowsVZCTLVM(vmDir) {
		var resolver windowsVZGuestResolver
		ip, err := resolver.Resolve(vmDir)
		if err != nil {
			return err
		}
		daemonPort, userPort = windowsVZAgentPort("daemon"), windowsVZAgentPort("user")
		address = net.JoinHostPort(ip, strconv.Itoa(daemonPort))
		userAddress = net.JoinHostPort(ip, strconv.Itoa(userPort))
		registerQEMUAgentAddressVMDir(address, vmDir)
		registerQEMUAgentAddressVMDir(userAddress, vmDir)
	} else {
		address = qemuAgentAddressForVMDir(vmDir)
		userAddress = qemuUserAgentAddressForVMDir(vmDir)
		meta := qemuMetadataForVMDir(vmDir)
		daemonPort, userPort = meta.AgentGuestPort, meta.UserAgentGuestPort
	}
	if address == "" || userAddress == "" {
		return fmt.Errorf("windows upgrade requires both agent endpoints")
	}
	daemonToken, err := qemuAgentTokenForVMDir(vmDir, false)
	if err != nil {
		return err
	}
	userToken, err := qemuAgentTokenForVMDir(vmDir, true)
	if err != nil {
		return err
	}
	if daemonToken == "" || userToken == "" || daemonToken == userToken {
		return fmt.Errorf("windows upgrade requires distinct agent tokens")
	}
	checks, err := windowsAgentTLSChecks(vmDir)
	if err != nil {
		return err
	}
	oldVersion, err := qemuAgentPing(address, time.Minute)
	if err != nil {
		return fmt.Errorf("agent not reachable (is the Windows VM running?): %w", err)
	}
	oldSHA := ""
	if info, err := qemuAgentInfo(address, 10*time.Second); err == nil {
		oldSHA = info.GetAgentSha256()
	}
	fmt.Printf("Current agent version: %s\n", oldVersion)

	dir, err := os.MkdirTemp("", "cove-upgrade-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	tmpBinary := filepath.Join(dir, agentBinaryName+".exe")
	if err := buildAgentBinaryForOS(tmpBinary, "windows"); err != nil {
		return err
	}

	const staging = `C:\Windows\System32\config\systemprofile\`
	guestTmpPath := fmt.Sprintf("%svz-agent-upgrade-%d.tmp", staging, time.Now().UnixNano())
	digest, err := fileSHA256(tmpBinary)
	if err != nil {
		return err
	}
	fmt.Println("Copying Windows agent to guest...")
	client, err := qemuAgentClient(address)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	err = copyWindowsAgentToGuest(ctx, client, tmpBinary, guestTmpPath, 0644)
	cancel()
	client.Close()
	if err != nil {
		return fmt.Errorf("copy agent: %w", err)
	}
	fmt.Println("Copied.")

	daemonTokenTmpPath := staging + "cove-daemon.token.new"
	userTokenTmpPath := staging + "cove-user.token.new"
	if err := qemuAgentWriteFile(address, daemonTokenTmpPath, []byte(daemonToken+"\n"), 0600); err != nil {
		return fmt.Errorf("write daemon auth token: %w", err)
	}
	if err := qemuAgentWriteFile(address, userTokenTmpPath, []byte(userToken+"\n"), 0600); err != nil {
		return fmt.Errorf("write user auth token: %w", err)
	}

	scriptPath := staging + "upgrade-vz-agent.ps1"
	upgradeScript := windowsAgentUpgradeScript(guestTmpPath, daemonTokenTmpPath, userTokenTmpPath, daemonPort, userPort, checks, digest)
	if err := qemuAgentWriteFile(address, scriptPath, []byte(upgradeScript), 0644); err != nil {
		return fmt.Errorf("write upgrade script: %w", err)
	}
	fmt.Println("Installing and restarting Windows agent scheduled tasks...")
	_, _, exitCode, err := qemuAgentExecStream(
		vzscriptConfig{qemuAgentAddress: address},
		windowsStartPowerShellScriptCommand(scriptPath),
		3*time.Minute,
		nil,
		nil,
	)
	if err != nil {
		// The detached installer may have outlived the RPC. Never launch it twice.
		fmt.Printf("Launcher response lost (%v). Checking installation...\n", err)
	} else if exitCode != 0 {
		return fmt.Errorf("start upgrade script exited with code %d", exitCode)
	}

	fmt.Println("Waiting for new Windows agent daemon...")
	time.Sleep(agentUpgradeReconnectInitialDelay)
	info, err := waitWindowsQEMUAgentVersion(address, guestTmpPath, digest)
	if err != nil {
		return fmt.Errorf("windows upgrade outcome unknown; check the guest upgrade log and both tasks before retrying: %w", err)
	}
	if err := waitWindowsUserAgentAfterUpgrade(userAddress); err != nil {
		return fmt.Errorf("new daemon verified, check the interactive task before retrying: %w", err)
	}
	fmt.Printf("Upgraded: %s (%s) → %s (%s)\n", oldVersion, oldSHA, info.GetAgentVersion(), info.GetAgentSha256())
	return nil
}

func copyWindowsAgentToGuest(ctx context.Context, client *agentstate.AgentClient, hostPath, guestPath string, mode os.FileMode) error {
	if err := client.CopyToGuest(ctx, hostPath, guestPath, mode); err == nil {
		return nil
	} else {
		fmt.Printf("streaming copy failed (%v); retrying with chunked writes...\n", err)
	}
	return copyWindowsQEMUAgentToGuestChunked(ctx, client, hostPath, guestPath, mode)
}

func copyWindowsQEMUAgentToGuestChunked(ctx context.Context, client *agentstate.AgentClient, hostPath, guestPath string, mode os.FileMode) error {
	f, err := os.Open(hostPath)
	if err != nil {
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if err := client.WriteFile(ctx, guestPath, nil, uint32(mode)); err != nil {
		return fmt.Errorf("truncate guest file: %w", err)
	}

	buf := make([]byte, 512*1024)
	var sent int64
	start := time.Now()
	lastLog := start
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if err := client.AppendFile(ctx, guestPath, buf[:n], uint32(mode)); err != nil {
				return fmt.Errorf("append guest file: %w", err)
			}
			sent += int64(n)
			if now := time.Now(); now.Sub(lastLog) >= 3*time.Second {
				fmt.Printf("  copied %d/%d bytes in %s\n", sent, info.Size(), now.Sub(start).Round(time.Second))
				lastLog = now
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read local: %w", err)
		}
	}
	fmt.Printf("  copied %d bytes in %s\n", sent, time.Since(start).Round(time.Second))
	return nil
}

func qemuAgentInfo(address string, timeout time.Duration) (*agentpb.InfoResponse, error) {
	client, err := qemuAgentClient(address)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return client.Info(ctx)
}

func waitWindowsQEMUAgentVersion(address, expected, digest string) (*agentpb.InfoResponse, error) {
	var lastErr error
	for attempt := 0; attempt < agentUpgradeReconnectAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(agentUpgradeReconnectDelay)
		}
		info, err := checkWindowsUpgrade(address, expected, digest)
		if err == nil {
			return info, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func checkWindowsUpgrade(address, expected, digest string) (*agentpb.InfoResponse, error) {
	client, err := qemuAgentClient(address)
	if err != nil {
		return nil, err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), agentUpgradeReconnectTimeout)
	defer cancel()
	marker, err := client.ReadFile(ctx, `C:\Windows\System32\config\systemprofile\cove-upgrade.done`)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(marker)) != expected {
		return nil, fmt.Errorf("upgrade script has not confirmed installation")
	}
	info, err := client.Info(ctx)
	if err != nil {
		return nil, err
	}
	if !windowsAgentDigestMatches(info.GetAgentSha256(), digest) {
		return nil, fmt.Errorf("running daemon checksum does not match staged binary")
	}
	return info, nil
}

// vz-agent reports the first 12 hex digits of its executable's SHA-256.
func windowsAgentDigestMatches(reported, digest string) bool {
	return len(digest) == 64 && len(reported) == 12 && strings.HasPrefix(digest, reported)
}

func waitWindowsUserAgentAfterUpgrade(address string) error {
	if strings.TrimSpace(address) == "" {
		return nil
	}
	probe := []string{"cmd.exe", "/c", "echo ok"}
	var lastErr error
	for attempt := 0; attempt < agentUpgradeReconnectAttempts; attempt++ {
		stdout, stderr, exitCode, err := qemuUserAgentExec(address, probe, nil, agentUpgradeReconnectTimeout)
		if err == nil && exitCode == 0 && strings.TrimSpace(stdout) == "ok" {
			return nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("user agent probe exited with code %d: %s", exitCode, strings.TrimSpace(stderr))
		}
		fmt.Printf("  user-agent reconnect attempt %d...\n", attempt+1)
		time.Sleep(agentUpgradeReconnectDelay)
	}
	return fmt.Errorf("windows user agent did not reconnect after upgrade: %w", lastErr)
}

func windowsStartPowerShellScriptCommand(scriptPath string) []string {
	script := fmt.Sprintf(`Start-Process -FilePath powershell.exe -WindowStyle Hidden -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-File','%s')`, psSingleQuote(scriptPath))
	return []string{"powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script}
}

// Verify the installed pairs before stopping either task. Private keys stay in place.
func windowsAgentTLSChecks(vmDir string) (string, error) {
	var checks strings.Builder
	var previous string
	for _, role := range []wintransport.AgentRole{wintransport.AgentRoleDaemon, wintransport.AgentRoleUser} {
		cert, key := wintransport.AgentTLSPaths(vmDir, role)
		pair, err := tls.LoadX509KeyPair(cert, key)
		if err != nil {
			return "", fmt.Errorf("verify %s agent TLS files before upgrade: %w", role, err)
		}
		now := time.Now()
		if pair.Leaf == nil || now.Before(pair.Leaf.NotBefore) || now.After(pair.Leaf.NotAfter) {
			return "", fmt.Errorf("renew %s agent TLS certificate before upgrade", role)
		}
		if string(pair.Leaf.RawSubjectPublicKeyInfo) == previous {
			return "", fmt.Errorf("windows agent roles must use separate TLS keys")
		}
		previous = string(pair.Leaf.RawSubjectPublicKeyInfo)
		for _, path := range []string{cert, key} {
			digest, err := fileSHA256(path)
			if err != nil {
				return "", err
			}
			fmt.Fprintf(&checks, `if ((Get-FileHash -LiteralPath (Join-Path $Root '%s') -Algorithm SHA256).Hash -ne '%s') { throw 'verify installed %s TLS files before upgrading' }
`, filepath.Base(path), digest, role)
		}
	}
	return checks.String(), nil
}

func windowsAgentUpgradeScript(newPath, daemonTokenNewPath, userTokenNewPath string, daemonPort, userPort int, checks, digest string) string {
	if daemonPort == 0 {
		daemonPort = agentstate.DaemonPort
	}
	if userPort == 0 {
		userPort = agentstate.UserPort
	}
	return fmt.Sprintf(`$ErrorActionPreference = 'Stop'
$Root = 'C:\ProgramData\cove'
$Agent = Join-Path $Root 'vz-agent.exe'
$New = '%s'
$DaemonTokenNew = '%s'
$UserTokenNew = '%s'
$DaemonToken = Join-Path $Root 'agent-daemon.token'
$UserToken = Join-Path $Root 'agent-user.token'
$DaemonCert = Join-Path $Root 'agent-daemon.crt'
$DaemonKey = Join-Path $Root 'agent-daemon.key'
$UserCert = Join-Path $Root 'agent-user.crt'
$UserKey = Join-Path $Root 'agent-user.key'
%s
if ((Get-FileHash -LiteralPath $New -Algorithm SHA256).Hash -ne '%s') { throw 'agent binary checksum mismatch' }
$Log = Join-Path $Root 'upgrade-vz-agent.log'
try { Start-Transcript -Path $Log -Force | Out-Null } catch {}
$TaskUser = (Get-ScheduledTask -TaskName 'cove-vz-agent-user').Principal.UserId
if (-not $TaskUser) { throw 'missing interactive user' }
if ($TaskUser -match '^S-1-') {
  $TaskUser = ([System.Security.Principal.SecurityIdentifier]$TaskUser).Translate([System.Security.Principal.NTAccount]).Value
}
$UserPrincipal = New-ScheduledTaskPrincipal -UserId $TaskUser -LogonType Interactive -RunLevel Limited
& icacls.exe $New /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' "${TaskUser}:(RX)" | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'cannot grant user agent execute access' }
& icacls.exe $DaemonTokenNew /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'cannot protect daemon token' }
& icacls.exe $UserTokenNew /inheritance:r /grant:r '*S-1-5-18:(F)' '*S-1-5-32-544:(F)' "${TaskUser}:(R)" | Out-Null
if ($LASTEXITCODE -ne 0) { throw 'cannot protect user token' }
Start-Sleep -Seconds 2
try { Stop-ScheduledTask -TaskName 'cove-vz-agent-user' -ErrorAction SilentlyContinue | Out-Null } catch {}
try { Stop-ScheduledTask -TaskName 'cove-vz-agent' -ErrorAction SilentlyContinue | Out-Null } catch {}
$Installed = $false
for ($i = 0; $i -lt 20; $i++) {
  try {
    Move-Item -Force $New $Agent
    $Installed = $true
    break
  } catch {
    Start-Sleep -Seconds 1
  }
}
if (-not $Installed) {
  throw "failed to install $Agent from $New"
}
Move-Item -Force $DaemonTokenNew $DaemonToken
Move-Item -Force $UserTokenNew $UserToken
$DaemonArg = '-mode daemon -tcp-listen 0.0.0.0:%d -auth-token-file "' + $DaemonToken + '" -tls-cert-file "' + $DaemonCert + '" -tls-key-file "' + $DaemonKey + '"'
$UserArg = '-mode agent -tcp-listen 0.0.0.0:%d -auth-token-file "' + $UserToken + '" -tls-cert-file "' + $UserCert + '" -tls-key-file "' + $UserKey + '"'
$Action = New-ScheduledTaskAction -Execute $Agent -Argument $DaemonArg
Set-ScheduledTask -TaskName 'cove-vz-agent' -Action $Action | Out-Null
$UserAction = New-ScheduledTaskAction -Execute $Agent -Argument $UserArg
Set-ScheduledTask -TaskName 'cove-vz-agent-user' -Action $UserAction -Principal $UserPrincipal | Out-Null
Start-ScheduledTask -TaskName 'cove-vz-agent' -ErrorAction Stop
Start-ScheduledTask -TaskName 'cove-vz-agent-user' -ErrorAction Stop
Set-Content -LiteralPath (Join-Path $PSScriptRoot 'cove-upgrade.done') -Value $New -Encoding ASCII
try { Stop-Transcript | Out-Null } catch {}
`, psSingleQuote(newPath), psSingleQuote(daemonTokenNewPath), psSingleQuote(userTokenNewPath), checks, digest, daemonPort, userPort)
}

func psSingleQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}

func agentUpgradeReconnectTimeoutMessage() string {
	window := agentUpgradeReconnectInitialDelay + agentUpgradeReconnectAttempts*agentUpgradeReconnectDelay
	return fmt.Sprintf("agent installed and restart requested, but agent did not reconnect within %ds (at most %d reconnects); upgrade outcome is unknown; reconcile installed version and agent process state with read-only checks and cove ctl agent-ping; do not repeat agent-upgrade until the previous outcome is established", int(window/time.Second), agentUpgradeReconnectAttempts)
}

func linuxAgentUpgradeRestartScript() string {
	return strings.Join([]string{
		"set -eu",
		"if command -v systemd-run >/dev/null 2>&1; then",
		"  systemd-run --unit=vz-agent-upgrade-restart --collect --on-active=1s /bin/systemctl restart vz-agent >/tmp/vz-agent-upgrade-restart.log 2>&1 && exit 0",
		"fi",
		"(sleep 1; systemctl restart vz-agent) >/tmp/vz-agent-upgrade-restart.log 2>&1 &",
	}, "\n")
}

func guestAgentUpgradeInstallScript(tmpPath, destPath string) string {
	return strings.Join([]string{
		"set -eu",
		"tmp=" + shellQuote(tmpPath),
		"dest=" + shellQuote(destPath),
		"chmod 755 \"$tmp\"",
		"chown root:root \"$tmp\" 2>/dev/null || chown root:wheel \"$tmp\" 2>/dev/null || true",
		"mv -f \"$tmp\" \"$dest\"",
		"chmod 755 \"$dest\"",
	}, "\n")
}

func linuxAgentRestartCommand() []string {
	return []string{"sh", "-lc", `cat >/tmp/cove-restart-vz-agent.sh <<'EOF'
#!/bin/sh
set -u
sleep 1
if command -v systemctl >/dev/null 2>&1 && systemctl list-unit-files vz-agent.service >/dev/null 2>&1; then
	exec systemctl restart vz-agent
fi
if command -v rc-service >/dev/null 2>&1 && test -x /etc/init.d/vz-agent; then
	rc-service vz-agent stop || pkill -KILL -x vz-agent || true
	rc-service vz-agent zap >/dev/null 2>&1 || true
	exec rc-service vz-agent start
fi
pkill -KILL -x vz-agent || true
exec /usr/local/bin/vz-agent -mode daemon >/var/log/vz-agent.log 2>&1
EOF
chmod 755 /tmp/cove-restart-vz-agent.sh
nohup /tmp/cove-restart-vz-agent.sh >/tmp/cove-restart-vz-agent.log 2>&1 &
`}
}

func isLinuxGuestOS(osVersion string) bool {
	osVersion = strings.ToLower(osVersion)
	return strings.Contains(osVersion, "linux") ||
		strings.Contains(osVersion, "alpine") ||
		strings.Contains(osVersion, "ubuntu") ||
		strings.Contains(osVersion, "debian") ||
		strings.Contains(osVersion, "fedora")
}

func isWindowsGuestOS(osVersion string) bool {
	osVersion = strings.ToLower(osVersion)
	return strings.Contains(osVersion, "windows") ||
		strings.Contains(osVersion, "win32")
}

func agentBuildTargetOS(guestOS string) string {
	if isWindowsGuestOS(guestOS) {
		return "windows"
	}
	if isLinuxGuestOS(guestOS) {
		return "linux"
	}
	return "darwin"
}
