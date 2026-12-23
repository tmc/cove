package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/disposable"
	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmrun"
)

// isolateHardenedTestHome points every cove state path at a temp dir.
// It must run before anything calls vmconfig.BaseDir or coveRoot.
func isolateHardenedTestHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv(vmconfig.StateDirEnv, filepath.Join(home, ".vz"))
	oldSupported, oldApply := hardenedQuotaSupported, applyHardenedQuota
	t.Cleanup(func() { hardenedQuotaSupported, applyHardenedQuota = oldSupported, oldApply })
	hardenedQuotaSupported = func() bool { return true }
	applyHardenedQuota = func(string, uint64) error { return nil }
	return home
}

func TestPlanHardenedRun(t *testing.T) {
	tests := []struct {
		name    string
		in      hardenedInput
		want    hardenedPlan
		wantErr string
	}{
		{
			name: "defaults",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, Network: "nat"},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "none"},
		},
		{
			name: "disk snapshot",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, FromDiskSnapshot: "clean"},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", RollbackSnapshot: "clean", SkipResume: true, Serial: "none"},
		},
		{
			name: "explicit none",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, Network: "none", NetworkExplicit: true},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "none"},
		},
		{
			name:    "strict drops vsock",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, SandboxLevel: "strict"},
			wantErr: "-sandbox-level strict removes it",
		},
		{
			name:    "host containment drops vsock",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, HostContainment: true},
			wantErr: "-host-containment removes it",
		},
		{
			name:    "host containment level drops vsock",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, SandboxLevel: "host-containment"},
			wantErr: "-host-containment removes it",
		},
		{
			name:    "strict conflicts with host containment",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, SandboxLevel: "strict", HostContainment: true},
			wantErr: "-host-containment conflicts with -sandbox-level strict",
		},
		{
			name:    "explicit off",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, SandboxLevel: "off"},
			wantErr: "-hardened does not allow -sandbox-level off",
		},
		{
			name: "explicit serial stdout",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, Serial: "stdout", SerialExplicit: true},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "stdout"},
		},
		{
			name: "default serial stdout",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, Serial: "stdout"},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "none"},
		},
		{
			name: "serial off",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, Serial: "off", SerialExplicit: true},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "none"},
		},
		{
			name:    "serial path",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, Serial: "/tmp/serial.log", SerialExplicit: true},
			wantErr: "-hardened does not allow -serial <path>",
		},
		{
			name:    "host disk",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, Disk: "/Users/x/other.img"},
			wantErr: "-hardened does not allow -disk",
		},
		{
			name:    "rosetta and pprof",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, Rosetta: true, Pprof: "6060"},
			wantErr: "-hardened does not allow -rosetta, -pprof (or VZMAC_PPROF)",
		},
		{
			name:    "install media",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, IPSW: "/r.ipsw", ForceInstall: true, ForceDFU: true},
			wantErr: "-hardened does not allow -ipsw, -force, -force-dfu",
		},
		{
			name: "idempotent",
			in:   hardenedInput{Guest: vmrun.GuestMacOS, SandboxLevel: "minimal", Network: "none", NetworkExplicit: true},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "none"},
		},
		{
			name:    "explicit nat",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, Network: "nat", NetworkExplicit: true},
			wantErr: "-hardened does not allow -network nat",
		},
		{
			name:    "shares",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, Volumes: 1, ShareDir: "/src"},
			wantErr: "-hardened does not allow -vol, -share-dir",
		},
		{
			name:    "external boot media and SMB",
			in:      hardenedInput{Guest: vmrun.GuestLinux, WindowsShareDir: "/host", Disk: "other.img", ISO: "install.iso", Kernel: "kernel", Initrd: "initrd"},
			wantErr: "-hardened does not allow -windows-shared-dir, -disk, -iso, -kernel, -initrd",
		},
		{
			name: "host listeners",
			in: hardenedInput{
				Guest: vmrun.GuestMacOS,
				HTTP:  ":7777", VNC: true, GDB: true, PortForwards: 1, Proxy: "http://p",
			},
			wantErr: "-hardened does not allow -port-forward, -proxy, -http, -vnc, -gdb",
		},
		{
			name:    "host devices",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, USBDevices: 1, BlockDevices: 1},
			wantErr: "-hardened does not allow -usb, -block",
		},
		{
			name:    "clipboard",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, Clipboard: true},
			wantErr: "-hardened does not allow -clipboard",
		},
		{
			name:    "provisioning writes autologin",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, ProvisionUser: "me"},
			wantErr: "-hardened does not allow -provision-user",
		},
		{
			name:    "fork-from",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, ForkFrom: "base"},
			wantErr: "-hardened does not allow -fork-from",
		},
		{
			name:    "bad snapshot name",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, FromDiskSnapshot: "../x"},
			wantErr: "snapshot name",
		},
		{
			name: "linux",
			in:   hardenedInput{Guest: vmrun.GuestLinux},
			want: hardenedPlan{SandboxLevel: SandboxLevelMinimal, Network: "none", Disposable: true, SkipResume: true, Serial: "none"},
		},
		{
			name:    "windows",
			in:      hardenedInput{Guest: vmrun.GuestWindows},
			wantErr: "-hardened supports macOS and Linux guests, not windows",
		},
		{
			name:    "ios",
			in:      hardenedInput{Guest: vmrun.GuestIOS},
			wantErr: "not ios",
		},
		{
			name:    "unknown guest",
			in:      hardenedInput{},
			wantErr: "not unknown",
		},
		{
			name:    "bad sandbox level",
			in:      hardenedInput{Guest: vmrun.GuestMacOS, SandboxLevel: "loose"},
			wantErr: "unknown sandbox level",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := planHardenedRun(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("planHardenedRun() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("planHardenedRun() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("planHardenedRun() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestApplyHardenedRun(t *testing.T) {
	resetHardenedGlobals(t)

	tests := []struct {
		name            string
		hardened        bool
		snapshot        string
		disposable      bool
		hostContainment bool
		wantLevel       string
		wantNetwork     string
		wantDisposable  bool
		wantRollback    string
		wantErr         string
	}{
		{name: "hardened disposable", hardened: true, wantLevel: "minimal", wantNetwork: "none", wantDisposable: true},
		{name: "hardened snapshot", hardened: true, snapshot: "clean", wantLevel: "minimal", wantNetwork: "none", wantRollback: "clean"},
		{name: "hardened host containment", hardened: true, hostContainment: true, wantErr: "-host-containment removes it"},
		{name: "snapshot only", snapshot: "clean", wantNetwork: "nat", wantRollback: "clean"},
		{name: "snapshot with disposable", snapshot: "clean", disposable: true, wantErr: "drop -disposable"},
		{name: "off", wantNetwork: "nat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hardenedRun = tt.hardened
			fromDiskSnapshot = tt.snapshot
			sandboxLevel = ""
			networkMode = "nat"
			disposableMode = tt.disposable
			rollbackSnapshotName = ""
			skipResume = false
			enableClipboard = true
			hostContainment = tt.hostContainment

			// Run twice: applySandboxDefaults is called from two places.
			for i := 0; i < 2; i++ {
				err := applyHardenedRun()
				if tt.wantErr != "" {
					if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
						t.Fatalf("applyHardenedRun() error = %v, want %q", err, tt.wantErr)
					}
					return
				}
				if err != nil {
					t.Fatalf("applyHardenedRun() pass %d error = %v", i, err)
				}
			}
			if sandboxLevel != tt.wantLevel || networkMode != tt.wantNetwork || disposableMode != tt.wantDisposable || rollbackSnapshotName != tt.wantRollback {
				t.Fatalf("got level=%q network=%q disposable=%v rollback=%q; want %q %q %v %q",
					sandboxLevel, networkMode, disposableMode, rollbackSnapshotName,
					tt.wantLevel, tt.wantNetwork, tt.wantDisposable, tt.wantRollback)
			}
			if tt.hardened && (!skipResume || enableClipboard) {
				t.Fatalf("hardened: skipResume=%v enableClipboard=%v, want true false", skipResume, enableClipboard)
			}
		})
	}
}

// snapshotTree returns every regular file under dir with its contents.
func snapshotTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		files[rel] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// writeHardenedFixture writes a VM directory shaped like a reused
// runner VM: plaintext autologin, shares, saved volumes, suspend state.
func writeHardenedFixture(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"disk.img":            "disk",
		"aux.img":             "aux",
		"hw.model":            "hw",
		"autologin.json":      `{"Username":"u","Password":"p"}`,
		"shared_folders.json": `[{"path":"/Users/x/src","readOnly":true}]`,
		"control.token":       "source-token\n",
		// An empty suspend file is what hasSuspendStateForVM deletes.
		"suspend.vmstate": "",
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg := &vmconfig.Config{Volumes: []vmconfig.VolumeMount{{HostPath: "/Users/x/src", Tag: "src"}}}
	if err := vmconfig.Save(dir, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareHardenedClone(t *testing.T) {
	home := isolateHardenedTestHome(t)
	source := filepath.Join(home, "source")
	clone := filepath.Join(home, "clone")
	writeHardenedFixture(t, source)
	writeHardenedFixture(t, clone)
	before := snapshotTree(t, source)

	var out bytes.Buffer
	if err := prepareHardenedClone(&out, source, clone); err != nil {
		t.Fatalf("prepareHardenedClone() error = %v", err)
	}

	if after := snapshotTree(t, source); !reflect.DeepEqual(before, after) {
		t.Fatalf("source changed:\nbefore %v\nafter  %v", before, after)
	}
	for _, name := range []string{"autologin.json", "shared_folders.json", "control.token"} {
		if _, err := os.Stat(filepath.Join(clone, name)); !os.IsNotExist(err) {
			t.Errorf("clone still has %s (stat err %v)", name, err)
		}
	}
	if err := checkHardenedMarker(clone, false); err == nil {
		t.Error("hardened clone is not marked")
	}
	cfg, err := vmconfig.Load(clone)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Volumes) != 0 {
		t.Errorf("clone config volumes = %v, want none", cfg.Volumes)
	}
	for _, want := range []string{
		"plaintext login credentials",
		"ignoring saved suspend state",
		"dropping 1 saved volume mount",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output %q does not contain %q", out.String(), want)
		}
	}
}

func TestRunVMWithConfigHardened(t *testing.T) {
	home := isolateHardenedTestHome(t)
	source := filepath.Join(home, "source")
	clonePath := filepath.Join(home, "clone")
	writeHardenedFixture(t, source)
	before := snapshotTree(t, source)

	oldVMName, oldVMDir := vmName, vmDir
	t.Cleanup(func() { vmName, vmDir = oldVMName, oldVMDir })
	vmName, vmDir = "source", source

	tests := []struct {
		name         string
		disposable   bool // plain -hardened; otherwise -from-disk-snapshot
		sourceHeld   bool
		corruptClone bool
		wantErr      string
	}{
		{name: "stopped source"},
		{name: "running source", sourceHeld: true, wantErr: "is running"},
		{name: "disposable stopped source", disposable: true},
		{name: "disposable running source", disposable: true, sourceHeld: true, wantErr: "is running"},
		{name: "disposable scrub fails", disposable: true, corruptClone: true, wantErr: "hardened clone: load config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hooks, _ := stubAcquireRunLockHook(t)
			hooks.AcquireRunLock = func(dir string) (*RunLock, error) {
				if tt.sourceHeld && dir == source {
					return nil, ErrRunLockHeld
				}
				return &RunLock{}, nil
			}
			var ran, cleaned, created bool
			hooks.RunMacOSVM = func(_ vmrun.RunConfig, hc vmrun.HostConfig, _ *RunBundle, _ runMetricRecorder) error {
				ran = true
				if vmDir != clonePath || hc.VMDir != clonePath {
					t.Errorf("ran vmDir %q hc.VMDir %q, want %q", vmDir, hc.VMDir, clonePath)
				}
				if !hc.Hardened {
					t.Error("hc.Hardened = false at boot")
				}
				if err := checkHardenedBoot(hc.VMDir, hc.Hardened); err != nil {
					t.Errorf("checkHardenedBoot(clone) = %v", err)
				}
				if _, err := os.Stat(filepath.Join(clonePath, "autologin.json")); !os.IsNotExist(err) {
					t.Errorf("clone has autologin.json at boot (stat err %v)", err)
				}
				return nil
			}
			hooks.CleanupDisposableClone = func(path string) error {
				cleaned = path == clonePath
				return os.RemoveAll(path)
			}

			cfg := currentRunConfig()
			cfg.VM = vmSelection{Name: "source", Directory: source}
			cfg.Stdout, cfg.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
			makeClone := func() (disposable.Clone, error) {
				created = true
				writeHardenedFixture(t, clonePath)
				if tt.corruptClone {
					if err := os.WriteFile(filepath.Join(clonePath, "config.json"), []byte("{"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return disposable.Clone{Name: "clone", Path: clonePath, Source: "source"}, nil
			}
			hooks.SetupDisposableClone = func(opts DisposableSetupOptions) (disposable.Clone, error) {
				if !tt.disposable {
					t.Fatal("SetupDisposableClone called on the rollback path")
				}
				return makeClone()
			}
			cfg.Hooks = hooks
			cfg.Hardened = true
			cfg.Disposable = tt.disposable
			cfg.RollbackSnapshot = ""
			if !tt.disposable {
				cfg.RollbackSnapshot = "clean"
			}
			cfg.SetupRollbackSnapshotClone = func(opts RollbackSnapshotCloneOptions) (disposable.Clone, error) {
				if opts.Snapshot != "clean" {
					t.Fatalf("snapshot = %q, want clean", opts.Snapshot)
				}
				return makeClone()
			}

			err := runVMWithConfig(cfg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("runVMWithConfig() error = %v, want %q", err, tt.wantErr)
				}
				if ran {
					t.Fatal("VM ran")
				}
				if tt.sourceHeld && created {
					t.Fatal("cloned a running source")
				}
				if created && !cleaned {
					t.Fatal("failed clone was not cleaned up")
				}
				if _, err := os.Stat(clonePath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("clone not removed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("runVMWithConfig() error = %v", err)
			}
			if !ran || !cleaned {
				t.Fatalf("ran=%v cleaned=%v, want both", ran, cleaned)
			}
			if _, err := os.Stat(clonePath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("clone not removed: %v", err)
			}
			if after := snapshotTree(t, source); !reflect.DeepEqual(before, after) {
				t.Fatalf("source changed:\nbefore %v\nafter  %v", before, after)
			}
		})
	}
}

// TestRunVMWithConfigHardenedHoldsSourceLock checks that the source's
// run lock is held from the running check until the clone is made, so
// the source cannot start in between, and is released before boot.
func TestRunVMWithConfigHardenedHoldsSourceLock(t *testing.T) {
	home := isolateHardenedTestHome(t)
	source := filepath.Join(home, "source")
	clonePath := filepath.Join(home, "clone")
	writeHardenedFixture(t, source)

	oldVMName, oldVMDir := vmName, vmDir
	t.Cleanup(func() { vmName, vmDir = oldVMName, oldVMDir })
	vmName, vmDir = "source", source

	tests := []struct {
		name      string
		cloneErr  error
		corrupt   bool
		wantErr   string
		wantBoots bool
	}{
		{name: "boots", wantBoots: true},
		{name: "clone fails", cloneErr: errors.New("clone broke"), wantErr: "clone broke"},
		{name: "scrub fails", corrupt: true, wantErr: "hardened clone: load config"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sourceHeld := func() bool {
				lock, err := AcquireRunLock(source)
				if err != nil {
					return errors.Is(err, ErrRunLockHeld)
				}
				lock.Release()
				return false
			}
			hooks := defaultRunHooks()
			hooks.AcquireRunLock = AcquireRunLock
			var heldAtClone, heldAtBoot bool
			hooks.SetupDisposableClone = func(DisposableSetupOptions) (disposable.Clone, error) {
				heldAtClone = sourceHeld()
				if tt.cloneErr != nil {
					return disposable.Clone{}, tt.cloneErr
				}
				writeHardenedFixture(t, clonePath)
				if tt.corrupt {
					if err := os.WriteFile(filepath.Join(clonePath, "config.json"), []byte("{"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				return disposable.Clone{Name: "clone", Path: clonePath, Source: "source"}, nil
			}
			booted := false
			hooks.RunMacOSVM = func(vmrun.RunConfig, vmrun.HostConfig, *RunBundle, runMetricRecorder) error {
				booted = true
				heldAtBoot = sourceHeld()
				return nil
			}
			hooks.CleanupDisposableClone = os.RemoveAll
			var quotaDirs []string
			applyHardenedQuota = func(dir string, gb uint64) error {
				quotaDirs = append(quotaDirs, dir)
				return nil
			}

			cfg := currentRunConfig()
			cfg.VM = vmSelection{Name: "source", Directory: source}
			cfg.Stdout, cfg.Stderr = &bytes.Buffer{}, &bytes.Buffer{}
			cfg.Hooks = hooks
			cfg.Hardened = true
			cfg.Disposable = true
			cfg.RollbackSnapshot = ""

			err := runVMWithConfig(cfg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("runVMWithConfig() error = %v, want %q", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatalf("runVMWithConfig() error = %v", err)
			}
			if !heldAtClone {
				t.Error("source run.lock not held while cloning")
			}
			if booted != tt.wantBoots {
				t.Fatalf("booted = %v, want %v", booted, tt.wantBoots)
			}
			if heldAtBoot {
				t.Error("source run.lock still held at boot")
			}
			if sourceHeld() {
				t.Error("source run.lock held after the run")
			}
			if want := []string{clonePath}; tt.wantBoots && !reflect.DeepEqual(quotaDirs, want) {
				t.Errorf("quota applied to %q, want %q", quotaDirs, want)
			}
			if !tt.wantBoots && len(quotaDirs) > 0 {
				t.Errorf("quota applied to %q for a failed clone", quotaDirs)
			}
		})
	}
}

func TestRunHelpHardened(t *testing.T) {
	var buf bytes.Buffer
	printRunUsage(&buf)
	for _, want := range []string{"-hardened", "-from-disk-snapshot <name>", "cove run -vm base -hardened -from-disk-snapshot clean -headless"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("run help missing %q", want)
		}
	}
}

func TestRunVMWithConfigHardenedRequiresClone(t *testing.T) {
	isolateHardenedTestHome(t)
	cfg := currentRunConfig()
	cfg.Hardened = true
	cfg.Disposable = false
	cfg.RollbackSnapshot = ""
	cfg.EphemeralForkParent = ""
	if err := runVMWithConfig(cfg); err == nil || !strings.Contains(err.Error(), "requires a disposable") {
		t.Fatalf("runVMWithConfig() error = %v, want clone requirement", err)
	}
}

func TestRunVMWithConfigHardenedRejectsWindows(t *testing.T) {
	isolateHardenedTestHome(t)
	hooks, _ := stubAcquireRunLockHook(t)
	hooks.SetupDisposableClone = func(DisposableSetupOptions) (disposable.Clone, error) {
		t.Fatal("cloned a Windows VM under -hardened")
		return disposable.Clone{}, nil
	}
	cfg := currentRunConfig()
	cfg.Hooks = hooks
	cfg.Hardened = true
	cfg.Disposable = true
	cfg.Windows = true
	cfg.Linux = false
	if err := runVMWithConfig(cfg); err == nil || !strings.Contains(err.Error(), "not windows") {
		t.Fatalf("runVMWithConfig() error = %v, want Windows refused", err)
	}
}

func TestRunVMWithConfigCloneRejectsDisk(t *testing.T) {
	isolateHardenedTestHome(t)
	for _, rollback := range []string{"", "clean"} {
		cfg := currentRunConfig()
		cfg.Disposable = rollback == ""
		cfg.RollbackSnapshot = rollback
		cfg.VMRun.DiskPath = "/Users/x/other.img"
		if err := runVMWithConfig(cfg); err == nil || !strings.Contains(err.Error(), "-disk is not compatible") {
			t.Errorf("rollback %q: runVMWithConfig() error = %v, want -disk rejection", rollback, err)
		}
	}
}

func TestCheckHardenedMarker(t *testing.T) {
	plain, marked := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(marked, hardenedMarkerFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		dir      string
		hardened bool
		wantErr  bool
	}{
		{plain, false, false},
		{plain, true, false},
		{marked, true, false},
		{marked, false, true},
	}
	for _, tt := range tests {
		err := checkHardenedMarker(tt.dir, tt.hardened)
		if (err != nil) != tt.wantErr {
			t.Errorf("checkHardenedMarker(%s, %v) = %v, want error %v", tt.dir, tt.hardened, err, tt.wantErr)
		}
	}
	if !slices.Contains(cloneOptionalFiles("macOS"), hardenedMarkerFile) || !slices.Contains(cloneOptionalFiles("Linux"), hardenedMarkerFile) {
		t.Error("cloneOptionalFiles drops the hardened marker, so a clone of a marked VM would run unhardened")
	}
}

func TestRunVMWithConfigRefusesMarkedVM(t *testing.T) {
	home := isolateHardenedTestHome(t)
	dir := filepath.Join(home, "leftover")
	writeHardenedFixture(t, dir)
	if err := os.WriteFile(filepath.Join(dir, hardenedMarkerFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	hooks, _ := stubAcquireRunLockHook(t)
	hooks.RunMacOSVM = func(vmrun.RunConfig, vmrun.HostConfig, *RunBundle, runMetricRecorder) error {
		t.Fatal("marked VM booted without -hardened")
		return nil
	}
	for _, disposable := range []bool{false, true} {
		cfg := currentRunConfig()
		cfg.VM = vmSelection{Name: "leftover", Directory: dir}
		cfg.Hooks = hooks
		cfg.Hardened = false
		cfg.Disposable = disposable
		cfg.RollbackSnapshot = ""
		if err := runVMWithConfig(cfg); err == nil || !strings.Contains(err.Error(), "untrusted workload") {
			t.Errorf("disposable %v: runVMWithConfig() error = %v, want marker refusal", disposable, err)
		}
	}
}

// TestBootRefusesMarkedVM checks the marker at the boot functions,
// which install, up and utm call without runVMWithConfig. Both return
// before touching the VM.
func TestBootRefusesMarkedVM(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, hardenedMarkerFile), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// If a marker check goes missing, invalid settings make the boot
	// function fail fast instead of fetching install media.
	saveGlobals(t, &cpuCount, &memoryGB)
	cpuCount, memoryGB = 0, 0
	unmarked := t.TempDir()
	tests := []struct {
		dir      string
		hardened bool
		want     string
	}{
		{dir, false, "untrusted workload"},
		{unmarked, true, "boots only a hardened clone"},
	}
	for name, boot := range map[string]func(vmrun.RunConfig, vmrun.HostConfig, *RunBundle, runMetricRecorder) error{
		"macOS": runMacOSVMWithConfig,
		"Linux": runLinuxVMWithConfig,
	} {
		for _, tt := range tests {
			hc := vmrun.HostConfig{VMDir: tt.dir, VMName: "vm", Hardened: tt.hardened}
			if err := boot(vmrun.RunConfig{}, hc, nil, nil); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("%s boot (hardened %v) error = %v, want %q", name, tt.hardened, err, tt.want)
			}
		}
	}
}

func TestRunWillResumeFromSuspendSkipResume(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(suspendStatePathForVM(dir), []byte("saved vm state"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := vmSelection{Name: "vm", Directory: dir}
	if !runWillResumeFromSuspend(vmrun.RunConfig{}, target) {
		t.Fatal("runWillResumeFromSuspend() = false with saved state, want true")
	}
	if runWillResumeFromSuspend(vmrun.RunConfig{SkipResume: true}, target) {
		t.Fatal("runWillResumeFromSuspend() = true with SkipResume")
	}
}

func TestHardenedQuotaGB(t *testing.T) {
	const gib = 1 << 30
	tests := []struct {
		name  string
		sizes map[string]int64
		want  uint64
	}{
		{"empty", nil, 1},
		{"64 GiB disk", map[string]int64{"disk.img": 64 * gib, "aux.img": 32 << 20}, 70},
		{"exact", map[string]int64{"disk.img": 8e9}, 9},
		{"one over", map[string]int64{"disk.img": 8e9, "aux.img": 1}, 10},
		{"nested", map[string]int64{"disk.img": 1e9, "logs/run.log": 1}, 3},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			for name, size := range tt.sizes {
				path := filepath.Join(dir, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				f, err := os.Create(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := f.Truncate(size); err != nil {
					t.Fatal(err)
				}
				f.Close()
			}
			got, err := hardenedQuotaGB(dir)
			if err != nil || got != tt.want {
				t.Fatalf("hardenedQuotaGB() = %d, %v; want %d", got, err, tt.want)
			}
		})
	}
}

func TestLimitHardenedClone(t *testing.T) {
	isolateHardenedTestHome(t)
	tests := []struct {
		name      string
		supported bool
		applyErr  error
		wantApply bool
		wantWarn  string
	}{
		{name: "applied", supported: true, wantApply: true},
		{name: "unsupported", wantWarn: "no APFS directory quotas"},
		{name: "apply fails", supported: true, applyErr: errors.New("boom"), wantApply: true, wantWarn: "no disk quota"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "disk.img"), []byte("d"), 0o600); err != nil {
				t.Fatal(err)
			}
			hardenedQuotaSupported = func() bool { return tt.supported }
			var applied bool
			applyHardenedQuota = func(got string, gb uint64) error {
				applied = true
				if got != dir || gb != 2 {
					t.Errorf("applyHardenedQuota(%q, %d), want (%q, 2)", got, gb, dir)
				}
				return tt.applyErr
			}
			var w bytes.Buffer
			limitHardenedClone(&w, dir)
			if applied != tt.wantApply {
				t.Errorf("applied = %v, want %v", applied, tt.wantApply)
			}
			if tt.wantWarn == "" && w.Len() > 0 || !strings.Contains(w.String(), tt.wantWarn) {
				t.Errorf("output = %q, want warning %q", w.String(), tt.wantWarn)
			}
		})
	}
}
