package main

import (
	"testing"

	"github.com/tmc/cove/internal/vmrun"
)

func TestPlanRunDevices(t *testing.T) {
	all := runDevices{USBController: true, MemoryBalloon: true, Socket: true, SharedFolders: true}
	tests := []struct {
		name  string
		hc    vmrun.HostConfig
		guest vmrun.GuestOS
		want  runDevices
	}{
		{"macos default", vmrun.HostConfig{SandboxLevel: "default"}, vmrun.GuestMacOS, all},
		{"macos minimal", vmrun.HostConfig{SandboxLevel: "minimal"}, vmrun.GuestMacOS,
			runDevices{USBController: true, MemoryBalloon: true, Socket: true}},
		{"macos strict", vmrun.HostConfig{SandboxLevel: "strict"}, vmrun.GuestMacOS,
			runDevices{USBController: true, MemoryBalloon: true}},
		{"macos host containment", vmrun.HostConfig{HostContainment: true}, vmrun.GuestMacOS,
			runDevices{USBController: true, MemoryBalloon: true}},
		{"macos hardened", vmrun.HostConfig{SandboxLevel: "minimal", Hardened: true}, vmrun.GuestMacOS,
			runDevices{MemoryBalloon: true, Socket: true}},
		{"macos hardened without level", vmrun.HostConfig{Hardened: true}, vmrun.GuestMacOS,
			runDevices{MemoryBalloon: true, Socket: true}},
		{"macos runtime profile minimal", vmrun.HostConfig{RuntimeProfile: "minimal"}, vmrun.GuestMacOS, runDevices{}},
		{"macos bad level fails closed", vmrun.HostConfig{SandboxLevel: "bogus"}, vmrun.GuestMacOS,
			runDevices{USBController: true, MemoryBalloon: true}},
		{"linux default", vmrun.HostConfig{}, vmrun.GuestLinux,
			runDevices{USBController: true, MemoryBalloon: true, Socket: true, SharedFolders: true, Rosetta: true}},
		{"linux runtime profile minimal is macos only", vmrun.HostConfig{RuntimeProfile: "minimal"}, vmrun.GuestLinux,
			runDevices{USBController: true, MemoryBalloon: true, Socket: true, SharedFolders: true, Rosetta: true}},
		{"linux minimal", vmrun.HostConfig{SandboxLevel: "minimal"}, vmrun.GuestLinux,
			runDevices{USBController: true, MemoryBalloon: true, Socket: true, Rosetta: true}},
		{"linux strict", vmrun.HostConfig{SandboxLevel: "strict"}, vmrun.GuestLinux,
			runDevices{USBController: true, MemoryBalloon: true}},
		{"linux hardened", vmrun.HostConfig{SandboxLevel: "minimal", Hardened: true}, vmrun.GuestLinux,
			runDevices{MemoryBalloon: true, Socket: true, Rosetta: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := planRunDevices(tt.hc, tt.guest); got != tt.want {
				t.Fatalf("planRunDevices() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestHostConfigSandboxedMatchesPolicy keeps vmrun's level parsing,
// which gates the host microphone, in step with ParseSandboxLevel.
func TestHostConfigSandboxedMatchesPolicy(t *testing.T) {
	for _, level := range []string{"", "none", "off", "OFF", "disabled", "default", "minimal", "strict", "host-containment", "containment", "contained", "bogus"} {
		hc := vmrun.HostConfig{SandboxLevel: level}
		if got, want := hc.Sandboxed(), hostSandboxPolicy(hc).Active(); got != want {
			t.Errorf("HostConfig{SandboxLevel: %q}.Sandboxed() = %v, policy active = %v", level, got, want)
		}
	}
}

func TestHardenedRunDevicesWiring(t *testing.T) {
	isolateHardenedTestHome(t)
	resetHardenedGlobals(t)
	hardenedRun = true
	if err := applySandboxDefaults(); err != nil {
		t.Fatalf("applySandboxDefaults() error = %v", err)
	}
	cfg := currentRunConfig()
	want := runDevices{MemoryBalloon: true, Socket: true}
	if got := planRunDevices(cfg.VMHost, vmrun.GuestMacOS); got != want {
		t.Errorf("macOS devices = %+v, want %+v", got, want)
	}
	if got := bootLoginCredentialsEnabled(cfg.VMRun, cfg.VMHost, true); got {
		t.Error("bootLoginCredentialsEnabled() = true for a hardened run")
	}
	cfg.VMRun.OS = vmrun.GuestMacOS
	cfg.VMHost.VMDir = t.TempDir()
	plan, err := vmrun.Plan(cfg.VMRun, cfg.VMHost)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Audio.HostInput {
		t.Error("hardened macOS plan has host audio input")
	}
}

func TestBootLoginCredentialsEnabled(t *testing.T) {
	tests := []struct {
		headless, diskExists, hardened, want bool
	}{
		{false, true, false, true},
		{false, true, true, false},
		{true, true, false, false},
		{false, false, false, false},
	}
	for _, tt := range tests {
		got := bootLoginCredentialsEnabled(vmrun.RunConfig{Headless: tt.headless}, vmrun.HostConfig{Hardened: tt.hardened}, tt.diskExists)
		if got != tt.want {
			t.Errorf("bootLoginCredentialsEnabled(headless=%v, disk=%v, hardened=%v) = %v, want %v",
				tt.headless, tt.diskExists, tt.hardened, got, tt.want)
		}
	}
}
