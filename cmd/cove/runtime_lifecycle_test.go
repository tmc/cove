package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/disposable"
	"github.com/tmc/cove/internal/lifecycle"
	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmpolicy"
	"github.com/tmc/cove/internal/vmrun"
)

func TestRunCurrentVMWithDisposableClone(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	var runtimeLock *RunLock
	lockDir := t.TempDir()
	hooks.AcquireRunLock = func(string) (*RunLock, error) {
		var err error
		runtimeLock, err = AcquireRunLock(lockDir)
		return runtimeLock, err
	}
	oldVMName := vmName
	oldVMDir := vmDir
	oldDisposableMode := disposableMode
	oldDisposableSourceDiskPath := disposableSourceDiskPath
	oldLinuxMode := linuxMode
	oldRuntimeSystemDiskPathOverride := runtimeSystemDiskPathOverride
	oldRuntimeSystemDiskAttachment := runtimeSystemDiskAttachment
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
		disposableMode = oldDisposableMode
		disposableSourceDiskPath = oldDisposableSourceDiskPath
		linuxMode = oldLinuxMode
		runtimeSystemDiskPathOverride = oldRuntimeSystemDiskPathOverride
		runtimeSystemDiskAttachment = oldRuntimeSystemDiskAttachment
	})

	disposableMode = true
	linuxMode = false
	vmName = "research-base"
	vmDir = "/tmp/research-base"

	clone := disposable.Clone{
		Name:   "research-base-d-20260330-120000",
		Path:   "/tmp/research-base-d-20260330-120000",
		Source: "research-base",
	}
	var gotCleanupPath string
	var gotRunVMName string
	var gotRunVMDir string

	hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
		if opts.Source != "research-base" || !opts.Linked || opts.CopyMachineID {
			t.Fatalf("SetupDisposableClone opts = %#v", opts)
		}
		return clone, nil
	}
	hooks.RunMacOSVM = func(_ vmrun.RunConfig, hc vmrun.HostConfig, _ *RunBundle, _ runMetricRecorder) error {
		gotRunVMName = vmName
		gotRunVMDir = vmDir
		if hc.VMDir != vmDir || hc.VMName != vmName {
			t.Errorf("host config targets %q (%s), want clone %q (%s)", hc.VMName, hc.VMDir, vmName, vmDir)
		}
		return nil
	}
	hooks.RunLinuxVM = runHook(func() error {
		t.Fatal("runLinuxVMHook should not be called")
		return nil
	})
	hooks.CleanupDisposableClone = func(path string) error {
		if runtimeLock == nil || runtimeLock.f != nil {
			t.Fatal("runtime run lock still held during cleanup")
		}
		lock, err := AcquireRunLock(lockDir)
		if err != nil {
			t.Fatalf("cleanup acquire released runtime lock: %v", err)
		}
		lock.Release()
		gotCleanupPath = path
		return nil
	}

	cfg := currentRunConfig()
	cfg.Stdout = nil
	cfg.Stderr = nil
	cfg.Hooks = hooks

	out, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) })
	if err != nil {
		t.Fatalf("runCurrentVM() error = %v", err)
	}
	if gotRunVMName != clone.Name {
		t.Fatalf("runCurrentVM() ran vmName %q, want %q", gotRunVMName, clone.Name)
	}
	if gotRunVMDir != clone.Path {
		t.Fatalf("runCurrentVM() ran vmDir %q, want %q", gotRunVMDir, clone.Path)
	}
	if gotCleanupPath != clone.Path {
		t.Fatalf("cleanup path = %q, want %q", gotCleanupPath, clone.Path)
	}
	if vmName != "research-base" {
		t.Fatalf("vmName after run = %q, want %q", vmName, "research-base")
	}
	if vmDir != "/tmp/research-base" {
		t.Fatalf("vmDir after run = %q, want %q", vmDir, "/tmp/research-base")
	}
	for _, want := range []string{
		"Disposable clone: " + clone.Name,
		"Disposable path: " + clone.Path,
		"Disposable clone removed: " + clone.Name,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("run output %q does not contain %q", out, want)
		}
	}
}

func TestCurrentRunConfigForEnvUsesCommandWriters(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := commandTestEnv()
	env.Stdout = &stdout
	env.Stderr = &stderr

	cfg := currentRunConfigForEnv(env)
	if cfg.Stdout != &stdout {
		t.Fatalf("Stdout = %T, want command env stdout", cfg.Stdout)
	}
	if cfg.Stderr != &stderr {
		t.Fatalf("Stderr = %T, want command env stderr", cfg.Stderr)
	}
}

func TestRunCurrentVMCleansUpDisposableCloneAfterError(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	oldVMName := vmName
	oldVMDir := vmDir
	oldDisposableMode := disposableMode
	oldDisposableSourceDiskPath := disposableSourceDiskPath
	oldLinuxMode := linuxMode
	oldRuntimeSystemDiskPathOverride := runtimeSystemDiskPathOverride
	oldRuntimeSystemDiskAttachment := runtimeSystemDiskAttachment
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
		disposableMode = oldDisposableMode
		disposableSourceDiskPath = oldDisposableSourceDiskPath
		linuxMode = oldLinuxMode
		runtimeSystemDiskPathOverride = oldRuntimeSystemDiskPathOverride
		runtimeSystemDiskAttachment = oldRuntimeSystemDiskAttachment
	})

	disposableMode = true
	linuxMode = false
	vmName = "research-base"
	vmDir = "/tmp/research-base"

	clone := disposable.Clone{
		Name: "research-base-d-20260330-120000",
		Path: "/tmp/research-base-d-20260330-120000",
	}
	wantErr := errors.New("boom")
	cleanupCalled := false

	hooks.SetupDisposableClone = func(DisposableSetupOptions) (disposable.Clone, error) {
		return clone, nil
	}
	hooks.RunMacOSVM = runHook(func() error {
		return wantErr
	})
	hooks.CleanupDisposableClone = func(path string) error {
		cleanupCalled = true
		if path != clone.Path {
			t.Fatalf("cleanup path = %q, want %q", path, clone.Path)
		}
		return nil
	}

	cfg := currentRunConfig()
	cfg.Stdout = nil
	cfg.Stderr = nil
	cfg.Hooks = hooks

	_, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) })
	if !errors.Is(err, wantErr) {
		t.Fatalf("runCurrentVM() error = %v, want %v", err, wantErr)
	}
	if !cleanupCalled {
		t.Fatal("cleanupDisposableCloneHook was not called")
	}
	if vmName != "research-base" {
		t.Fatalf("vmName after run = %q, want %q", vmName, "research-base")
	}
	if vmDir != "/tmp/research-base" {
		t.Fatalf("vmDir after run = %q, want %q", vmDir, "/tmp/research-base")
	}

	cleanupCalled = false
	lockErr := errors.New("lock failed")
	cfg.Hooks.AcquireRunLock = func(string) (*RunLock, error) { return nil, lockErr }
	if err := runVMWithConfig(cfg); !errors.Is(err, lockErr) || !cleanupCalled {
		t.Fatalf("lock failure: err = %v, cleanup = %v", err, cleanupCalled)
	}
}

func TestRunVMWithConfigEnforcesRunBudgetBeforeBoot(t *testing.T) {
	withTempHome(t)
	hooks, _ := stubAcquireRunLockHook(t)

	runsRoot := t.TempDir()
	prevRuns := runsDirHook
	runsDirHook = func() string { return runsRoot }
	t.Cleanup(func() { runsDirHook = prevRuns })

	dir := t.TempDir()
	if err := vmpolicy.Save(dir, vmpolicy.Policy{RunBudget: 1}); err != nil {
		t.Fatalf("Save(): %v", err)
	}
	cfg := RunConfig{VM: vmSelection{Name: "budget-vm", Directory: dir}, Hooks: hooks}

	runs := 0
	hooks.RunMacOSVM = runHook(func() error {
		runs++
		return nil
	})
	cfg.Hooks = hooks
	if err := runVMWithConfig(cfg); err != nil {
		t.Fatalf("first runVMWithConfig: %v", err)
	}
	if runs != 1 {
		t.Fatalf("runs after first boot = %d, want 1", runs)
	}

	err := runVMWithConfig(cfg)
	if !errors.Is(err, lifecycle.ErrBudgetExceeded) {
		t.Fatalf("second runVMWithConfig error = %v, want ErrBudgetExceeded", err)
	}
	if runs != 1 {
		t.Fatalf("runs after budget exceeded = %d, want 1", runs)
	}
	used, err := lifecycle.RunsUsed(dir)
	if err != nil {
		t.Fatalf("RunsUsed(): %v", err)
	}
	if used != 1 {
		t.Fatalf("RunsUsed() = %d, want 1", used)
	}
	metricFiles, err := filepath.Glob(filepath.Join(runsRoot, "*", "metrics.jsonl"))
	if err != nil {
		t.Fatalf("Glob metrics: %v", err)
	}
	var found bool
	for _, path := range metricFiles {
		for _, event := range readMetricEvents(t, path) {
			if event.EventType != "lifecycle.budget.exceeded" {
				continue
			}
			found = true
			if event.Extra["vm_name"] != "budget-vm" {
				t.Fatalf("vm_name = %#v, want budget-vm", event.Extra["vm_name"])
			}
			if event.Extra["budget_count"] != float64(1) {
				t.Fatalf("budget_count = %#v, want 1", event.Extra["budget_count"])
			}
			if event.Extra["runs_used"] != float64(1) {
				t.Fatalf("runs_used = %#v, want 1", event.Extra["runs_used"])
			}
		}
	}
	if !found {
		t.Fatalf("lifecycle.budget.exceeded event not found in %v", metricFiles)
	}
}

func TestRunCurrentVMWithRollbackSnapshotClone(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	oldVMName := vmName
	oldVMDir := vmDir
	oldDisposableMode := disposableMode
	oldRollbackSnapshotName := rollbackSnapshotName
	oldDisposableSourceDiskPath := disposableSourceDiskPath
	oldLinuxMode := linuxMode
	oldRuntimeSystemDiskPathOverride := runtimeSystemDiskPathOverride
	oldRuntimeSystemDiskAttachment := runtimeSystemDiskAttachment
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
		disposableMode = oldDisposableMode
		rollbackSnapshotName = oldRollbackSnapshotName
		disposableSourceDiskPath = oldDisposableSourceDiskPath
		linuxMode = oldLinuxMode
		runtimeSystemDiskPathOverride = oldRuntimeSystemDiskPathOverride
		runtimeSystemDiskAttachment = oldRuntimeSystemDiskAttachment
	})

	disposableMode = false
	rollbackSnapshotName = "clean-base"
	linuxMode = false
	vmName = "research-base"
	vmDir = "/tmp/research-base"

	clone := disposable.Clone{
		Name:   "research-base-d-20260422-123456",
		Path:   "/tmp/research-base-d-20260422-123456",
		Source: "research-base",
	}
	var gotCleanupPath string
	var gotRunVMName string
	var gotRunVMDir string

	hooks.RunMacOSVM = func(_ vmrun.RunConfig, hc vmrun.HostConfig, _ *RunBundle, _ runMetricRecorder) error {
		gotRunVMName = vmName
		gotRunVMDir = vmDir
		if hc.VMDir != vmDir || hc.VMName != vmName {
			t.Errorf("host config targets %q (%s), want clone %q (%s)", hc.VMName, hc.VMDir, vmName, vmDir)
		}
		return nil
	}
	hooks.RunLinuxVM = runHook(func() error {
		t.Fatal("runLinuxVMHook should not be called")
		return nil
	})
	hooks.CleanupDisposableClone = func(path string) error {
		gotCleanupPath = path
		return nil
	}

	cfg := currentRunConfig()
	cfg.Stdout = nil
	cfg.Stderr = nil
	cfg.Hooks = hooks
	cfg.SetupRollbackSnapshotClone = func(opts RollbackSnapshotCloneOptions) (disposable.Clone, error) {
		if opts.Source != "research-base" || opts.Snapshot != "clean-base" {
			t.Fatalf("SetupRollbackSnapshotClone opts = %#v", opts)
		}
		return clone, nil
	}

	out, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) })
	if err != nil {
		t.Fatalf("runVMWithConfig() error = %v", err)
	}
	if gotRunVMName != clone.Name {
		t.Fatalf("runCurrentVM() ran vmName %q, want %q", gotRunVMName, clone.Name)
	}
	if gotRunVMDir != clone.Path {
		t.Fatalf("runCurrentVM() ran vmDir %q, want %q", gotRunVMDir, clone.Path)
	}
	if gotCleanupPath != clone.Path {
		t.Fatalf("cleanup path = %q, want %q", gotCleanupPath, clone.Path)
	}
	if vmName != "research-base" {
		t.Fatalf("vmName after run = %q, want %q", vmName, "research-base")
	}
	if vmDir != "/tmp/research-base" {
		t.Fatalf("vmDir after run = %q, want %q", vmDir, "/tmp/research-base")
	}
	for _, want := range []string{
		"Rollback snapshot: clean-base",
		"Rollback clone: " + clone.Name,
		"Rollback path: " + clone.Path,
		"Rollback clone removed: " + clone.Name,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("run output %q does not contain %q", out, want)
		}
	}
}

func TestRunCurrentVMWithTemporaryRAMSystemDiskAttachment(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	oldVMName := vmName
	oldVMDir := vmDir
	oldDisposableMode := disposableMode
	oldDisposableSourceDiskPath := disposableSourceDiskPath
	oldLinuxMode := linuxMode
	oldRuntimeSystemDiskPathOverride := runtimeSystemDiskPathOverride
	oldRuntimeSystemDiskAttachment := runtimeSystemDiskAttachment
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
		disposableMode = oldDisposableMode
		disposableSourceDiskPath = oldDisposableSourceDiskPath
		linuxMode = oldLinuxMode
		runtimeSystemDiskPathOverride = oldRuntimeSystemDiskPathOverride
		runtimeSystemDiskAttachment = oldRuntimeSystemDiskAttachment
	})

	disposableMode = true
	disposableSourceDiskPath = "/tmp/checkpoint/disk.img"
	runtimeSystemDiskAttachment = systemDiskAttachmentTemporaryRAM
	linuxMode = false
	vmName = "research-base"
	vmDir = "/tmp/research-base"

	clone := disposable.Clone{
		Name: "research-base-d-20260422-123456",
		Path: "/tmp/research-base-d-20260422-123456",
	}
	var gotRunVMName string
	var gotRunVMDir string
	var gotDiskPathOverride string
	var gotAttachmentMode systemDiskAttachmentMode

	hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
		if opts.SourceDiskPath != "/tmp/checkpoint/disk.img" {
			t.Fatalf("SetupDisposableClone opts.SourceDiskPath = %q", opts.SourceDiskPath)
		}
		return clone, nil
	}
	hooks.RunMacOSVM = func(_ vmrun.RunConfig, hc vmrun.HostConfig, _ *RunBundle, _ runMetricRecorder) error {
		gotRunVMName = vmName
		gotRunVMDir = vmDir
		if hc.VMDir != vmDir || hc.VMName != vmName {
			t.Errorf("host config targets %q (%s), want clone %q (%s)", hc.VMName, hc.VMDir, vmName, vmDir)
		}
		gotDiskPathOverride = runtimeSystemDiskPathOverride
		gotAttachmentMode = runtimeSystemDiskAttachment
		return nil
	}
	hooks.CleanupDisposableClone = func(string) error { return nil }

	cfg := currentRunConfig()
	cfg.Stdout = nil
	cfg.Stderr = nil
	cfg.Hooks = hooks

	out, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) })
	if err != nil {
		t.Fatalf("runCurrentVM() error = %v", err)
	}
	if gotRunVMName != clone.Name {
		t.Fatalf("runCurrentVM() ran vmName %q, want %q", gotRunVMName, clone.Name)
	}
	if gotRunVMDir != clone.Path {
		t.Fatalf("runCurrentVM() ran vmDir %q, want %q", gotRunVMDir, clone.Path)
	}
	wantDiskPath := filepath.Join(clone.Path, "disk.img")
	if gotDiskPathOverride != wantDiskPath {
		t.Fatalf("runtimeSystemDiskPathOverride = %q, want %q", gotDiskPathOverride, wantDiskPath)
	}
	if gotAttachmentMode != systemDiskAttachmentTemporaryRAM {
		t.Fatalf("runtimeSystemDiskAttachment = %v, want %v", gotAttachmentMode, systemDiskAttachmentTemporaryRAM)
	}
	if runtimeSystemDiskPathOverride != oldRuntimeSystemDiskPathOverride {
		t.Fatalf("runtimeSystemDiskPathOverride after run = %q, want %q", runtimeSystemDiskPathOverride, oldRuntimeSystemDiskPathOverride)
	}
	if !strings.Contains(out, "System disk attachment: temporary-ram") {
		t.Fatalf("run output %q does not contain temporary RAM attachment line", out)
	}
}

func TestRunEphemeralForkUsesLinkedCloneForMacOSVMParent(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	var runtimeLock *RunLock
	lockDir := t.TempDir()
	hooks.AcquireRunLock = func(string) (*RunLock, error) {
		var err error
		runtimeLock, err = AcquireRunLock(lockDir)
		return runtimeLock, err
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	parent := "identity-parent"
	stageParentVMForEphemeralFork(t, parent)

	oldVMName := vmName
	oldVMDir := vmDir
	oldRuntimeSystemDiskPathOverride := runtimeSystemDiskPathOverride
	oldRuntimeSystemDiskAttachment := runtimeSystemDiskAttachment
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
		runtimeSystemDiskPathOverride = oldRuntimeSystemDiskPathOverride
		runtimeSystemDiskAttachment = oldRuntimeSystemDiskAttachment
	})

	clonePath := filepath.Join(vmconfig.BaseDir(), "identity-child")
	var gotOpts DisposableSetupOptions
	hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
		gotOpts = opts
		if err := os.MkdirAll(clonePath, 0o755); err != nil {
			return disposable.Clone{}, err
		}
		return disposable.Clone{Name: "identity-child", Path: clonePath, Source: opts.Source}, nil
	}
	hooks.CleanupDisposableClone = func(path string) error {
		t.Fatalf("CleanupDisposableClone called after successful mark: %s", path)
		return nil
	}
	var gotRunVMName, gotRunVMDir string
	hooks.RunMacOSVM = func(rc vmrun.RunConfig, hc vmrun.HostConfig, _ *RunBundle, _ runMetricRecorder) error {
		gotRunVMName = vmName
		gotRunVMDir = vmDir
		if rc.OS != vmrun.GuestMacOS {
			t.Fatalf("rc.OS = %v, want macOS", rc.OS)
		}
		if hc.VMDir != clonePath {
			t.Fatalf("hc.VMDir = %q, want %q", hc.VMDir, clonePath)
		}
		if _, err := os.Stat(filepath.Join(clonePath, ephemeralSentinel)); err != nil {
			t.Fatalf("ephemeral sentinel missing: %v", err)
		}
		return nil
	}
	hooks.RunLinuxVM = runHook(func() error {
		t.Fatal("runLinuxVM called for macOS parent")
		return nil
	})
	var cleanupPath string
	hooks.CleanupEphemeralFork = func(path string) error {
		if runtimeLock == nil || runtimeLock.f != nil {
			t.Fatal("runtime run lock still held during ephemeral cleanup")
		}
		lock, err := AcquireRunLock(lockDir)
		if err != nil {
			t.Fatalf("cleanup acquire released runtime lock: %v", err)
		}
		lock.Release()
		cleanupPath = path
		return nil
	}

	cfg := RunConfig{
		VM:                  vmSelection{Name: "original", Directory: filepath.Join(vmconfig.BaseDir(), "original")},
		Hooks:               hooks,
		EphemeralForkParent: parent,
		EphemeralForkName:   "identity-child",
	}
	out, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) })
	if err != nil {
		t.Fatalf("runVMWithConfig() error = %v", err)
	}
	if gotOpts.Source != parent || gotOpts.Target != "identity-child" || !gotOpts.Linked || gotOpts.CopyMachineID {
		t.Fatalf("SetupDisposableClone opts = %#v", gotOpts)
	}
	if gotRunVMName != "identity-child" || gotRunVMDir != clonePath {
		t.Fatalf("run globals = (%q, %q), want (%q, %q)", gotRunVMName, gotRunVMDir, "identity-child", clonePath)
	}
	if cleanupPath != clonePath {
		t.Fatalf("cleanup path = %q, want %q", cleanupPath, clonePath)
	}
	for _, want := range []string{
		"Ephemeral fork: identity-child",
		"Parent:         " + parent,
		"Mode:           linked clone",
		"Ephemeral fork removed: identity-child",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("run output %q does not contain %q", out, want)
		}
	}
	if runtimeSystemDiskPathOverride != oldRuntimeSystemDiskPathOverride {
		t.Fatalf("runtimeSystemDiskPathOverride after run = %q, want %q", runtimeSystemDiskPathOverride, oldRuntimeSystemDiskPathOverride)
	}
	if runtimeSystemDiskAttachment != oldRuntimeSystemDiskAttachment {
		t.Fatalf("runtimeSystemDiskAttachment after run = %v, want %v", runtimeSystemDiskAttachment, oldRuntimeSystemDiskAttachment)
	}
	entries, err := os.ReadDir(filepath.Join(home, ".vz", "runs"))
	if err != nil {
		t.Fatalf("read runs dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("run bundle entries = %d, want 1", len(entries))
	}
	events := readMetricEvents(t, filepath.Join(home, ".vz", "runs", entries[0].Name(), "metrics.jsonl"))
	fork := metricEventOfType(events, "fork_created")
	if fork == nil {
		t.Fatal("fork_created metric missing")
	}
	for key, want := range map[string]any{
		"source_kind": "vm",
		"source_ref":  parent,
		"child_name":  "identity-child",
		"child_path":  clonePath,
		"mode":        "linked-clone",
		"disk_reuse":  "apfs-copy-on-write",
		"ephemeral":   true,
		"keep":        false,
		"cleanup":     "remove-on-stop",
		"limitation":  "temporary RAM overlay disabled",
	} {
		if got := fork.Extra[key]; got != want {
			t.Fatalf("fork extra %s = %#v, want %#v", key, got, want)
		}
	}
}

func TestRunEphemeralForkUsesLinkedCloneForLinuxVMParent(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	t.Setenv("HOME", t.TempDir())
	parent := "linux-parent"
	parentDir := filepath.Join(vmconfig.BaseDir(), parent)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		t.Fatalf("mkdir parent: %v", err)
	}
	if err := os.WriteFile(filepath.Join(parentDir, "linux-disk.img"), []byte("disk"), 0o644); err != nil {
		t.Fatalf("write linux disk: %v", err)
	}

	clonePath := filepath.Join(vmconfig.BaseDir(), "linux-child")
	hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
		if opts.Source != parent || !opts.Linked || opts.CopyMachineID {
			t.Fatalf("SetupDisposableClone opts = %#v", opts)
		}
		if err := os.MkdirAll(clonePath, 0o755); err != nil {
			return disposable.Clone{}, err
		}
		return disposable.Clone{Name: "linux-child", Path: clonePath, Source: opts.Source}, nil
	}
	hooks.RunMacOSVM = runHook(func() error {
		t.Fatal("runMacOSVM called for Linux parent")
		return nil
	})
	var ranLinux bool
	hooks.RunLinuxVM = func(rc vmrun.RunConfig, hc vmrun.HostConfig, _ *RunBundle, _ runMetricRecorder) error {
		ranLinux = true
		if rc.OS != vmrun.GuestLinux {
			t.Fatalf("rc.OS = %v, want Linux", rc.OS)
		}
		if hc.VMDir != clonePath {
			t.Fatalf("hc.VMDir = %q, want %q", hc.VMDir, clonePath)
		}
		return nil
	}
	hooks.CleanupEphemeralFork = func(string) error { return nil }

	cfg := RunConfig{
		Hooks:               hooks,
		EphemeralForkParent: parent,
	}
	if _, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) }); err != nil {
		t.Fatalf("runVMWithConfig() error = %v", err)
	}
	if !ranLinux {
		t.Fatal("RunLinuxVM was not called")
	}
}

func TestRunEphemeralForkKeepRetainsLinkedClone(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	t.Setenv("HOME", t.TempDir())
	parent := "keep-parent"
	stageParentVMForEphemeralFork(t, parent)

	clonePath := filepath.Join(vmconfig.BaseDir(), "keep-child")
	hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
		if err := os.MkdirAll(clonePath, 0o755); err != nil {
			return disposable.Clone{}, err
		}
		return disposable.Clone{Name: "keep-child", Path: clonePath, Source: opts.Source}, nil
	}
	hooks.RunMacOSVM = runHook(func() error { return nil })
	hooks.CleanupEphemeralFork = func(path string) error {
		t.Fatalf("CleanupEphemeralFork called with -keep: %s", path)
		return nil
	}

	cfg := RunConfig{
		Hooks:               hooks,
		EphemeralForkParent: parent,
		EphemeralForkName:   "keep-child",
		EphemeralForkKeep:   true,
	}
	out, err := captureStdoutResult(t, func() error { return runVMWithConfig(cfg) })
	if err != nil {
		t.Fatalf("runVMWithConfig() error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(clonePath, ephemeralSentinel)); err != nil {
		t.Fatalf("ephemeral sentinel missing on kept clone: %v", err)
	}
	if !strings.Contains(out, "Ephemeral fork retained (-keep): "+clonePath) {
		t.Fatalf("run output %q does not contain retained line", out)
	}
}

func TestRunDisposableCloneFromDiskPathPreservesLinuxMode(t *testing.T) {
	hooks, _ := stubAcquireRunLockHook(t)
	oldHome, homeErr := os.UserHomeDir()
	if homeErr != nil {
		t.Fatalf("UserHomeDir: %v", homeErr)
	}
	oldVMName := vmName
	oldVMDir := vmDir
	oldDisposableMode := disposableMode
	oldDisposableSourceDiskPath := disposableSourceDiskPath
	oldLinuxMode := linuxMode
	oldRuntimeSystemDiskPathOverride := runtimeSystemDiskPathOverride
	oldRuntimeSystemDiskAttachment := runtimeSystemDiskAttachment
	t.Cleanup(func() {
		if err := os.Setenv("HOME", oldHome); err != nil {
			t.Fatalf("restore HOME: %v", err)
		}
		vmName = oldVMName
		vmDir = oldVMDir
		disposableMode = oldDisposableMode
		disposableSourceDiskPath = oldDisposableSourceDiskPath
		linuxMode = oldLinuxMode
		runtimeSystemDiskPathOverride = oldRuntimeSystemDiskPathOverride
		runtimeSystemDiskAttachment = oldRuntimeSystemDiskAttachment
	})

	home := t.TempDir()
	t.Setenv("HOME", home)
	source := filepath.Join(vmconfig.BaseDir(), "linux-src")
	if err := os.MkdirAll(source, 0755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", source, err)
	}
	if err := os.WriteFile(filepath.Join(source, "linux-disk.img"), nil, 0644); err != nil {
		t.Fatalf("WriteFile(linux-disk.img): %v", err)
	}

	linuxMode = false
	vmName = "linux-src"
	vmDir = source

	clone := disposable.Clone{
		Name: "linux-src-d-20260422-123456",
		Path: filepath.Join(vmconfig.BaseDir(), "linux-src-d-20260422-123456"),
	}
	var ranLinux bool

	hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
		if opts.Source != "linux-src" {
			t.Fatalf("SetupDisposableClone source = %q, want %q", opts.Source, "linux-src")
		}
		if opts.SourceDiskPath != "/tmp/checkpoint/linux-disk.img" {
			t.Fatalf("SetupDisposableClone SourceDiskPath = %q", opts.SourceDiskPath)
		}
		return clone, nil
	}
	hooks.RunMacOSVM = runHook(func() error {
		t.Fatal("runMacOSVMHook should not be called for Linux disposable PIT runs")
		return nil
	})
	hooks.RunLinuxVM = runHook(func() error {
		ranLinux = true
		if !linuxMode {
			t.Fatal("linuxMode = false during Linux disposable PIT run")
		}
		return nil
	})
	hooks.CleanupDisposableClone = func(string) error { return nil }

	if _, err := captureStdoutResult(t, func() error {
		return runDisposableCloneFromDiskPathWithHooks("linux-src", "/tmp/checkpoint/linux-disk.img", systemDiskAttachmentTemporaryRAM, hooks)
	}); err != nil {
		t.Fatalf("runDisposableCloneFromDiskPath() error = %v", err)
	}
	if !ranLinux {
		t.Fatal("runLinuxVMHook was not called")
	}
	if linuxMode {
		t.Fatal("linuxMode was not restored after disposable PIT run")
	}
}

func TestControlRuntimeInfrastructureHooks(t *testing.T) {
	var calls []string
	hooks := defaultRunHooks()
	hooks.StartPreparedFileHandleNetwork = func() {
		calls = append(calls, "start-filehandle")
	}
	hooks.StopPreparedFileHandleNetwork = func() {
		calls = append(calls, "stop-filehandle")
	}
	hooks.ConfigureRequestedProxyAfterBoot = func(cs *ControlServer) {
		if cs == nil {
			t.Fatal("configureRequestedProxyAfterBootHook received nil control server")
		}
		calls = append(calls, "start-proxy")
	}
	hooks.TeardownRequestedProxy = func(cs *ControlServer) {
		if cs == nil {
			t.Fatal("teardownRequestedProxyHook received nil control server")
		}
		calls = append(calls, "stop-proxy")
	}

	controlServer := NewControlServerWithVMDir("", t.TempDir())
	startControlRuntimeInfrastructureWithHooks(controlServer, hooks)
	stopControlRuntimeInfrastructureWithHooks(controlServer, hooks)

	want := []string{"start-filehandle", "start-proxy", "stop-proxy", "stop-filehandle"}
	if strings.Join(calls, ",") != strings.Join(want, ",") {
		t.Fatalf("runtime infrastructure calls = %v, want %v", calls, want)
	}
}

func captureStdoutResult(t *testing.T, fn func() error) (string, error) {
	t.Helper()

	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	defer r.Close()
	os.Stdout = w
	defer func() {
		os.Stdout = oldStdout
	}()

	done := make(chan error, 1)
	go func() {
		done <- fn()
		_ = w.Close()
	}()

	var buf bytes.Buffer
	if _, err := io.Copy(&buf, r); err != nil {
		t.Fatalf("read stdout: %v", err)
	}
	return buf.String(), <-done
}

func TestStartVMLifecyclePolicyMonitorNilNoop(t *testing.T) {
	// Nil ControlServer must short-circuit without spawning a goroutine
	// or panicking; the contract is "if cs == nil, return".
	startVMLifecyclePolicyMonitor(nil)
}
