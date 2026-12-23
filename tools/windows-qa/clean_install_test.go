package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/winqa"
)

func TestInstallDiskResult(t *testing.T) {
	if winqa.DefaultMinFreeInstallBytes != 40<<30 {
		t.Fatal("minimum free space must match cove install")
	}
	if got := installDiskResult(10, ""); got.Status != winqa.GateBlocked {
		t.Fatalf("disk applications without desktops: %v", got)
	}
}

func TestFinishInstall(t *testing.T) {
	dir := t.TempDir()
	owner, err := os.Lstat(dir)
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, original os.FileInfo, keep, wantErr bool) {
		t.Helper()
		if err := finishInstall(t.Context(), dir, original, keep); (err != nil) != wantErr {
			t.Fatalf("%s: finishInstall = %v, want error %t", name, err, wantErr)
		}
		if _, err := os.Lstat(dir); os.IsNotExist(err) != (!wantErr && !keep) {
			t.Fatalf("%s: unexpected VM directory status: %v", name, err)
		}
	}
	for _, name := range []string{"run.lock", "windows-disk.img"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check("no setup state", owner, false, true)
	state := winsetup.NewSetupState("vz")
	if err := state.CompletePhase(dir, winsetup.PhaseDiskApplied, ""); err != nil {
		t.Fatal(err)
	}
	check("missing WinPE log", owner, false, true)
	log := filepath.Join(dir, "windows-install.log")
	if err := os.WriteFile(log, []byte("applied"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := state.StartPhase(dir, winsetup.PhaseDiskApplied, ""); err != nil {
		t.Fatal(err)
	}
	check("still installing", owner, false, true)
	if err := state.CompletePhase(dir, winsetup.PhaseDiskApplied, ""); err != nil {
		t.Fatal(err)
	}
	other, err := os.Lstat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	check("replacement VM", other, false, true)
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof required for open handle checks")
	}
	f, err := os.Open(log)
	if err != nil {
		t.Fatal(err)
	}
	check("open log", owner, false, true)
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	check("keep", owner, true, false)
	check("clean", owner, false, false)
}
