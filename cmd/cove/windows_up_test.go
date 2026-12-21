package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmc/cove/internal/vmrun"
	winsetup "github.com/tmc/cove/internal/windows"
)

func TestParseUpFlagsWindowsSingleCommandDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	restoreVMGlobals(t)

	cfg, err := parseUpFlags(commandTestEnv(), []string{
		"-windows",
		"-vm", "win11",
		"-accept-windows-license",
	})
	if err != nil {
		t.Fatalf("parseUpFlags: %v", err)
	}
	if cfg.user != "cove" {
		t.Fatalf("user = %q, want cove", cfg.user)
	}
	if cfg.password == "" || cfg.password == "Cove123!" {
		t.Fatalf("expected generated per-VM password, got %q", cfg.password)
	}
	if !cfg.acceptWindowsLicense {
		t.Fatal("expected acceptWindowsLicense=true")
	}
	pwPath := filepath.Join(cfg.vmDir, "windows-password")
	info, err := os.Stat(pwPath)
	if err != nil {
		t.Fatalf("expected %s to exist: %v", pwPath, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("windows-password mode = %o, want 0600", info.Mode().Perm())
	}
}

func TestRunWindowsVZUpPipelineResumesAcrossReboots(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(winsetup.LicenseAcceptEnvVar, "")
	restoreVMGlobals(t)

	vmDirPath := filepath.Join(home, ".vz", "vms", "win11.covevm")
	if err := os.MkdirAll(vmDirPath, 0o700); err != nil {
		t.Fatal(err)
	}
	vmName = "win11"
	vmDir = vmDirPath

	installCalls := 0
	bootCalls := 0
	origInstall := windowsVZUpInstallLocked
	origBoot := windowsVZUpBoot
	t.Cleanup(func() {
		windowsVZUpInstallLocked = origInstall
		windowsVZUpBoot = origBoot
	})
	windowsVZUpInstallLocked = func(rc vmrun.RunConfig, hc vmrun.HostConfig, w io.Writer) error {
		installCalls++
		return os.WriteFile(filepath.Join(hc.VMDir, "windows-disk.img"), []byte("applied"), 0o600)
	}
	windowsVZUpBoot = func(cfg upConfig, target vmSelection) error {
		bootCalls++
		return nil
	}

	// Non-interactive without license acceptance must fail closed.
	cfg := upConfig{
		windows:           true,
		windowsBackend:    "vz",
		windowsBackendSet: true,
		vmName:            "win11",
		vmDir:             vmDirPath,
	}
	stInit, err := winsetup.LoadOrCreateSetupState(vmDirPath, "vz")
	if err != nil {
		t.Fatal(err)
	}
	if err := ensureWindowsUpLicense(vmDirPath, stInit, cfg); err == nil {
		t.Fatal("expected license acceptance error without -accept-windows-license")
	}
	if installCalls != 0 || bootCalls != 0 {
		t.Fatalf("unexpected calls before license acceptance: install=%d boot=%d", installCalls, bootCalls)
	}

	// With license accepted, first run installs and boots.
	cfg.acceptWindowsLicense = true
	if err := ensureWindowsUpLicense(vmDirPath, stInit, cfg); err != nil {
		t.Fatalf("ensureWindowsUpLicense: %v", err)
	}
	if err := runWindowsVZUpPipeline(cfg); err != nil {
		t.Fatalf("first runWindowsVZUpPipeline: %v", err)
	}
	if installCalls != 1 || bootCalls != 1 {
		t.Fatalf("after first run: install=%d boot=%d, want 1/1", installCalls, bootCalls)
	}
	st, err := winsetup.LoadSetupState(vmDirPath)
	if err != nil {
		t.Fatalf("LoadSetupState: %v", err)
	}
	if !st.PhaseCompleted(winsetup.PhaseDiskApplied) || !st.PhaseCompleted(winsetup.PhaseReady) {
		t.Fatalf("expected disk_applied and ready completed, got %+v", st.Phases)
	}

	// Second run resumes cleanly without re-installing.
	if err := runWindowsVZUpPipeline(cfg); err != nil {
		t.Fatalf("second runWindowsVZUpPipeline: %v", err)
	}
	if installCalls != 1 || bootCalls != 2 {
		t.Fatalf("after resume: install=%d boot=%d, want 1/2", installCalls, bootCalls)
	}
}
