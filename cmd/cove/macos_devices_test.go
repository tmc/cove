package main

import (
	"testing"

	macosconfig "github.com/tmc/apple/x/vzkit/macosconfig"
	"github.com/tmc/cove/internal/vmrun"
)

// TestPlanMacOSDevices checks the macOS device plan over sandbox levels,
// -hardened and -runtime-profile, then checks that the device config and
// the real VirtioFS and vzkit devices built from it follow the plan.
// The CLI rejects -hardened with strict or host-containment; those rows
// pin the plan's answer for a HostConfig built some other way.
func TestPlanMacOSDevices(t *testing.T) {
	isolateHardenedTestHome(t)
	resetHardenedGlobals(t)
	dir := t.TempDir()

	type devs = runDevices
	tests := []struct {
		name      string
		hc        vmrun.HostConfig
		clipboard bool
		want      macOSDevicePlan
	}{
		{"unset", vmrun.HostConfig{}, true, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true, Socket: true, SharedFolders: true}, true, true, true, true}},
		{"unset hardened", vmrun.HostConfig{Hardened: true}, true, macOSDevicePlan{
			devs{MemoryBalloon: true, Socket: true}, true, true, true, true}},
		{"default", vmrun.HostConfig{SandboxLevel: "default"}, true, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true, Socket: true, SharedFolders: true}, true, true, true, true}},
		{"default hardened", vmrun.HostConfig{SandboxLevel: "default", Hardened: true}, true, macOSDevicePlan{
			devs{MemoryBalloon: true, Socket: true}, true, true, true, true}},
		{"minimal", vmrun.HostConfig{SandboxLevel: "minimal"}, true, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true, Socket: true}, true, true, true, true}},
		{"minimal hardened", vmrun.HostConfig{SandboxLevel: "minimal", Hardened: true}, true, macOSDevicePlan{
			devs{MemoryBalloon: true, Socket: true}, true, true, true, true}},
		{"strict", vmrun.HostConfig{SandboxLevel: "strict"}, true, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true}, true, true, true, true}},
		{"strict hardened", vmrun.HostConfig{SandboxLevel: "strict", Hardened: true}, true, macOSDevicePlan{
			devs{MemoryBalloon: true}, true, true, true, true}},
		{"host-containment level", vmrun.HostConfig{SandboxLevel: "host-containment"}, true, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true}, true, true, true, true}},
		{"host-containment level hardened", vmrun.HostConfig{SandboxLevel: "host-containment", Hardened: true}, true, macOSDevicePlan{
			devs{MemoryBalloon: true}, true, true, true, true}},
		{"host-containment flag", vmrun.HostConfig{HostContainment: true}, true, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true}, true, true, true, true}},
		{"host-containment flag hardened", vmrun.HostConfig{HostContainment: true, Hardened: true}, true, macOSDevicePlan{
			devs{MemoryBalloon: true}, true, true, true, true}},
		{"default no clipboard", vmrun.HostConfig{SandboxLevel: "default"}, false, macOSDevicePlan{
			devs{USBController: true, MemoryBalloon: true, Socket: true, SharedFolders: true}, true, true, false, true}},
		{"runtime profile minimal", vmrun.HostConfig{RuntimeProfile: "minimal"}, true, macOSDevicePlan{}},
		{"runtime profile minimal hardened", vmrun.HostConfig{RuntimeProfile: "minimal", SandboxLevel: "minimal", Hardened: true}, true, macOSDevicePlan{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := vmrunRunConfig(vmrun.GuestMacOS)
			rc.EnableClipboard = tt.clipboard
			hc := tt.hc
			hc.VMDir = dir

			got := planMacOSDevices(rc, hc)
			if got != tt.want {
				t.Fatalf("planMacOSDevices() = %+v, want %+v", got, tt.want)
			}

			cfg := macOSDeviceConfig(vmrun.DevicePlan{CPUCount: 2, MemoryGB: 4}, got, macosconfig.Network{})
			if cfg.USBController != tt.want.USBController || cfg.MemoryBalloon != tt.want.MemoryBalloon || cfg.Socket != tt.want.Socket {
				t.Errorf("macOSDeviceConfig() usb=%v balloon=%v socket=%v, want %v %v %v",
					cfg.USBController, cfg.MemoryBalloon, cfg.Socket,
					tt.want.USBController, tt.want.MemoryBalloon, tt.want.Socket)
			}
			config, err := macosconfig.Build(cfg)
			if err != nil {
				t.Fatalf("macosconfig.Build() error = %v", err)
			}
			wantBuilt := builtDevices{}
			if tt.want.Socket {
				wantBuilt.sockets = 1
			}
			if tt.want.USBController {
				wantBuilt.usb = 1
			}
			if gotBuilt := countBuiltDevices(config); gotBuilt != wantBuilt {
				t.Errorf("built devices = %+v, want %+v", gotBuilt, wantBuilt)
			}

			shares := len(macOSDirectorySharingDevices(got, dir))
			wantShares := 0
			if tt.want.SharedFolders {
				wantShares = 1
			}
			if shares != wantShares {
				t.Errorf("macOSDirectorySharingDevices() = %d devices, want %d", shares, wantShares)
			}
		})
	}
}

func TestBootLoginCredentialsForRun(t *testing.T) {
	dir := t.TempDir()
	cached := loginScreenCredentials{Username: "alice", Password: "secret"}
	if err := writeLoginScreenCredentialsCache(dir, cached); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		headless   bool
		hardened   bool
		diskExists bool
		want       loginScreenCredentials
	}{
		{"gui", false, false, true, cached},
		{"hardened", false, true, true, loginScreenCredentials{}},
		{"headless", true, false, true, loginScreenCredentials{}},
		{"new disk", false, false, false, loginScreenCredentials{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := vmrun.RunConfig{Headless: tt.headless}
			hc := vmrun.HostConfig{Hardened: tt.hardened}
			if got := bootLoginCredentialsForRun(rc, hc, tt.diskExists, dir, ""); got != tt.want {
				t.Errorf("bootLoginCredentialsForRun() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
