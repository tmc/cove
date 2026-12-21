package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmc/cove/internal/vmconfig"
)

func TestCloneVMWindows(t *testing.T) {
	for _, tt := range []struct {
		name                     string
		preserve, override, fork bool
	}{
		{name: "fresh identity"},
		{name: "preserve identity", preserve: true},
		{name: "disk override", override: true},
		{name: "fork", fork: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			src := vmconfig.Path("windows-parent")
			if err := os.MkdirAll(src, 0755); err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string]string{
				"windows-disk.img":   "parent disk",
				"windows-machine.id": "parent identity",
				"efi.nvram":          "efi state",
				"config.json":        "{}\n",
				"suspend.vmstate":    "stale state",
			} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			opts := CloneOptions{Source: "windows-parent", Target: "windows-child", Linked: true, CopyMachineID: tt.preserve}
			wantDisk := "parent disk"
			if tt.override {
				opts.SourceDiskPath = filepath.Join(t.TempDir(), "snapshot.img")
				wantDisk = "snapshot disk"
				if err := os.WriteFile(opts.SourceDiskPath, []byte(wantDisk), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var err error
			if tt.fork {
				err = ForkVM(opts.Source, opts.Target)
			} else {
				err = CloneVM(opts)
			}
			if err != nil {
				t.Fatal(err)
			}
			dst := vmconfig.Path(opts.Target)
			if got := vmconfig.DetectOSType(dst); got != "Windows" {
				t.Fatalf("OS = %q, want Windows", got)
			}
			for name, want := range map[string]string{"windows-disk.img": wantDisk, "efi.nvram": "efi state"} {
				got, err := os.ReadFile(filepath.Join(dst, name))
				if err != nil || string(got) != want {
					t.Fatalf("%s = %q, %v; want %q", name, got, err, want)
				}
			}
			id, err := os.ReadFile(filepath.Join(dst, "windows-machine.id"))
			if err != nil || len(id) == 0 || (string(id) == "parent identity") != tt.preserve {
				t.Fatalf("machine identity = %q, %v", id, err)
			}
			for _, name := range []string{"disk.img", "aux.img", "hw.model", "machine.id", "suspend.vmstate"} {
				if _, err := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(err) {
					t.Fatalf("unexpected clone file %s: %v", name, err)
				}
			}
			if err := os.WriteFile(filepath.Join(dst, "windows-disk.img"), []byte("child write"), 0600); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(src, "windows-disk.img"))
			if err != nil || string(data) != "parent disk" {
				t.Fatalf("parent disk changed: %q, %v", data, err)
			}
		})
	}
}
