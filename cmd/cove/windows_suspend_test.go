package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	controlpb "github.com/tmc/cove/proto/controlpb"
)

func TestWindowsSuspendAndSnapshotGating(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "windows-disk.img"), []byte("disk"), 0600); err != nil {
		t.Fatal(err)
	}
	s := NewControlServerWithVMDir(filepath.Join(dir, "control.sock"), dir)

	for _, action := range []string{"save", "restore"} {
		resp := s.handleSnapshotCommand(&controlpb.SnapshotCommand{Action: action, Name: "s1"})
		if resp.Success || !strings.Contains(resp.Error, "not supported for Windows VMs") {
			t.Fatalf("handleSnapshotCommand(%s) = %+v, want unsupported Windows error", action, resp)
		}
	}

	features := controlCapabilityFeatures(true, false, true)
	for _, key := range []string{"snapshots", "pitSnapshots", "suspend"} {
		if features[key] {
			t.Fatalf("controlCapabilityFeatures(windows)[%q] = true, want false", key)
		}
	}

	cmds := controlCapabilityCommands(false, true)
	for _, cmd := range cmds {
		if cmd == "snapshot" || cmd == "pit" {
			t.Fatalf("controlCapabilityCommands(windows) unexpectedly advertised %q", cmd)
		}
	}

	macFeatures := controlCapabilityFeatures(true, false, false)
	if !macFeatures["snapshots"] || !macFeatures["pitSnapshots"] || !macFeatures["suspend"] {
		t.Fatalf("macOS features unexpectedly disabled: %+v", macFeatures)
	}
}
