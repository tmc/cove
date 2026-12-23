package main

import "github.com/tmc/cove/internal/vmrun"

// runDevices is the set of optional devices a run attaches.
type runDevices struct {
	USBController bool // XHCI controller; carries -usb and runtime USB attach
	MemoryBalloon bool
	Socket        bool // vsock; carries the guest agent and cove exec
	SharedFolders bool // the VirtioFS device the GUI and socket hot-swap
	Rosetta       bool // Linux Rosetta share, if also requested
}

// planRunDevices decides which optional devices a run attaches. Both
// VM builders use it so that the device topology follows the run's
// policy rather than the runtime profile alone.
func planRunDevices(hc vmrun.HostConfig, guest vmrun.GuestOS) runDevices {
	policy := hostSandboxPolicy(hc)
	// -runtime-profile minimal trims macOS devices; it is not a policy.
	full := guest != vmrun.GuestMacOS || hc.RuntimeProfile != "minimal"
	return runDevices{
		USBController: full && !hc.Hardened,
		MemoryBalloon: full,
		Socket:        full && policy.AllowsVsock(),
		SharedFolders: full && policy.AllowsSharedFolders(),
		Rosetta:       guest == vmrun.GuestLinux && policy.AllowsRosetta(),
	}
}

// hostSandboxPolicy returns the sandbox policy recorded in hc. It never
// fails: a level it cannot parse resolves to host-containment, the most
// restrictive level.
func hostSandboxPolicy(hc vmrun.HostConfig) SandboxPolicy {
	if hc.HostContainment {
		return SandboxPolicy{Level: SandboxLevelHostContainment}
	}
	level, err := ParseSandboxLevel(hc.SandboxLevel)
	if err != nil {
		return SandboxPolicy{Level: SandboxLevelHostContainment}
	}
	if hc.Hardened && level == SandboxLevelUnset {
		level = SandboxLevelMinimal
	}
	return SandboxPolicy{Level: level}
}

// bootLoginCredentialsEnabled reports whether the login watchdog may
// load cached plaintext credentials for this run.
func bootLoginCredentialsEnabled(rc vmrun.RunConfig, hc vmrun.HostConfig, diskExists bool) bool {
	return !rc.Headless && diskExists && !hc.Hardened
}
