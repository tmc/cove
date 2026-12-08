package main

import (
	"fmt"

	vz "github.com/tmc/apple/virtualization"
	audiox "github.com/tmc/apple/x/vzkit/audio"
	displayx "github.com/tmc/apple/x/vzkit/display"
	macosconfig "github.com/tmc/apple/x/vzkit/macosconfig"
	"github.com/tmc/cove/internal/vmrun"
)

// macOSDevicePlan is the set of optional devices a macOS run attaches.
// buildVMConfigurationWithConfig translates it into Virtualization
// objects and makes no device decisions of its own.
type macOSDevicePlan struct {
	runDevices
	USBStorage bool // -usb mass-storage devices
	Serial     bool // serial console
	Clipboard  bool // SPICE clipboard console
	Volumes    bool // -v VirtioFS mounts
}

// planMacOSDevices decides which optional devices a macOS run attaches.
func planMacOSDevices(rc vmrun.RunConfig, hc vmrun.HostConfig) macOSDevicePlan {
	full := hc.RuntimeProfile != "minimal"
	return macOSDevicePlan{
		runDevices: planRunDevices(hc, vmrun.GuestMacOS),
		USBStorage: full,
		Serial:     full,
		Clipboard:  full && rc.EnableClipboard,
		Volumes:    full,
	}
}

// macOSDeviceConfig returns the vzkit device configuration for plan and
// devices.
func macOSDeviceConfig(plan vmrun.DevicePlan, devices macOSDevicePlan, network macosconfig.Network) macosconfig.Config {
	var audio *audiox.Config
	if plan.Audio.Enabled {
		audio = &audiox.Config{
			InputEnabled:  plan.Audio.HostInput,
			OutputEnabled: plan.Audio.HostOutput,
		}
	}
	displays := make([]displayx.Config, 0, len(plan.Display))
	for _, d := range plan.Display {
		displays = append(displays, displayx.Config{Width: d.Width, Height: d.Height, PPI: d.PPI})
	}
	return macosconfig.Config{
		CPUCount:      plan.CPUCount,
		MemoryGB:      plan.MemoryGB,
		Display:       displays,
		Network:       network,
		Audio:         audio,
		Keyboard:      true,
		Pointing:      true,
		Entropy:       true,
		USBController: devices.USBController,
		MemoryBalloon: devices.MemoryBalloon,
		Socket:        devices.Socket,
	}
}

// macOSDirectorySharingDevices returns the VirtioFS devices for a macOS
// run: the -v volumes and, if devices allows it, the dedicated device
// for toolbar-managed shared folders that the GUI hot-swaps at runtime.
func macOSDirectorySharingDevices(devices macOSDevicePlan, vmDir string) []vz.VZVirtioFileSystemDeviceConfiguration {
	if !devices.Volumes {
		if len(getEffectiveVolumes()) > 0 || len(LoadSharedFolders(vmDir)) > 0 {
			fmt.Println("warning: ignoring shared folders/volumes with -runtime-profile minimal")
		}
		return nil
	}
	var configs []vz.VZVirtioFileSystemDeviceConfiguration
	if volumes := getEffectiveVolumes(); len(volumes) > 0 {
		volumeConfigs, err := createVolumeConfigs(volumes)
		if err != nil {
			fmt.Printf("warning: volume config: %v\n", err)
		} else {
			configs = append(configs, volumeConfigs...)
		}
	}
	if devices.SharedFolders {
		sharedFoldersDevice := createSharedFoldersDevice(LoadSharedFolders(vmDir))
		if sharedFoldersDevice.ID != 0 {
			configs = append(configs, sharedFoldersDevice)
		}
	}
	return configs
}
