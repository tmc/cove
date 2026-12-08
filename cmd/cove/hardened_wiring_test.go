package main

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

// saveGlobals restores each pointed-to package variable when t ends.
func saveGlobals(t *testing.T, ptrs ...any) {
	t.Helper()
	for _, p := range ptrs {
		v := reflect.ValueOf(p).Elem()
		old := reflect.New(v.Type()).Elem()
		old.Set(v)
		t.Cleanup(func() { v.Set(old) })
	}
}

// resetHardenedGlobals saves every global that applySandboxDefaults
// reads or writes and sets them to their flag defaults.
func resetHardenedGlobals(t *testing.T) {
	t.Helper()
	saveGlobals(t,
		&hardenedRun, &fromDiskSnapshot, &sandboxLevel, &hostContainment,
		&networkMode, &disposableMode, &rollbackSnapshotName, &skipResume,
		&enableClipboard, &enableRosetta, &autoMountVolumes, &autoUpgradeAgent,
		&proxySandboxLevel, &proxyURL, &volumes, &shareDir, &usbDevices,
		&blockDevices, &startupPortForwards, &runHTTPAddr, &vncAddress,
		&vncBonjourService, &gdbAddress, &provisionUser, &ephemeralForkParent,
		&flagWasSet, &diskPath, &serialOutput, &pprofAddr,
		&ipswPath, &forceInstall, &forceDFU, &windowsMode, &linuxMode,
	)
	windowsMode = false
	linuxMode = false
	t.Setenv("VZMAC_PPROF", "")
	hardenedRun = false
	fromDiskSnapshot = ""
	sandboxLevel = ""
	hostContainment = false
	networkMode = "nat"
	disposableMode = false
	rollbackSnapshotName = ""
	skipResume = false
	enableClipboard = true
	enableRosetta = true
	autoMountVolumes = true
	autoUpgradeAgent = true
	proxyURL = ""
	volumes = nil
	shareDir = ""
	usbDevices = nil
	blockDevices = nil
	startupPortForwards = nil
	runHTTPAddr = ""
	vncAddress = ""
	vncBonjourService = ""
	gdbAddress = ""
	provisionUser = ""
	ephemeralForkParent = ""
	diskPath = ""
	serialOutput = "stdout"
	pprofAddr = ""
	ipswPath = ""
	forceInstall = false
	forceDFU = false
	setExplicitFlags(t)
}

// setExplicitFlags makes flagWasSet report exactly the named flags.
func setExplicitFlags(t *testing.T, names ...string) {
	t.Helper()
	set := make(map[string]bool)
	for _, n := range names {
		set[n] = true
	}
	flagWasSet = func(name string) bool { return set[name] }
}

// TestHardenedRunConfigWiring drives -hardened through the real chain
// from flag globals to the RunConfig the lifecycle consumes.
func TestHardenedRunConfigWiring(t *testing.T) {
	isolateHardenedTestHome(t)
	resetHardenedGlobals(t)
	hardenedRun = true

	if err := applySandboxDefaults(); err != nil {
		t.Fatalf("applySandboxDefaults() error = %v", err)
	}
	cfg := currentRunConfig()
	if !cfg.Hardened {
		t.Error("cfg.Hardened = false, want true")
	}
	if !cfg.Disposable || cfg.RollbackSnapshot != "" {
		t.Errorf("cfg.Disposable = %v, RollbackSnapshot = %q; want true, empty", cfg.Disposable, cfg.RollbackSnapshot)
	}
	if !cfg.VMRun.SkipResume {
		t.Error("cfg.VMRun.SkipResume = false, want true")
	}
	if cfg.VMRun.NetworkMode != "none" {
		t.Errorf("cfg.VMRun.NetworkMode = %q, want none", cfg.VMRun.NetworkMode)
	}
	if cfg.VMRun.SandboxLevel != "minimal" || cfg.VMHost.SandboxLevel != "minimal" {
		t.Errorf("sandbox level run=%q host=%q, want minimal", cfg.VMRun.SandboxLevel, cfg.VMHost.SandboxLevel)
	}
	if cfg.VMRun.EnableClipboard {
		t.Error("cfg.VMRun.EnableClipboard = true, want false")
	}
}

// TestApplyHardenedRunRejectsFlags sets each run flag global together
// with -hardened and checks that applyHardenedRun names it.
func TestApplyHardenedRunRejectsFlags(t *testing.T) {
	tests := []struct {
		name     string
		explicit []string
		setup    func()
		want     string
	}{
		{"network", []string{"network"}, func() { networkMode = "nat" }, "-network nat"},
		{"net alias", []string{"net"}, func() { networkMode = "bridged" }, "-network bridged"},
		{"vol", nil, func() { volumes = volumeSlice{{HostPath: "/src", Tag: "src"}} }, "-vol"},
		{"share-dir", nil, func() { shareDir = "/src" }, "-share-dir"},
		{"usb", nil, func() { usbDevices = USBStorageSlice{{Path: "/u.img"}} }, "-usb"},
		{"block", nil, func() { blockDevices = blockDeviceSlice{{Path: "/dev/rdisk9"}} }, "-block"},
		{"port-forward", nil, func() { startupPortForwards = portForwardSpecs{{HostPort: 8080, GuestPort: 80}} }, "-port-forward"},
		{"proxy", nil, func() { proxyURL = "http://proxy:3128" }, "-proxy"},
		{"http", nil, func() { runHTTPAddr = ":7777" }, "-http"},
		{"vnc", nil, func() { vncAddress = ":5901" }, "-vnc"},
		{"vnc-bonjour", nil, func() { vncBonjourService = "cove" }, "-vnc"},
		{"gdb", nil, func() { gdbAddress = ":1234" }, "-gdb"},
		{"clipboard", []string{"clipboard"}, func() { enableClipboard = true }, "-clipboard"},
		{"provision-user", nil, func() { provisionUser = "me" }, "-provision-user"},
		{"fork-from", nil, func() { ephemeralForkParent = "base" }, "-fork-from"},
		{"snapshot name", nil, func() { fromDiskSnapshot = "../x" }, "snapshot name"},
		{"sandbox-level off", nil, func() { sandboxLevel = "off" }, "-sandbox-level off"},
		{"sandbox-level strict", nil, func() { sandboxLevel = "strict" }, "-sandbox-level strict removes it"},
		{"host-containment", nil, func() { hostContainment = true }, "-host-containment removes it"},
		{"strict and host-containment", nil, func() { sandboxLevel = "strict"; hostContainment = true }, "conflicts"},
		{"disk", nil, func() { diskPath = "/Users/x/other.img" }, "-disk"},
		{"serial path", []string{"serial"}, func() { serialOutput = "/tmp/serial.log" }, "-serial <path>"},
		{"rosetta", []string{"rosetta"}, func() { enableRosetta = true }, "-rosetta"},
		{"pprof", nil, func() { pprofAddr = "6060" }, "-pprof"},
		{"pprof env", nil, func() { os.Setenv("VZMAC_PPROF", "6060") }, "VZMAC_PPROF"},
		{"ipsw", nil, func() { ipswPath = "/r.ipsw" }, "-ipsw"},
		{"force", nil, func() { forceInstall = true }, "-force"},
		{"force-dfu", nil, func() { forceDFU = true }, "-force-dfu"},
		{"windows", nil, func() { windowsMode = true }, "-hardened supports macOS and Linux guests, not windows"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetHardenedGlobals(t)
			hardenedRun = true
			setExplicitFlags(t, tt.explicit...)
			tt.setup()
			err := applyHardenedRun()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("applyHardenedRun() error = %v, want %q", err, tt.want)
			}
		})
	}
}

// TestApplyHardenedRunImplicitDefaults checks that defaults which are
// not explicit flags are forced off rather than rejected.
func TestApplyHardenedRunImplicitDefaults(t *testing.T) {
	resetHardenedGlobals(t)
	hardenedRun = true
	networkMode = "nat"    // default, not explicit
	enableClipboard = true // default, not explicit
	if err := applyHardenedRun(); err != nil {
		t.Fatalf("applyHardenedRun() error = %v", err)
	}
	if networkMode != "none" || enableClipboard || enableRosetta || serialOutput != "none" {
		t.Fatalf("network=%q clipboard=%v rosetta=%v serial=%q, want none false false none",
			networkMode, enableClipboard, enableRosetta, serialOutput)
	}
}
