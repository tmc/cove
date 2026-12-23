package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/cove/internal/vmconfig"
)

// SandboxLevel selects an isolation policy for a VM run.
type SandboxLevel string

const (
	// SandboxLevelUnset means no sandbox policy is applied.
	SandboxLevelUnset SandboxLevel = ""
	// SandboxLevelMinimal keeps guest communication available but blocks host
	// sharing defaults and saved host-sharing state.
	SandboxLevelMinimal SandboxLevel = "minimal"
	// SandboxLevelStrict is the strongest policy. It blocks host sharing,
	// proxying, Rosetta, and vsock.
	SandboxLevelStrict SandboxLevel = "strict"
	// SandboxLevelHostContainment fails closed for host-escape features.
	SandboxLevelHostContainment SandboxLevel = "host-containment"
)

// ParseSandboxLevel parses a sandbox level string.
func ParseSandboxLevel(s string) (SandboxLevel, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "none", "off", "disabled", "default":
		return SandboxLevelUnset, nil
	case string(SandboxLevelMinimal):
		return SandboxLevelMinimal, nil
	case string(SandboxLevelStrict):
		return SandboxLevelStrict, nil
	case string(SandboxLevelHostContainment), "containment", "contained":
		return SandboxLevelHostContainment, nil
	default:
		return SandboxLevelUnset, fmt.Errorf("unknown sandbox level %q (use minimal, strict, or host-containment)", s)
	}
}

// SandboxPolicy describes the effective run policy for a VM.
type SandboxPolicy struct {
	Level SandboxLevel
}

// NewSandboxPolicy parses and validates a sandbox policy from text.
func NewSandboxPolicy(level string) (SandboxPolicy, error) {
	parsed, err := ParseSandboxLevel(level)
	if err != nil {
		return SandboxPolicy{}, err
	}
	return SandboxPolicy{Level: parsed}, nil
}

func currentSandboxPolicy() (SandboxPolicy, error) {
	level := sandboxLevel
	if hostContainment {
		parsed, err := ParseSandboxLevel(level)
		if err != nil {
			return SandboxPolicy{}, err
		}
		if parsed != SandboxLevelUnset && parsed != SandboxLevelHostContainment {
			return SandboxPolicy{}, fmt.Errorf("-host-containment conflicts with -sandbox-level %s", parsed)
		}
		level = string(SandboxLevelHostContainment)
	}
	return NewSandboxPolicy(level)
}

// Active reports whether any sandbox policy is in effect.
func (p SandboxPolicy) Active() bool {
	return p.Level == SandboxLevelMinimal || p.Level == SandboxLevelStrict || p.Level == SandboxLevelHostContainment
}

// Strict reports whether the strongest sandbox policy is in effect.
func (p SandboxPolicy) Strict() bool {
	return p.Level == SandboxLevelStrict || p.Level == SandboxLevelHostContainment
}

// HostContainment reports whether fail-closed host containment is in effect.
func (p SandboxPolicy) HostContainment() bool {
	return p.Level == SandboxLevelHostContainment
}

// AllowsVolumes reports whether host volume mounts are permitted.
func (p SandboxPolicy) AllowsVolumes() bool {
	return !p.Active()
}

// AllowsSharedFolders reports whether persisted GUI shared folders are permitted.
func (p SandboxPolicy) AllowsSharedFolders() bool {
	return !p.Active()
}

// AllowsVsock reports whether the guest should keep a vsock device.
func (p SandboxPolicy) AllowsVsock() bool {
	return !p.Strict()
}

// AllowsRosetta reports whether Rosetta should be enabled for Linux guests.
func (p SandboxPolicy) AllowsRosetta() bool {
	return !p.Strict()
}

// AllowsProxy reports whether guest proxy configuration is allowed.
func (p SandboxPolicy) AllowsProxy() bool {
	return !p.Strict()
}

// AllowsClipboard reports whether host/guest clipboard sharing is permitted.
func (p SandboxPolicy) AllowsClipboard() bool {
	return !p.Active()
}

// AllowsVNC reports whether a host VNC listener is permitted.
func (p SandboxPolicy) AllowsVNC() bool {
	return !p.HostContainment()
}

// AllowsDebugStub reports whether a host debugger listener is permitted.
func (p SandboxPolicy) AllowsDebugStub() bool {
	return !p.HostContainment()
}

// AllowsHTTP reports whether the per-VM host HTTP listener is permitted.
func (p SandboxPolicy) AllowsHTTP() bool {
	return !p.HostContainment()
}

// AllowsAgentProvision reports whether the host may auto-provision the guest agent.
func (p SandboxPolicy) AllowsAgentProvision() bool {
	return !p.Active()
}

// AllowsAgentUpgrade reports whether the host may auto-upgrade the guest agent.
func (p SandboxPolicy) AllowsAgentUpgrade() bool {
	return !p.Active()
}

// EffectiveNetworkMode returns the effective network mode for the policy.
//
// If explicit is false, the requested mode is treated as the current default
// rather than a user override.
func (p SandboxPolicy) EffectiveNetworkMode(requested string, explicit bool) (string, error) {
	requested = strings.ToLower(strings.TrimSpace(requested))

	switch p.Level {
	case SandboxLevelUnset:
		if requested == "" {
			return "nat", nil
		}
		return requested, nil
	case SandboxLevelMinimal:
		if explicit {
			if requested == "" {
				return "none", nil
			}
			return requested, nil
		}
		return "none", nil
	case SandboxLevelStrict, SandboxLevelHostContainment:
		if explicit && requested != "" && requested != "none" {
			return "", fmt.Errorf("-sandbox-level %s does not allow -network %q; use minimal for network access", p.Level, requested)
		}
		return "none", nil
	default:
		return "", fmt.Errorf("unknown sandbox level %q", p.Level)
	}
}

// EffectiveVolumes returns the volume mounts that should be applied.
func (p SandboxPolicy) EffectiveVolumes(cli, saved []vmconfig.VolumeMount) []vmconfig.VolumeMount {
	if !p.AllowsVolumes() {
		return nil
	}
	if len(cli) > 0 {
		return cloneVolumeMounts(cli)
	}
	return cloneVolumeMounts(saved)
}

// EffectiveSharedFolders returns the GUI shared folders that should be applied.
func (p SandboxPolicy) EffectiveSharedFolders(saved []SharedFolderEntry) []SharedFolderEntry {
	if !p.AllowsSharedFolders() {
		return nil
	}
	return cloneSharedFolderEntries(saved)
}

// EffectiveVsock reports whether the vsock device should remain present.
func (p SandboxPolicy) EffectiveVsock(requested bool) bool {
	if !requested {
		return false
	}
	return p.AllowsVsock()
}

// EffectiveRosetta reports whether Rosetta should remain enabled.
func (p SandboxPolicy) EffectiveRosetta(requested bool) bool {
	if !requested {
		return false
	}
	return p.AllowsRosetta()
}

// EffectiveProxy reports whether guest proxy configuration should be allowed.
func (p SandboxPolicy) EffectiveProxy(requested bool) bool {
	if !requested {
		return false
	}
	return p.AllowsProxy()
}

// EffectiveAgentUpgrade reports whether auto-upgrade should remain enabled.
func (p SandboxPolicy) EffectiveAgentUpgrade(requested bool) bool {
	if !requested {
		return false
	}
	return p.AllowsAgentUpgrade()
}

// effectiveSandboxPolicy returns the current sandbox policy and never
// fails. applySandboxDefaults rejects a bad policy at startup; if the
// globals later hold one anyway, it resolves to host-containment, the
// most restrictive level, so every helper below fails closed.
func effectiveSandboxPolicy() SandboxPolicy {
	policy, err := currentSandboxPolicy()
	if err != nil {
		return SandboxPolicy{Level: SandboxLevelHostContainment}
	}
	return policy
}

func sandboxActive() bool {
	return effectiveSandboxPolicy().Active()
}

func sandboxAllowsVsock() bool {
	return effectiveSandboxPolicy().AllowsVsock()
}

func sandboxAllowsAgentProvision() bool {
	return effectiveSandboxPolicy().AllowsAgentProvision()
}

func sandboxAllowsAgentUpgrade() bool {
	return effectiveSandboxPolicy().EffectiveAgentUpgrade(autoUpgradeAgent)
}

func applySandboxDefaults() error {
	if err := applyAppleAppSandboxGuards(); err != nil {
		return err
	}
	if err := applyHardenedRun(); err != nil {
		return err
	}
	policy, err := currentSandboxPolicy()
	if err != nil {
		return err
	}
	proxySandboxLevel = sandboxLevel
	if !policy.Active() {
		return nil
	}

	if windowsSharedDirFlag != "" {
		return fmt.Errorf("-sandbox-level %s does not allow -windows-shared-dir", policy.Level)
	}
	if len(volumes) > 0 || strings.TrimSpace(shareDir) != "" {
		return fmt.Errorf("-sandbox-level %s does not allow -vol or -share-dir", policy.Level)
	}
	if !policy.AllowsProxy() && strings.TrimSpace(proxyURL) != "" {
		return fmt.Errorf("-sandbox-level %s does not allow -proxy; use minimal or omit -proxy", policy.Level)
	}
	if !policy.AllowsVsock() && len(startupPortForwards) > 0 {
		return fmt.Errorf("-sandbox-level %s does not allow -port-forward; use minimal or omit -port-forward", policy.Level)
	}
	if !policy.AllowsRosetta() && enableRosetta && flagWasSet("rosetta") {
		return fmt.Errorf("-sandbox-level %s does not allow -rosetta", policy.Level)
	}
	if !policy.AllowsClipboard() && enableClipboard && flagWasSet("clipboard") {
		return fmt.Errorf("-sandbox-level %s does not allow -clipboard", policy.Level)
	}
	if !policy.AllowsVNC() && vncEnabled() {
		return fmt.Errorf("-sandbox-level %s does not allow -vnc or -vnc-bonjour", policy.Level)
	}
	if !policy.AllowsDebugStub() && debugStubEnabled() {
		return fmt.Errorf("-sandbox-level %s does not allow -gdb", policy.Level)
	}
	if !policy.AllowsHTTP() && strings.TrimSpace(runHTTPAddr) != "" {
		return fmt.Errorf("-sandbox-level %s does not allow -http", policy.Level)
	}

	effectiveNetwork, err := policy.EffectiveNetworkMode(networkMode, flagWasSet("network") || flagWasSet("net"))
	if err != nil {
		return err
	}
	networkMode = effectiveNetwork
	enableClipboard = false
	autoMountVolumes = false
	autoUpgradeAgent = policy.EffectiveAgentUpgrade(autoUpgradeAgent)
	if !policy.AllowsRosetta() {
		enableRosetta = false
	}
	return nil
}

func applyAppleAppSandboxGuards() error {
	if !appleAppSandboxActive() {
		return nil
	}
	for _, volume := range volumes {
		if err := requireAppleAppSandboxDirectoryGrant("-vol", volume.HostPath); err != nil {
			return err
		}
	}
	if err := requireAppleAppSandboxDirectoryGrant("-share-dir", shareDir); err != nil {
		return err
	}
	if len(usbDevices) > 0 {
		return denyAppleAppSandboxHostAccess("-usb")
	}
	if len(blockDevices) > 0 {
		return denyAppleAppSandboxHostAccess("-block")
	}
	if err := requireAppleAppSandboxMediaGrant("-ipsw", ipswPath, "ipsw"); err != nil {
		return err
	}
	if err := requireAppleAppSandboxMediaGrant("-iso", isoPath, "iso"); err != nil {
		return err
	}
	for _, path := range []struct {
		flag  string
		value string
	}{
		{"-disk", diskPath},
		{"-kernel", kernelPath},
		{"-initrd", initrdPath},
		{"-pcap", pcapPath},
	} {
		if strings.TrimSpace(path.value) != "" {
			return denyAppleAppSandboxHostAccess(path.flag)
		}
	}
	return nil
}

func requireAppleAppSandboxDirectoryGrant(flagName, rawPath string) error {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return nil
	}
	abs, err := filepath.Abs(rawPath)
	if err != nil {
		return fmt.Errorf("%s: resolve path: %w", flagName, err)
	}
	storePath, err := defaultSecurityBookmarkStorePath()
	if err != nil {
		return err
	}
	key := "dir:" + abs
	access, err := resolveSecurityBookmarkAccessFromStore(storePath, key)
	if err != nil {
		return powerboxGrantRequiredKind("read directory", key, "host-dir", storePath)
	}
	defer access.Stop()
	info, err := os.Stat(access.Path)
	if err != nil {
		return fmt.Errorf("stat bookmark %s: %w", key, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("bookmark %s resolved to non-directory path: %s", key, access.Path)
	}
	return nil
}

func requireAppleAppSandboxMediaGrant(flagName, rawPath, kind string) error {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return nil
	}
	path := rawPath
	switch kind {
	case "ipsw":
		src, err := parseIPSWSource(rawPath)
		if err != nil {
			return fmt.Errorf("%s: %w", flagName, err)
		}
		if src.IsURL {
			return nil
		}
		path = src.Path
	case "iso":
		if isURL(rawPath) {
			return nil
		}
	default:
		return fmt.Errorf("unknown media grant kind %q", kind)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("%s: resolve path: %w", flagName, err)
	}
	storePath, err := defaultSecurityBookmarkStorePath()
	if err != nil {
		return err
	}
	key := kind + ":" + abs
	access, err := resolveSecurityBookmarkAccessFromStore(storePath, key)
	if err != nil {
		return powerboxGrantRequiredKind("read media", key, kind, storePath)
	}
	defer access.Stop()
	if !powerboxFileExtensionAllowed(access.Path, []string{kind}) {
		return fmt.Errorf("bookmark %s resolved to unsupported media path: %s", key, access.Path)
	}
	return nil
}

func checkRuntimeHostDevice(action string) error {
	policy, err := currentSandboxPolicy()
	if err != nil {
		return err
	}
	if policy.Active() || hardenedRun {
		return fmt.Errorf("%s is disabled for sandboxed VMs", action)
	}
	return denyAppleAppSandboxHostAccess(action)
}

// sharedFoldersDeviceAllowed reports whether a run attaches the
// shared-folders VirtioFS device. The device lets the GUI and control
// socket add host folders while the guest runs, so a sandboxed run,
// which never permits shared folders, must not carry it.
func sharedFoldersDeviceAllowed() bool {
	policy, err := currentSandboxPolicy()
	return err == nil && policy.AllowsSharedFolders()
}

func effectiveSharedFolders(vmDirectory string) []SharedFolderEntry {
	return effectiveSandboxPolicy().EffectiveSharedFolders(LoadSharedFolders(vmDirectory))
}

func sharedFolderCommandBlocked(args []string) bool {
	if (!sandboxActive() && !appleAppSandboxActive()) || len(args) == 0 {
		return false
	}
	switch args[0] {
	case "list", "status", "mount", "help", "-h", "--help":
		return false
	default:
		return true
	}
}

// flagWasSet reports whether the named flag was set on the command
// line. It is a variable so tests can mark flags explicit without
// visiting flag.CommandLine, which stays set for the whole test binary.
var flagWasSet = func(name string) bool {
	seen := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			seen = true
		}
	})
	return seen
}

func cloneVolumeMounts(in []vmconfig.VolumeMount) []vmconfig.VolumeMount {
	if len(in) == 0 {
		return nil
	}
	out := make([]vmconfig.VolumeMount, len(in))
	copy(out, in)
	return out
}

func cloneSharedFolderEntries(in []SharedFolderEntry) []SharedFolderEntry {
	if len(in) == 0 {
		return nil
	}
	out := make([]SharedFolderEntry, len(in))
	copy(out, in)
	return out
}
