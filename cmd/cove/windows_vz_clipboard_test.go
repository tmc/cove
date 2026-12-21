package main

import (
	"testing"

	vz "github.com/tmc/apple/virtualization"
)

func TestWindowsVZClipboardPort(t *testing.T) {
	old := enableClipboard
	t.Cleanup(func() { enableClipboard = old })
	for _, tt := range []struct {
		name, topology string
		enabled        bool
		want           int
	}{
		{"enabled", "full", true, 1},
		{"disabled", "full", false, 0},
		{"minimal", "minimal", true, 0},
		{"probe", "probe", true, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("COVE_WINDOWS_MEDIA_TOPOLOGY", tt.topology)
			enableClipboard = tt.enabled
			config, err := buildWindowsBaseConfigurationForTest(t)
			if err != nil {
				t.Fatal(err)
			}
			devices := config.ConsoleDevices()
			if len(devices) != tt.want {
				t.Fatalf("console devices = %d, want %d", len(devices), tt.want)
			}
			if tt.want == 0 {
				return
			}
			console := vz.VZVirtioConsoleDeviceConfigurationFromID(devices[0].GetID())
			port := console.Ports().ObjectAtIndexedSubscript(0)
			if port == nil || port.Name() != vz.GetVZSpiceAgentPortAttachmentClass().SpiceAgentPortName() {
				t.Fatal("missing SPICE agent port")
			}
			attachment := port.Attachment()
			if attachment == nil || !vz.VZSpiceAgentPortAttachmentFromID(attachment.GetID()).SharesClipboard() {
				t.Fatal("SPICE clipboard sharing disabled")
			}
		})
	}
}
