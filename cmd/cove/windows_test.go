package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	privvz "github.com/tmc/apple/private/virtualization"
	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/cove/internal/vmrun"
	"github.com/tmc/cove/internal/wintransport"
)

func TestParseWindowsGraphicsMode(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    windowsGraphics
		wantErr bool
	}{
		{name: "default", input: "", want: windowsGraphicsVirtio},
		{name: "linear framebuffer", input: "linear-framebuffer", want: windowsGraphicsLinearFramebuffer},
		{name: "linear alias", input: "linear", want: windowsGraphicsLinearFramebuffer},
		{name: "virtio", input: "virtio", want: windowsGraphicsVirtio},
		{name: "bad", input: "ramfb", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWindowsGraphicsMode(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseWindowsGraphicsMode(%q) error = nil", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseWindowsGraphicsMode(%q): %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("parseWindowsGraphicsMode(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestParseWindowsMediaTopology(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    windowsMediaTopology
		wantErr bool
	}{
		{name: "default", input: "", want: windowsMediaFull},
		{name: "full", input: "full", want: windowsMediaFull},
		{name: "minimal", input: "minimal", want: windowsMediaMinimal},
		{name: "probe", input: "probe", want: windowsMediaProbe},
		{name: "case insensitive", input: "MINIMAL", want: windowsMediaMinimal},
		{name: "whitespace", input: " probe ", want: windowsMediaProbe},
		{name: "typo", input: "minimial", wantErr: true},
		{name: "unknown", input: "none", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWindowsMediaTopology(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseWindowsMediaTopology(%q) error = nil", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseWindowsMediaTopology(%q): %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("parseWindowsMediaTopology(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestWindowsPublicEntitlementPMU(t *testing.T) {
	platform := vz.NewVZGenericPlatformConfiguration()
	cap := probeWindowsVZPMUCapability(platform)
	if !cap.VirtualizationEntitlement || cap.PrivateVirtualization || !cap.SelectorAvailable {
		t.Skip(cap.summary())
	}
	t.Log(cap.summary())
	if err := enableWindowsVZPMUEmulation(platform, "run", vmrun.RunConfig{}, vmrun.HostConfig{}); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsNativePMU(t *testing.T) {
	config, err := buildWindowsBaseConfigurationForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	id := objc.Send[objc.ID](config.ID, objc.Sel("platform"))
	platform := privvz.VZGenericPlatformConfiguration{VZGenericPlatformConfiguration: vz.VZGenericPlatformConfigurationFromID(id)}
	if enabled, err := platform.PerformanceMonitoringUnitEmulationEnabled(); err != nil || !enabled {
		t.Fatalf("PMU emulation = %v, %v", enabled, err)
	}
}

func TestWindowsVZExtensions(t *testing.T) {
	for _, tt := range []struct {
		name   string
		nested bool
	}{
		{"ordinary", false},
		{"nested", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := vz.NewVZGenericPlatformConfiguration()
			platform := privvz.VZGenericPlatformConfiguration{VZGenericPlatformConfiguration: config}
			if tt.nested {
				if !nestedVirtualizationSupported() || !platform.CanSetVirtualizationHostExtensionEnabled() {
					t.Skip("nested VHE unavailable")
				}
				config.SetNestedVirtualizationEnabled(true)
			}
			if err := enableWindowsVZExtensions(config); err != nil {
				t.Fatal(err)
			}
			if platform.CanVirtualizationHostExtensionEnabled() {
				if got, err := platform.VirtualizationHostExtensionEnabled(); err != nil || got != tt.nested {
					t.Errorf("VHE = %t, %v, want %t", got, err, tt.nested)
				}
			}
			if platform.CanSetFineGrainedTrapsEmulationEnabled() && platform.CanFineGrainTrapsEmulationEnabled() {
				if got, err := platform.FineGrainTrapsEmulationEnabled(); err != nil || !got {
					t.Errorf("FGT = %t, %v, want true", got, err)
				}
			}
		})
	}
}

func TestWindowsAudioOutput(t *testing.T) {
	t.Setenv("COVE_WINDOWS_MEDIA_TOPOLOGY", "full")
	config, err := buildWindowsBaseConfigurationForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	devices := config.AudioDevices()
	if len(devices) != 1 {
		t.Fatalf("audio devices = %d, want 1", len(devices))
	}
	sound := vz.VZVirtioSoundDeviceConfigurationFromID(devices[0].GetID())
	streams := sound.Streams()
	if len(streams) != 1 {
		t.Fatalf("audio streams = %d, want 1", len(streams))
	}
	output := vz.VZVirtioSoundDeviceOutputStreamConfigurationFromID(streams[0].GetID())
	if output.Sink().GetID() == 0 {
		t.Fatal("audio output has no host sink")
	}
}

func TestWindowsVZDevices(t *testing.T) {
	old := windowsVZEntitlementProbe
	t.Cleanup(func() { windowsVZEntitlementProbe = old })
	for _, tt := range []struct {
		serial, graphics string
		private, wantErr bool
	}{
		{"", "", false, false},
		{"virtio", "virtio", false, false},
		{"pl011", "", false, true},
		{"16550", "", false, true},
		{"", "linear", false, true},
		{"pl011", "linear", true, false},
		{"16550", "virtio", true, false},
	} {
		windowsVZEntitlementProbe = func(key string) (bool, error) { return key == "com.apple.private.virtualization" && tt.private, nil }
		err := checkWindowsVZDevices(vmrun.RunConfig{WindowsSerialMode: tt.serial, WindowsGraphicsMode: tt.graphics})
		if (err != nil) != tt.wantErr {
			t.Errorf("%+v: %v", tt, err)
		}
	}
}

func TestArchiveWindowsNVRAM(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "efi.nvram")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := archiveWindowsNVRAM(dir); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("stale store: %v", err)
	}
	matches, err := filepath.Glob(filepath.Join(dir, "previous-efi-*", "efi.nvram"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("backup = %v, %v", matches, err)
	}
}

func TestWindowsProbeTopology(t *testing.T) {
	t.Setenv("COVE_WINDOWS_MEDIA_TOPOLOGY", "probe")
	config, err := buildWindowsBaseConfigurationForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name      string
		got, want int
	}{
		{"audio", len(config.AudioDevices()), 0},
		{"socket", len(config.SocketDevices()), 0},
		{"balloon", len(config.MemoryBalloonDevices()), 1},
		{"keyboard", len(config.Keyboards()), 1},
		{"pointing", len(config.PointingDevices()), 1},
	} {
		if tt.got != tt.want {
			t.Errorf("%s devices = %d, want %d", tt.name, tt.got, tt.want)
		}
	}
}

func TestParseWindowsSerialMode(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    windowsSerial
		wantErr bool
	}{
		{name: "default", input: "", want: windowsSerialVirtio},
		{name: "virtio", input: "virtio", want: windowsSerialVirtio},
		{name: "pl011", input: "pl011", want: windowsSerialPL011},
		{name: "16550", input: "16550", want: windowsSerial16550},
		{name: "bad", input: "com1", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseWindowsSerialMode(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseWindowsSerialMode(%q) error = nil", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseWindowsSerialMode(%q): %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("parseWindowsSerialMode(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestWindowsISOLabel(t *testing.T) {
	got := windowsISOLabel("/tmp/26100.4349.250607-1500.ge_release_svc_refresh_CLIENTCONSUMER_RET_A64FRE_en-us.esd")
	const want = "26100.4349.250607-1500"
	if got != want {
		t.Fatalf("windowsISOLabel() = %q, want %q", got, want)
	}
}

func TestLooksWindowsISOName(t *testing.T) {
	tests := []struct {
		name string
		want bool
	}{
		{name: "windows.iso", want: true},
		{name: "Win11_ARM64.iso", want: true},
		{name: "26100.4349_CLIENTCONSUMER_RET_A64FRE_en-us.iso", want: true},
		{name: "darwin.iso", want: false},
		{name: "ubuntu.iso", want: false},
	}
	for _, tt := range tests {
		if got := looksWindowsISOName(tt.name); got != tt.want {
			t.Fatalf("looksWindowsISOName(%q) = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestWindowsLinearFramebufferGraphicsDevice(t *testing.T) {
	requirePrivateVirtualization(t)
	if privvz.GetVZLinearFramebufferGraphicsDeviceConfigurationClass().Class() == 0 {
		t.Skip("_VZLinearFramebufferGraphicsDeviceConfiguration unavailable")
	}

	oldMode := windowsGraphicsMode
	oldDisplays := displays
	t.Cleanup(func() {
		windowsGraphicsMode = oldMode
		displays = oldDisplays
	})
	windowsGraphicsMode = string(windowsGraphicsLinearFramebuffer)
	displays = nil

	config, err := buildWindowsBaseConfigurationForTest(t)
	if err != nil {
		t.Fatal(err)
	}

	arrayID := objc.Send[objc.ID](config.ID, objc.Sel("graphicsDevices"))
	if arrayID == 0 {
		t.Fatal("graphicsDevices = nil")
	}
	graphics := foundation.NSArrayFromID(arrayID)
	if got := graphics.Count(); got != 1 {
		t.Fatalf("graphicsDevices count = %d, want 1", got)
	}
	if _, err := config.ValidateWithError(); err != nil {
		if strings.Contains(err.Error(), "Virtualization is not available") {
			t.Skipf("Virtualization.framework unavailable: %v", err)
		}
		t.Fatalf("ValidateWithError: %v", err)
	}
}

func TestWindowsVolumeMountConfig(t *testing.T) {
	hostDir := t.TempDir()
	oldVolumes := volumes
	t.Cleanup(func() { volumes = oldVolumes })
	volumes = volumeSlice{{HostPath: hostDir, Tag: "tmc"}}

	config, err := buildWindowsBaseConfigurationForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(config.DirectorySharingDevices()); got != 1 {
		t.Fatalf("DirectorySharingDevices count = %d, want 1", got)
	}
}

func TestPrivateWindowsCPUEmulatorValidation(t *testing.T) {
	if os.Getenv("COVE_EXPERIMENT_PRIVATE_CPU_EMULATOR") != "1" {
		t.Skip("set COVE_EXPERIMENT_PRIVATE_CPU_EMULATOR=1 to run private CPU emulator validation")
	}
	if privvz.GetVZCustomCPUEmulatorConfigurationClass().Class() == 0 {
		t.Skip("_VZCustomCPUEmulatorConfiguration unavailable")
	}

	config, err := buildWindowsBaseConfigurationForTest(t)
	if err != nil {
		t.Fatal(err)
	}
	privateConfig := privvz.VZVirtualMachineConfiguration{VZVirtualMachineConfiguration: config}
	if !privateConfig.CanSetCPUEmulator() {
		t.Skip("_setCPUEmulator: unavailable")
	}

	emulator := privvz.NewVZCustomCPUEmulatorConfiguration()
	if emulator.ID == 0 {
		t.Fatal("NewVZCustomCPUEmulatorConfiguration returned nil")
	}
	url := foundation.NewURLFileURLWithPath("/bin/true")
	if url.ID == 0 {
		t.Fatal("NewURLFileURLWithPath returned nil")
	}
	emulator.SetEmulatorURL(url)
	emulator.SetMemorySize(foundation.NewNumberWithUnsignedLongLong(64 << 20))
	emulator.SetOptions("")
	if err := privateConfig.SetCPUEmulator(emulator); err != nil {
		t.Fatalf("SetCPUEmulator: %v", err)
	}
	if got, err := privateConfig.CpuEmulator(); err != nil {
		t.Fatalf("CpuEmulator: %v", err)
	} else if got == nil {
		t.Fatal("CpuEmulator returned nil after SetCPUEmulator")
	}
	if _, err := config.ValidateWithError(); err != nil {
		t.Fatalf("ValidateWithError: %v", err)
	}
}

func buildWindowsBaseConfigurationForTest(t *testing.T) (vz.VZVirtualMachineConfiguration, error) {
	t.Helper()

	if !windowsVZPMUSelectorProbe(vz.NewVZGenericPlatformConfiguration().ID) {
		t.Skip("PMU emulation unavailable")
	}
	oldProbe := windowsVZEntitlementProbe
	t.Cleanup(func() { windowsVZEntitlementProbe = oldProbe })
	windowsVZEntitlementProbe = func(key string) (bool, error) {
		if key == "com.apple.security.virtualization" {
			return true, nil
		}
		return oldProbe(key)
	}
	oldVMDir := vmDir
	oldCPU := cpuCount
	oldMemory := memoryGB
	oldNetwork := networkMode
	oldSerial := serialOutput
	oldWindowsSerial := windowsSerialMode
	oldGDB := gdbAddress
	oldVNC := vncAddress
	oldVNCBonjour := vncBonjourService
	oldWindowsBackend := windowsBackendMode
	oldVolumes := volumes
	oldShareDir := shareDir
	t.Cleanup(func() {
		vmDir = oldVMDir
		cpuCount = oldCPU
		memoryGB = oldMemory
		networkMode = oldNetwork
		serialOutput = oldSerial
		windowsSerialMode = oldWindowsSerial
		windowsBackendMode = oldWindowsBackend
		gdbAddress = oldGDB
		vncAddress = oldVNC
		vncBonjourService = oldVNCBonjour
		volumes = oldVolumes
		shareDir = oldShareDir
	})

	vmDir = t.TempDir()
	cpuCount = 2
	memoryGB = 4
	networkMode = "none"
	serialOutput = "none"
	windowsSerialMode = string(windowsSerialVirtio)
	windowsBackendMode = ""
	gdbAddress = ""
	vncAddress = ""
	vncBonjourService = ""
	shareDir = ""

	disk := filepath.Join(vmDir, "windows-disk.img")
	if err := createDiskImage(disk, 1); err != nil {
		t.Fatalf("createDiskImage: %v", err)
	}
	return buildWindowsVMConfiguration(disk)
}

func TestWarnWindowsVZBackend(t *testing.T) {
	windowsVZBackendWarning = sync.Once{}
	t.Cleanup(func() { windowsVZBackendWarning = sync.Once{} })
	var buf bytes.Buffer
	warnWindowsVZBackend(&buf)
	warnWindowsVZBackend(&buf)
	got := buf.String()
	if n := strings.Count(got, "\n"); n != 1 {
		t.Fatalf("warnWindowsVZBackend wrote %d lines, want 1: %q", n, got)
	}
	for _, want := range []string{"windows-backend=vz is experimental", "qualified host", "Windows GOP shim", "cove-screen guest agent", "does not fall back to qemu"} {
		if !strings.Contains(got, want) {
			t.Fatalf("warning = %q, want it to mention %q", got, want)
		}
	}
}

func TestEnableWindowsVZPMUPreflight(t *testing.T) {
	tests := []struct {
		name     string
		selector bool
		vzEnt    bool
		privEnt  bool
		action   string
		rc       vmrun.RunConfig
		hc       vmrun.HostConfig
		wantSub  []string
	}{
		{
			name:     "missing selector",
			selector: false,
			vzEnt:    true,
			action:   "run",
			hc:       vmrun.HostConfig{VMName: "win11"},
			wantSub:  []string{"capability preflight failed", "private PMU selector unavailable", "pmu-selector=false", "cove run -windows -windows-backend qemu -vm win11"},
		},
		{
			name:     "missing virtualization entitlement",
			selector: true,
			vzEnt:    false,
			action:   "install",
			rc:       vmrun.RunConfig{ISOPath: "/isos/Win11.iso"},
			hc:       vmrun.HostConfig{VMName: "win11"},
			wantSub:  []string{"capability preflight failed", "com.apple.security.virtualization", "cove install -windows -windows-backend qemu -vm win11 -iso /isos/Win11.iso"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			oldSel := windowsVZPMUSelectorProbe
			oldEnt := windowsVZEntitlementProbe
			t.Cleanup(func() {
				windowsVZPMUSelectorProbe = oldSel
				windowsVZEntitlementProbe = oldEnt
			})
			windowsVZPMUSelectorProbe = func(objc.ID) bool { return tt.selector }
			windowsVZEntitlementProbe = func(key string) (bool, error) {
				switch key {
				case "com.apple.security.virtualization":
					return tt.vzEnt, nil
				case "com.apple.private.virtualization":
					return tt.privEnt, nil
				default:
					return false, nil
				}
			}

			err := enableWindowsVZPMUEmulation(vz.NewVZGenericPlatformConfiguration(), tt.action, tt.rc, tt.hc)
			if err == nil {
				t.Fatal("enableWindowsVZPMUEmulation succeeded, want preflight error")
			}
			for _, sub := range tt.wantSub {
				if !strings.Contains(err.Error(), sub) {
					t.Errorf("error = %q, want substring %q", err.Error(), sub)
				}
			}
		})
	}
}

func TestWindowsQEMURerunHint(t *testing.T) {
	tests := []struct {
		name   string
		action string
		rc     vmrun.RunConfig
		hc     vmrun.HostConfig
		want   string
	}{
		{
			name:   "run default",
			action: "run",
			want:   "cove run -windows -windows-backend qemu",
		},
		{
			name:   "run named vm omits iso",
			action: "run",
			rc:     vmrun.RunConfig{ISOPath: "/path/win.iso"},
			hc:     vmrun.HostConfig{VMName: "win11"},
			want:   "cove run -windows -windows-backend qemu -vm win11",
		},
		{
			name:   "install with iso",
			action: "install",
			rc:     vmrun.RunConfig{ISOPath: "/path/win.iso"},
			hc:     vmrun.HostConfig{VMName: "win11"},
			want:   "cove install -windows -windows-backend qemu -vm win11 -iso /path/win.iso",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := windowsQEMURerunHint(tt.action, tt.rc, tt.hc); got != tt.want {
				t.Fatalf("windowsQEMURerunHint() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestEnsureWindowsVZInstallerMediaISOvsDMG(t *testing.T) {
	t.Run("iso is returned read-only without working dmg copy", func(t *testing.T) {
		dir := t.TempDir()
		isoFile := filepath.Join(dir, "Win11_ARM64.iso")
		if err := os.WriteFile(isoFile, []byte("iso-data"), 0o444); err != nil {
			t.Fatal(err)
		}
		got, err := ensureWindowsVZInstallerMedia(vmrun.RunConfig{ISOPath: isoFile}, vmrun.HostConfig{VMDir: dir})
		if err != nil {
			t.Fatalf("ensureWindowsVZInstallerMedia(iso): %v", err)
		}
		if got != isoFile {
			t.Fatalf("media = %q, want %q", got, isoFile)
		}
		if _, err := os.Stat(filepath.Join(dir, "installer-working.dmg")); !os.IsNotExist(err) {
			t.Fatalf("unexpected installer-working.dmg created for .iso input: %v", err)
		}
		testEP := wintransport.EndpointConfig{
			Version:    1,
			URL:        "https://192.168.64.1:49191",
			Token:      strings.Repeat("a1", 32),
			CertSHA256: strings.Repeat("b2", 32),
			Generation: 1,
		}
		if err := syncInstallerMedia(got, testEP); err != nil {
			t.Fatalf("syncInstallerMedia(iso): %v", err)
		}
	})

	t.Run("dmg is copied to working dmg", func(t *testing.T) {
		dir := t.TempDir()
		dmgFile := filepath.Join(dir, "installer.dmg")
		if err := os.WriteFile(dmgFile, []byte("dmg-data"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ensureWindowsVZInstallerMedia(vmrun.RunConfig{ISOPath: dmgFile}, vmrun.HostConfig{VMDir: dir})
		if err != nil {
			t.Fatalf("ensureWindowsVZInstallerMedia(dmg): %v", err)
		}
		want := filepath.Join(dir, "installer-working.dmg")
		if got != want {
			t.Fatalf("media = %q, want %q", got, want)
		}
	})

	t.Run("prepareVZInstallerMedia rejects iso", func(t *testing.T) {
		dir := t.TempDir()
		isoFile := filepath.Join(dir, "Win11_ARM64.iso")
		if err := os.WriteFile(isoFile, []byte("iso-data"), 0o444); err != nil {
			t.Fatal(err)
		}
		if _, err := prepareVZInstallerMedia(isoFile, dir); err == nil {
			t.Fatal("prepareVZInstallerMedia accepted .iso input")
		}
	})
}

func TestRunVMWithConfigWindowsDoesNotClobberRuntimeStateWhenLocked(t *testing.T) {
	dir := t.TempDir()
	oldVMName, oldVMDir := vmName, vmDir
	t.Cleanup(func() {
		vmName = oldVMName
		vmDir = oldVMDir
	})
	vmName = "win"
	vmDir = dir

	held, err := AcquireRunLock(dir)
	if err != nil {
		t.Fatalf("AcquireRunLock: %v", err)
	}
	defer held.Release()

	sentinel := `{"state":"running","phase":"booted","pid":424242}` + "\n"
	statePath := filepath.Join(dir, vmRuntimeStateFile)
	if err := os.WriteFile(statePath, []byte(sentinel), 0o644); err != nil {
		t.Fatal(err)
	}

	hooks := defaultRunHooks()
	hooks.ConsumeRunBudget = func(string, int) (int, error) { return 0, nil }

	cfg := currentRunConfig()
	cfg.Windows = true
	cfg.Linux = false
	cfg.Hooks = hooks
	cfg.Stdout = &bytes.Buffer{}
	cfg.Stderr = &bytes.Buffer{}

	err = runVMWithConfig(cfg)
	if !errors.Is(err, ErrRunLockHeld) {
		t.Fatalf("runVMWithConfig(windows) error = %v, want ErrRunLockHeld", err)
	}
	got, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read runtime.json: %v", err)
	}
	if string(got) != sentinel {
		t.Fatalf("runtime.json clobbered:\ngot:  %q\nwant: %q", string(got), sentinel)
	}
}

func TestInstallWindowsVZVMWithConfigRequiresRunLock(t *testing.T) {
	dir := t.TempDir()
	held, err := AcquireRunLock(dir)
	if err != nil {
		t.Fatalf("AcquireRunLock: %v", err)
	}
	defer held.Release()

	err = installWindowsVZVMWithConfig(vmrun.RunConfig{CPUCount: 2, MemoryGB: 4}, vmrun.HostConfig{VMDir: dir}, io.Discard)
	if !errors.Is(err, ErrRunLockHeld) {
		t.Fatalf("installWindowsVZVMWithConfig error = %v, want ErrRunLockHeld", err)
	}
}

func TestRunWindowsVZUpPipelineForceContinuousLock(t *testing.T) {
	t.Run("blocked by held run.lock without removing disk", func(t *testing.T) {
		dir := t.TempDir()
		oldVMName, oldVMDir := vmName, vmDir
		oldInstall, oldBoot := windowsVZUpInstallLocked, windowsVZUpBoot
		t.Cleanup(func() {
			vmName, vmDir = oldVMName, oldVMDir
			windowsVZUpInstallLocked, windowsVZUpBoot = oldInstall, oldBoot
		})
		vmName = "win-force"
		vmDir = dir

		disk := filepath.Join(dir, "windows-disk.img")
		if err := os.WriteFile(disk, []byte("existing-disk"), 0o600); err != nil {
			t.Fatal(err)
		}
		held, err := AcquireRunLock(dir)
		if err != nil {
			t.Fatalf("AcquireRunLock: %v", err)
		}
		defer held.Release()

		installCalled := false
		windowsVZUpInstallLocked = func(vmrun.RunConfig, vmrun.HostConfig, io.Writer) error {
			installCalled = true
			return nil
		}
		windowsVZUpBoot = func(upConfig, vmSelection) error {
			t.Fatal("boot called despite held run.lock")
			return nil
		}

		err = runWindowsVZUpPipeline(upConfig{force: true})
		if !errors.Is(err, ErrRunLockHeld) {
			t.Fatalf("runWindowsVZUpPipeline(-force) error = %v, want ErrRunLockHeld", err)
		}
		if installCalled {
			t.Fatal("install called despite held run.lock")
		}
		if _, err := os.Stat(disk); err != nil {
			t.Fatalf("existing disk removed while run.lock held: %v", err)
		}
	})

	t.Run("holds run.lock across force remove and install then releases before boot", func(t *testing.T) {
		dir := t.TempDir()
		oldVMName, oldVMDir := vmName, vmDir
		oldInstall, oldBoot := windowsVZUpInstallLocked, windowsVZUpBoot
		t.Cleanup(func() {
			vmName, vmDir = oldVMName, oldVMDir
			windowsVZUpInstallLocked, windowsVZUpBoot = oldInstall, oldBoot
		})
		vmName = "win-force-ok"
		vmDir = dir

		disk := filepath.Join(dir, "windows-disk.img")
		if err := os.WriteFile(disk, []byte("existing-disk"), 0o600); err != nil {
			t.Fatal(err)
		}

		var installRan, bootRan bool
		windowsVZUpInstallLocked = func(vmrun.RunConfig, vmrun.HostConfig, io.Writer) error {
			installRan = true
			if _, err := os.Stat(disk); !os.IsNotExist(err) {
				t.Fatalf("existing disk still present during locked install: %v", err)
			}
			probe, err := AcquireRunLock(dir)
			if err == nil {
				probe.Release()
				t.Fatal("run.lock was not held during locked install")
			}
			if !errors.Is(err, ErrRunLockHeld) {
				t.Fatalf("probe run.lock error = %v, want ErrRunLockHeld", err)
			}
			return nil
		}
		windowsVZUpBoot = func(upConfig, vmSelection) error {
			bootRan = true
			if isoPath != "" {
				t.Errorf("boot still has installer %q", isoPath)
			}
			probe, err := AcquireRunLock(dir)
			if err != nil {
				t.Fatalf("run.lock still held at boot step: %v", err)
			}
			probe.Release()
			return nil
		}

		savedISO := isoPath
		defer func() { isoPath = savedISO }()
		isoPath = "windows.esd"
		if err := runWindowsVZUpPipeline(upConfig{force: true}); err != nil {
			t.Fatalf("runWindowsVZUpPipeline(-force): %v", err)
		}
		if isoPath != "windows.esd" {
			t.Error("installer flag not restored")
		}
		if !installRan || !bootRan {
			t.Fatalf("installRan=%v bootRan=%v, want both true", installRan, bootRan)
		}
	})
}

func TestPickDistinctLocalTCPPortRetryBound(t *testing.T) {
	oldPicker := windowsPickFreeLocalTCPPort
	t.Cleanup(func() { windowsPickFreeLocalTCPPort = oldPicker })

	var calls int
	windowsPickFreeLocalTCPPort = func() (int, error) {
		calls++
		return 32024, nil
	}

	s := defaultWindowsNetworkSettings()
	s.AgentHostPort = 32024
	s.UserAgentHostPort = 0
	var cfg windowsQEMUConfig
	err := applyWindowsNetworkSettings(&cfg, s)
	if err == nil {
		t.Fatal("applyWindowsNetworkSettings succeeded when port picker always collided")
	}
	if !strings.Contains(err.Error(), "failed to avoid port 32024") {
		t.Fatalf("error = %v, want retry bound message", err)
	}
	if calls != maxWindowsPortPickAttempts {
		t.Fatalf("port picker called %d times, want %d", calls, maxWindowsPortPickAttempts)
	}
}

func TestDefaultWindowsUEFIShellPathAvoidsTmp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("COVE_WINDOWS_UEFI_SHELL", "")
	if got := defaultWindowsUEFIShellPath(); got != "" {
		t.Fatalf("defaultWindowsUEFIShellPath() = %q, want empty when unconfigured", got)
	}
	custom := filepath.Join(t.TempDir(), "shellaa64.efi")
	t.Setenv("COVE_WINDOWS_UEFI_SHELL", custom)
	if got := defaultWindowsUEFIShellPath(); got != custom {
		t.Fatalf("defaultWindowsUEFIShellPath() = %q, want %q", got, custom)
	}
}
