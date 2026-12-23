package main

import (
	"os"
	"path/filepath"
	"testing"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/cove/internal/vmrun"
)

type builtDevices struct {
	sockets, usb, shares int
}

func countBuiltDevices(config vz.VZVirtualMachineConfiguration) builtDevices {
	return builtDevices{
		sockets: len(config.SocketDevices()),
		usb:     len(config.UsbControllers()),
		shares:  len(config.DirectorySharingDevices()),
	}
}

// TestBuildLinuxVMConfigurationFollowsPolicy builds real Linux VM
// configurations, without booting, and counts the optional devices.
func TestBuildLinuxVMConfigurationFollowsPolicy(t *testing.T) {
	isolateHardenedTestHome(t)
	resetHardenedGlobals(t)
	saveGlobals(t, &vmDir, &usbDevices)
	dir := t.TempDir()
	vmDir = dir
	disk := filepath.Join(dir, "linux-disk.img")
	if err := os.WriteFile(disk, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		hc   vmrun.HostConfig
		want builtDevices
	}{
		{"default", vmrun.HostConfig{}, builtDevices{sockets: 1, usb: 1, shares: 1}},
		{"minimal", vmrun.HostConfig{SandboxLevel: "minimal"}, builtDevices{sockets: 1, usb: 1}},
		{"strict", vmrun.HostConfig{SandboxLevel: "strict"}, builtDevices{usb: 1}},
		{"hardened", vmrun.HostConfig{SandboxLevel: "minimal", Hardened: true}, builtDevices{sockets: 1}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := vmrunRunConfig(vmrun.GuestLinux)
			rc.CPUCount, rc.MemoryGB = 2, 4
			rc.DiskPath = disk
			rc.EnableRosetta = false
			rc.SerialOutput = "none"
			hc := tt.hc
			hc.VMDir = dir
			config, err := buildLinuxVMConfigurationWithConfig(rc, hc, disk)
			if err != nil {
				t.Fatalf("buildLinuxVMConfigurationWithConfig() error = %v", err)
			}
			if got := countBuiltDevices(config); got != tt.want {
				t.Fatalf("devices = %+v, want %+v", got, tt.want)
			}
		})
	}
}
