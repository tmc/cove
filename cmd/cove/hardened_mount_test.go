package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestHostMountRefusesHardenedVM checks that every host-side command
// that mounts a VM's disk refuses a VM that ran under -hardened, before
// it attaches anything.
func TestHostMountRefusesHardenedVM(t *testing.T) {
	isolateHardenedTestHome(t)
	oldAttach := attachAndMountDataVolumeHook
	t.Cleanup(func() { attachAndMountDataVolumeHook = oldAttach })
	var attached bool
	attachAndMountDataVolumeHook = func(string) (string, string, string, error) {
		attached = true
		return "", "", "", errors.New("attached")
	}

	tests := []struct {
		name string
		run  func(target vmSelection) error
	}{
		{"inject and provision", func(target vmSelection) error { return applyProvisioningFilesForVMForce(target, true) }},
		{"verify", func(target vmSelection) error { return verifyStoppedForVM(target, false, false) }},
		{"inject-agent", injectAgentOnlyForVM},
		{"reset-password", func(target vmSelection) error {
			sock := filepath.Join(target.Directory, "none.sock")
			return ctlResetPasswordForVM(target, sock, time.Second, "u", "p")
		}},
		{"mount helper", func(target vmSelection) error {
			_, _, _, err := attachAndMountDataVolume(filepath.Join(target.Directory, "disk.img"))
			return err
		}},
		{"linux attach", func(target vmSelection) error {
			_, err := attachLinuxDiskReadOnly(filepath.Join(target.Directory, "linux-disk.img"))
			return err
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			writeHardenedFixture(t, dir)
			if err := os.WriteFile(filepath.Join(dir, hardenedMarkerFile), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			attached = false
			err := tt.run(vmSelection{Directory: dir, Name: "clone"})
			if attached {
				t.Fatal("attached the disk of a hardened VM")
			}
			if err == nil || !strings.Contains(err.Error(), "will not mount its disk") {
				t.Fatalf("error = %v, want hardened refusal", err)
			}
		})
	}
}

func TestRefuseHardenedMount(t *testing.T) {
	dir := t.TempDir()
	if err := refuseHardenedMount(dir); err != nil {
		t.Fatalf("unmarked dir: %v", err)
	}
	if err := refuseHardenedMount(""); err != nil {
		t.Fatalf("empty dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, hardenedMarkerFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := refuseHardenedMount(dir); err == nil {
		t.Fatal("marked dir: no error")
	}
}
