package main

import (
	"bytes"
	"errors"
	"testing"

	"github.com/tmc/cove/internal/vmrun"
)

// TestRunWindowsVMWithConfigRequiresRunLock locks in that the single Windows
// runner choke point takes run.lock, so cove up and the VM selector — which
// reach it without the cove run pre-lock — are guarded against a concurrent run
// attaching the same disk image.
func TestRunWindowsVMWithConfigRequiresRunLock(t *testing.T) {
	dir := t.TempDir()
	held, err := AcquireRunLock(dir)
	if err != nil {
		t.Fatalf("AcquireRunLock: %v", err)
	}
	defer held.Release()

	err = runWindowsVMWithConfig(vmrun.RunConfig{}, vmrun.HostConfig{VMDir: dir}, nil, nil)
	if err == nil {
		t.Fatal("runWindowsVMWithConfig succeeded while run.lock held")
	}
	if !errors.Is(err, ErrRunLockHeld) {
		t.Fatalf("runWindowsVMWithConfig error = %v, want errors.Is ErrRunLockHeld", err)
	}
}

// TestRunVMWithConfigWindowsSkipsLifecycleRunLock guards the other half of the
// fix: because the Windows runner now owns run.lock, the cove run lifecycle must
// not also acquire it, or the runner would fail with ErrRunLockHeld.
func TestRunVMWithConfigWindowsSkipsLifecycleRunLock(t *testing.T) {
	dir := t.TempDir()
	oldVMName, oldVMDir := vmName, vmDir
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
	})
	vmName = "win"
	vmDir = dir

	var lockCalls int
	var ranWindows bool
	hooks := defaultRunHooks()
	hooks.AcquireRunLock = func(string) (*RunLock, error) {
		lockCalls++
		return &RunLock{}, nil
	}
	hooks.ConsumeRunBudget = func(string, int) (int, error) { return 0, nil }
	hooks.RunWindowsVM = runHook(func() error {
		ranWindows = true
		return nil
	})

	cfg := currentRunConfig()
	cfg.Windows = true
	cfg.Linux = false
	cfg.Hooks = hooks
	cfg.Stdout = &bytes.Buffer{}
	cfg.Stderr = &bytes.Buffer{}

	if err := runVMWithConfig(cfg); err != nil {
		t.Fatalf("runVMWithConfig(windows) error = %v", err)
	}
	if !ranWindows {
		t.Fatal("RunWindowsVM hook was not called")
	}
	if lockCalls != 0 {
		t.Fatalf("lifecycle acquired run.lock %d times for Windows; want 0 (runner owns it)", lockCalls)
	}
}
