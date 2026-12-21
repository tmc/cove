package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/tmc/cove/internal/vmconfig"
)

func TestParseSandboxLevel(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		input   string
		want    SandboxLevel
		wantErr bool
	}{
		{name: "empty", input: "", want: SandboxLevelUnset},
		{name: "minimal", input: "minimal", want: SandboxLevelMinimal},
		{name: "strict", input: "strict", want: SandboxLevelStrict},
		{name: "host containment", input: "host-containment", want: SandboxLevelHostContainment},
		{name: "containment alias", input: "containment", want: SandboxLevelHostContainment},
		{name: "none alias", input: "none", want: SandboxLevelUnset},
		{name: "invalid", input: "hard", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := ParseSandboxLevel(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParseSandboxLevel(%q) error = nil, want error", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSandboxLevel(%q) error = %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("ParseSandboxLevel(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestSandboxPolicyEffectiveBehavior(t *testing.T) {
	t.Parallel()

	cliVolumes := []vmconfig.VolumeMount{
		{HostPath: "/tmp/cli", Tag: "cli"},
	}
	savedVolumes := []vmconfig.VolumeMount{
		{HostPath: "/tmp/saved", Tag: "saved"},
	}
	savedFolders := []SharedFolderEntry{
		{Path: "/tmp/share", Tag: "share"},
	}

	tests := []struct {
		name          string
		policy        SandboxPolicy
		requestedNet  string
		explicitNet   bool
		wantNet       string
		wantNetErr    bool
		wantVolumes   int
		wantFolders   int
		wantVsock     bool
		wantRosetta   bool
		wantProxy     bool
		wantUpgrade   bool
		wantProvision bool
	}{
		{
			name:          "no sandbox keeps explicit settings",
			policy:        SandboxPolicy{},
			requestedNet:  "nat",
			explicitNet:   true,
			wantNet:       "nat",
			wantVolumes:   1,
			wantFolders:   1,
			wantVsock:     true,
			wantRosetta:   true,
			wantProxy:     true,
			wantUpgrade:   true,
			wantProvision: true,
		},
		{
			name:          "minimal defaults network to none and drops sharing",
			policy:        SandboxPolicy{Level: SandboxLevelMinimal},
			requestedNet:  "nat",
			explicitNet:   false,
			wantNet:       "none",
			wantVolumes:   0,
			wantFolders:   0,
			wantVsock:     true,
			wantRosetta:   true,
			wantProxy:     true,
			wantUpgrade:   false,
			wantProvision: false,
		},
		{
			name:          "minimal preserves explicit network choice",
			policy:        SandboxPolicy{Level: SandboxLevelMinimal},
			requestedNet:  "bridged:en0",
			explicitNet:   true,
			wantNet:       "bridged:en0",
			wantVolumes:   0,
			wantFolders:   0,
			wantVsock:     true,
			wantRosetta:   true,
			wantProxy:     true,
			wantUpgrade:   false,
			wantProvision: false,
		},
		{
			name:          "strict rejects non-none network",
			policy:        SandboxPolicy{Level: SandboxLevelStrict},
			requestedNet:  "nat",
			explicitNet:   true,
			wantNetErr:    true,
			wantVolumes:   0,
			wantFolders:   0,
			wantVsock:     false,
			wantRosetta:   false,
			wantProxy:     false,
			wantUpgrade:   false,
			wantProvision: false,
		},
		{
			name:          "strict allows explicit none",
			policy:        SandboxPolicy{Level: SandboxLevelStrict},
			requestedNet:  "none",
			explicitNet:   true,
			wantNet:       "none",
			wantVolumes:   0,
			wantFolders:   0,
			wantVsock:     false,
			wantRosetta:   false,
			wantProxy:     false,
			wantUpgrade:   false,
			wantProvision: false,
		},
		{
			name:          "host containment fails closed",
			policy:        SandboxPolicy{Level: SandboxLevelHostContainment},
			requestedNet:  "nat",
			explicitNet:   true,
			wantNetErr:    true,
			wantVolumes:   0,
			wantFolders:   0,
			wantVsock:     false,
			wantRosetta:   false,
			wantProxy:     false,
			wantUpgrade:   false,
			wantProvision: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotNet, err := tt.policy.EffectiveNetworkMode(tt.requestedNet, tt.explicitNet)
			if tt.wantNetErr {
				if err == nil {
					t.Fatalf("EffectiveNetworkMode() error = nil, want error")
				}
			} else if err != nil {
				t.Fatalf("EffectiveNetworkMode() error = %v", err)
			} else if gotNet != tt.wantNet {
				t.Fatalf("EffectiveNetworkMode() = %q, want %q", gotNet, tt.wantNet)
			}

			gotVolumes := tt.policy.EffectiveVolumes(cliVolumes, savedVolumes)
			if len(gotVolumes) != tt.wantVolumes {
				t.Fatalf("EffectiveVolumes() len = %d, want %d", len(gotVolumes), tt.wantVolumes)
			}
			gotFolders := tt.policy.EffectiveSharedFolders(savedFolders)
			if len(gotFolders) != tt.wantFolders {
				t.Fatalf("EffectiveSharedFolders() len = %d, want %d", len(gotFolders), tt.wantFolders)
			}
			if got := tt.policy.EffectiveVsock(true); got != tt.wantVsock {
				t.Fatalf("EffectiveVsock(true) = %v, want %v", got, tt.wantVsock)
			}
			if got := tt.policy.EffectiveRosetta(true); got != tt.wantRosetta {
				t.Fatalf("EffectiveRosetta(true) = %v, want %v", got, tt.wantRosetta)
			}
			if got := tt.policy.EffectiveProxy(true); got != tt.wantProxy {
				t.Fatalf("EffectiveProxy(true) = %v, want %v", got, tt.wantProxy)
			}
			if got := tt.policy.EffectiveAgentUpgrade(true); got != tt.wantUpgrade {
				t.Fatalf("EffectiveAgentUpgrade(true) = %v, want %v", got, tt.wantUpgrade)
			}
			if got := tt.policy.AllowsAgentProvision(); got != tt.wantProvision {
				t.Fatalf("AllowsAgentProvision() = %v, want %v", got, tt.wantProvision)
			}
		})
	}
}

func TestSandboxPolicyEffectiveReturnsFalseWhenNotRequested(t *testing.T) {
	t.Parallel()
	policies := []SandboxPolicy{
		{},
		{Level: SandboxLevelMinimal},
		{Level: SandboxLevelStrict},
		{Level: SandboxLevelHostContainment},
	}
	for _, p := range policies {
		if got := p.EffectiveVsock(false); got {
			t.Errorf("EffectiveVsock(false) on %v = true, want false", p.Level)
		}
		if got := p.EffectiveRosetta(false); got {
			t.Errorf("EffectiveRosetta(false) on %v = true, want false", p.Level)
		}
		if got := p.EffectiveProxy(false); got {
			t.Errorf("EffectiveProxy(false) on %v = true, want false", p.Level)
		}
		if got := p.EffectiveAgentUpgrade(false); got {
			t.Errorf("EffectiveAgentUpgrade(false) on %v = true, want false", p.Level)
		}
	}
}

func TestSandboxPolicyCopiesInput(t *testing.T) {
	t.Parallel()

	policy := SandboxPolicy{}
	cliVolumes := []vmconfig.VolumeMount{{HostPath: "/tmp/cli", Tag: "cli"}}
	savedVolumes := []vmconfig.VolumeMount{{HostPath: "/tmp/saved", Tag: "saved"}}
	got := policy.EffectiveVolumes(cliVolumes, savedVolumes)
	if !reflect.DeepEqual(got, cliVolumes) {
		t.Fatalf("EffectiveVolumes() = %#v, want %#v", got, cliVolumes)
	}
	got[0].Tag = "mutated"
	if cliVolumes[0].Tag != "cli" {
		t.Fatalf("EffectiveVolumes() returned alias of input slice")
	}
}

func TestGetEffectiveVolumesIncludesLegacyShareDir(t *testing.T) {
	oldVMDir := vmDir
	oldVolumes := volumes
	oldShareDir := shareDir
	oldSandboxLevel := sandboxLevel
	t.Cleanup(func() {
		vmDir = oldVMDir
		volumes = oldVolumes
		shareDir = oldShareDir
		sandboxLevel = oldSandboxLevel
	})
	vmDir = t.TempDir()
	volumes = nil
	sandboxLevel = ""

	share := t.TempDir()
	shareDir = share

	got := getEffectiveVolumes()
	if len(got) != 1 {
		t.Fatalf("getEffectiveVolumes() = %#v, want 1 entry from shareDir", got)
	}
	abs, err := filepath.EvalSymlinks(share)
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}
	if got[0].HostPath != abs {
		t.Fatalf("HostPath = %q, want %q", got[0].HostPath, abs)
	}
	if got[0].ReadOnly {
		t.Fatalf("ReadOnly = true, want false for shareDir-derived mount")
	}
}

func TestGetEffectiveVolumesRespectsSandboxForSavedConfig(t *testing.T) {
	oldVMDir := vmDir
	oldVolumes := volumes
	oldShareDir := shareDir
	oldSandboxLevel := sandboxLevel
	t.Cleanup(func() {
		vmDir = oldVMDir
		volumes = oldVolumes
		shareDir = oldShareDir
		sandboxLevel = oldSandboxLevel
	})

	vmDir = t.TempDir()
	volumes = nil
	shareDir = ""
	sandboxLevel = ""

	want := vmconfig.VolumeMount{HostPath: "/tmp/saved", Tag: "saved"}
	if err := vmconfig.Save(vmDir, &vmconfig.Config{Volumes: []vmconfig.VolumeMount{want}}); err != nil {
		t.Fatalf("vmconfig.Save() error = %v", err)
	}

	got := getEffectiveVolumes()
	if !reflect.DeepEqual(got, []vmconfig.VolumeMount{want}) {
		t.Fatalf("getEffectiveVolumes() = %#v, want %#v", got, []vmconfig.VolumeMount{want})
	}

	sandboxLevel = "minimal"
	got = getEffectiveVolumes()
	if len(got) != 0 {
		t.Fatalf("getEffectiveVolumes() with sandbox = %#v, want nil", got)
	}
}

func TestEffectiveSharedFoldersRespectsSandboxForSavedState(t *testing.T) {
	oldSandboxLevel := sandboxLevel
	t.Cleanup(func() {
		sandboxLevel = oldSandboxLevel
	})

	vmDirectory := t.TempDir()
	want := []SharedFolderEntry{{Path: filepath.Join(vmDirectory, "share"), Tag: "share", ReadOnly: true}}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal shared folders: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vmDirectory, "shared_folders.json"), append(data, '\n'), 0644); err != nil {
		t.Fatalf("write shared_folders.json: %v", err)
	}

	sandboxLevel = ""
	if got := effectiveSharedFolders(vmDirectory); !reflect.DeepEqual(got, want) {
		t.Fatalf("effectiveSharedFolders() = %#v, want %#v", got, want)
	}

	sandboxLevel = "strict"
	if got := effectiveSharedFolders(vmDirectory); len(got) != 0 {
		t.Fatalf("effectiveSharedFolders() with sandbox = %#v, want nil", got)
	}
}

func TestSharedFoldersDeviceAllowed(t *testing.T) {
	oldSandboxLevel, oldHostContainment := sandboxLevel, hostContainment
	t.Cleanup(func() {
		sandboxLevel, hostContainment = oldSandboxLevel, oldHostContainment
	})

	tests := []struct {
		level           string
		hostContainment bool
		want            bool
	}{
		{level: "", want: true},
		{level: "minimal", want: false},
		{level: "strict", want: false},
		{level: "", hostContainment: true, want: false},
	}
	for _, tt := range tests {
		sandboxLevel, hostContainment = tt.level, tt.hostContainment
		if got := sharedFoldersDeviceAllowed(); got != tt.want {
			t.Errorf("sharedFoldersDeviceAllowed() with level %q, host containment %v = %v, want %v", tt.level, tt.hostContainment, got, tt.want)
		}
	}
}

func TestSandboxPolicyStrict(t *testing.T) {
	t.Parallel()
	cases := []struct {
		level SandboxLevel
		want  bool
	}{
		{SandboxLevelUnset, false},
		{SandboxLevelMinimal, false},
		{SandboxLevelStrict, true},
		{SandboxLevelHostContainment, true},
	}
	for _, tc := range cases {
		if got := (SandboxPolicy{Level: tc.level}).Strict(); got != tc.want {
			t.Fatalf("Strict(%q) = %v, want %v", tc.level, got, tc.want)
		}
	}
}

func TestSandboxLevelHelpers(t *testing.T) {
	oldLevel := sandboxLevel
	oldHostContainment := hostContainment
	oldUpgrade := autoUpgradeAgent
	t.Cleanup(func() {
		sandboxLevel = oldLevel
		hostContainment = oldHostContainment
		autoUpgradeAgent = oldUpgrade
	})

	cases := []struct {
		level            string
		wantActive       bool
		wantStrict       bool
		wantAgentProv    bool
		wantAgentUpgrade bool
		upgradeFlag      bool
	}{
		{level: "", wantActive: false, wantStrict: false, wantAgentProv: true, wantAgentUpgrade: true, upgradeFlag: true},
		{level: "minimal", wantActive: true, wantStrict: false, wantAgentProv: false, wantAgentUpgrade: false, upgradeFlag: true},
		{level: "strict", wantActive: true, wantStrict: true, wantAgentProv: false, wantAgentUpgrade: false, upgradeFlag: true},
		{level: "host-containment", wantActive: true, wantStrict: true, wantAgentProv: false, wantAgentUpgrade: false, upgradeFlag: true},
	}
	for _, tc := range cases {
		hostContainment = false
		sandboxLevel = tc.level
		autoUpgradeAgent = tc.upgradeFlag
		if got := sandboxActive(); got != tc.wantActive {
			t.Fatalf("sandboxActive(%q) = %v, want %v", tc.level, got, tc.wantActive)
		}
		if got := sandboxStrict(); got != tc.wantStrict {
			t.Fatalf("sandboxStrict(%q) = %v, want %v", tc.level, got, tc.wantStrict)
		}
		if got := sandboxAllowsAgentProvision(); got != tc.wantAgentProv {
			t.Fatalf("sandboxAllowsAgentProvision(%q) = %v, want %v", tc.level, got, tc.wantAgentProv)
		}
		if got := sandboxAllowsAgentUpgrade(); got != tc.wantAgentUpgrade {
			t.Fatalf("sandboxAllowsAgentUpgrade(%q) = %v, want %v", tc.level, got, tc.wantAgentUpgrade)
		}
	}

	sandboxLevel = ""
	hostContainment = true
	if got := effectiveSandboxMode(); got != "host-containment" {
		t.Fatalf("effectiveSandboxMode() with -host-containment = %q, want host-containment", got)
	}
}

func TestSharedFolderCommandBlocked(t *testing.T) {
	oldLevel := sandboxLevel
	t.Cleanup(func() { sandboxLevel = oldLevel })

	sandboxLevel = ""
	if sharedFolderCommandBlocked([]string{"add", "/foo"}) {
		t.Fatalf("sharedFolderCommandBlocked without sandbox: want false")
	}

	sandboxLevel = "strict"
	if sharedFolderCommandBlocked(nil) {
		t.Fatalf("sharedFolderCommandBlocked(nil): want false")
	}
	for _, allowed := range []string{"list", "status", "mount", "help", "-h", "--help"} {
		if sharedFolderCommandBlocked([]string{allowed}) {
			t.Fatalf("sharedFolderCommandBlocked(%q): want false", allowed)
		}
	}
	if !sharedFolderCommandBlocked([]string{"add", "/foo"}) {
		t.Fatalf("sharedFolderCommandBlocked(add) under sandbox: want true")
	}
}

func TestSharedFolderCommandBlockedByAppleAppSandbox(t *testing.T) {
	oldLevel := sandboxLevel
	t.Cleanup(func() { sandboxLevel = oldLevel })
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")

	sandboxLevel = ""
	if sharedFolderCommandBlocked([]string{"list"}) {
		t.Fatalf("sharedFolderCommandBlocked(list) under Apple App Sandbox: want false")
	}
	if !sharedFolderCommandBlocked([]string{"add", "/foo"}) {
		t.Fatalf("sharedFolderCommandBlocked(add) under Apple App Sandbox: want true")
	}
}

func TestApplyAppleAppSandboxGuardsRejectHostPaths(t *testing.T) {
	oldVolumes := volumes
	oldShareDir := shareDir
	oldUSB := usbDevices
	oldBlock := blockDevices
	oldDisk := diskPath
	oldIPSW := ipswPath
	oldISO := isoPath
	oldKernel := kernelPath
	oldInitrd := initrdPath
	oldPCAP := pcapPath
	t.Cleanup(func() {
		volumes = oldVolumes
		shareDir = oldShareDir
		usbDevices = oldUSB
		blockDevices = oldBlock
		diskPath = oldDisk
		ipswPath = oldIPSW
		isoPath = oldISO
		kernelPath = oldKernel
		initrdPath = oldInitrd
		pcapPath = oldPCAP
	})
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")

	tests := []struct {
		name string
		want string
		set  func()
	}{
		{name: "usb", want: "-usb", set: func() { usbDevices = USBStorageSlice{{Path: "/tmp/disk.img"}} }},
		{name: "block", want: "-block", set: func() { blockDevices = blockDeviceSlice{{Path: "/dev/rdisk9", ReadOnly: true}} }},
		{name: "disk", want: "-disk", set: func() { diskPath = "/tmp/disk.img" }},
		{name: "kernel", want: "-kernel", set: func() { kernelPath = "/tmp/vmlinuz" }},
		{name: "initrd", want: "-initrd", set: func() { initrdPath = "/tmp/initrd" }},
		{name: "pcap", want: "-pcap", set: func() { pcapPath = "/tmp/net.pcap" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			volumes = nil
			shareDir = ""
			usbDevices = nil
			blockDevices = nil
			diskPath = ""
			ipswPath = ""
			isoPath = ""
			kernelPath = ""
			initrdPath = ""
			pcapPath = ""
			tt.set()
			err := applyAppleAppSandboxGuards()
			if err == nil || !strings.Contains(err.Error(), tt.want) || !errors.Is(err, errAppleAppSandboxHostAccessDenied) {
				t.Fatalf("applyAppleAppSandboxGuards() error = %v, want %q and sentinel", err, tt.want)
			}
		})
	}
}

func TestApplyAppleAppSandboxGuardsRequiresDirectoryGrant(t *testing.T) {
	oldVolumes := volumes
	oldShareDir := shareDir
	t.Cleanup(func() {
		volumes = oldVolumes
		shareDir = oldShareDir
	})
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")
	t.Setenv(securityBookmarkStoreEnv, filepath.Join(t.TempDir(), "bookmarks.json"))

	tests := []struct {
		name string
		path string
		set  func(string)
	}{
		{name: "volume", path: "/tmp/volume-share", set: func(path string) { volumes = volumeSlice{{HostPath: path}} }},
		{name: "share dir", path: "/tmp/share-dir", set: func(path string) { shareDir = path }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			volumes = nil
			shareDir = ""
			tt.set(tt.path)
			err := applyAppleAppSandboxGuards()
			var grant *powerboxGrantRequiredError
			if !errors.As(err, &grant) {
				t.Fatalf("applyAppleAppSandboxGuards() error = %v, want powerbox grant", err)
			}
			if grant.Kind != "host-dir" || !strings.Contains(grant.Key, tt.path) {
				t.Fatalf("grant = %+v, want host-dir for %q", grant, tt.path)
			}
		})
	}
}

func TestApplyAppleAppSandboxGuardsAcceptsDirectoryBookmark(t *testing.T) {
	oldVolumes := volumes
	oldShareDir := shareDir
	t.Cleanup(func() {
		volumes = oldVolumes
		shareDir = oldShareDir
	})
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")
	storePath := filepath.Join(t.TempDir(), "bookmarks.json")
	t.Setenv(securityBookmarkStoreEnv, storePath)
	path := filepath.Join(t.TempDir(), "share")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatalf("mkdir share: %v", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs share: %v", err)
	}
	if _, err := saveSecurityBookmark(storePath, "dir:"+abs, "host-dir", path); err != nil {
		if securityScopedBookmarkUnavailable(err) {
			t.Skipf("security-scoped bookmarks unavailable in this process: %v", err)
		}
		t.Fatalf("saveSecurityBookmark: %v", err)
	}
	shareDir = ""
	volumes = volumeSlice{{HostPath: path}}
	if err := applyAppleAppSandboxGuards(); err != nil {
		t.Fatalf("applyAppleAppSandboxGuards volume: %v", err)
	}
	volumes = nil
	shareDir = path
	if err := applyAppleAppSandboxGuards(); err != nil {
		t.Fatalf("applyAppleAppSandboxGuards share-dir: %v", err)
	}
}

func TestApplyAppleAppSandboxGuardsRequiresMediaGrant(t *testing.T) {
	oldIPSW := ipswPath
	oldISO := isoPath
	t.Cleanup(func() {
		ipswPath = oldIPSW
		isoPath = oldISO
	})
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")
	t.Setenv(securityBookmarkStoreEnv, filepath.Join(t.TempDir(), "bookmarks.json"))

	tests := []struct {
		name string
		path string
		kind string
		set  func(string)
	}{
		{name: "ipsw", path: "/tmp/restore.ipsw", kind: "ipsw", set: func(path string) { ipswPath = path }},
		{name: "iso", path: "/tmp/install.iso", kind: "iso", set: func(path string) { isoPath = path }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ipswPath = ""
			isoPath = ""
			tt.set(tt.path)
			err := applyAppleAppSandboxGuards()
			var grant *powerboxGrantRequiredError
			if !errors.As(err, &grant) {
				t.Fatalf("applyAppleAppSandboxGuards() error = %v, want powerbox grant", err)
			}
			if grant.Kind != tt.kind || !strings.Contains(grant.Key, tt.path) {
				t.Fatalf("grant = %+v, want kind %q for %q", grant, tt.kind, tt.path)
			}
		})
	}
}

func TestApplyAppleAppSandboxGuardsAcceptsMediaBookmark(t *testing.T) {
	oldISO := isoPath
	t.Cleanup(func() { isoPath = oldISO })
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")
	storePath := filepath.Join(t.TempDir(), "bookmarks.json")
	t.Setenv(securityBookmarkStoreEnv, storePath)
	path := filepath.Join(t.TempDir(), "install.iso")
	if err := os.WriteFile(path, []byte("iso"), 0600); err != nil {
		t.Fatalf("write ISO: %v", err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("abs ISO: %v", err)
	}
	if _, err := saveSecurityBookmark(storePath, "iso:"+abs, "iso", path); err != nil {
		if securityScopedBookmarkUnavailable(err) {
			t.Skipf("security-scoped bookmarks unavailable in this process: %v", err)
		}
		t.Fatalf("saveSecurityBookmark: %v", err)
	}
	ipswPath = ""
	isoPath = path
	if err := applyAppleAppSandboxGuards(); err != nil {
		t.Fatalf("applyAppleAppSandboxGuards: %v", err)
	}
}

func TestInstallCommandStillDeniedByAppleAppSandbox(t *testing.T) {
	oldInstallVM := installVM
	t.Cleanup(func() { installVM = oldInstallVM })
	t.Setenv(appleAppSandboxContainerEnv, "com.tmc.cove")

	var stderr strings.Builder
	code := runInstallCommand(commandEnv{Stdout: &strings.Builder{}, Stderr: &stderr}, "install", nil)
	if code != 1 {
		t.Fatalf("runInstallCommand code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), errAppleAppSandboxHostAccessDenied.Error()) {
		t.Fatalf("runInstallCommand stderr = %q, want App Sandbox denial", stderr.String())
	}
}

func TestHostContainmentRejectsHostEscapeFeatures(t *testing.T) {
	oldLevel := sandboxLevel
	oldHostContainment := hostContainment
	oldNetwork := networkMode
	oldVNC := vncAddress
	oldBonjour := vncBonjourService
	oldGDB := gdbAddress
	oldHTTP := runHTTPAddr
	oldForwards := startupPortForwards
	t.Cleanup(func() {
		sandboxLevel = oldLevel
		hostContainment = oldHostContainment
		networkMode = oldNetwork
		vncAddress = oldVNC
		vncBonjourService = oldBonjour
		gdbAddress = oldGDB
		runHTTPAddr = oldHTTP
		startupPortForwards = oldForwards
	})

	tests := []struct {
		name, want string
		setup      func()
	}{
		{"port forward", "-port-forward", func() { startupPortForwards = portForwardSpecs{{HostPort: 8080, GuestPort: 80}} }},
		{"vnc", "-vnc", func() { vncAddress = ":5901" }},
		{"debug", "-gdb", func() { gdbAddress = ":1234" }},
		{"http", "-http", func() { runHTTPAddr = ":7777" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sandboxLevel = ""
			hostContainment = true
			networkMode = "none"
			vncAddress = ""
			vncBonjourService = ""
			gdbAddress = ""
			runHTTPAddr = ""
			startupPortForwards = nil
			tt.setup()
			err := applySandboxDefaults()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("applySandboxDefaults() error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestSandboxHostDevices(t *testing.T) {
	old := sandboxLevel
	t.Cleanup(func() { sandboxLevel = old })
	dir := t.TempDir()
	t.Setenv("COVE_QEMU_SMB_DIR", dir)
	for _, level := range []string{"minimal", "strict", "host-containment", "invalid"} {
		t.Run(level, func(t *testing.T) {
			sandboxLevel = level
			if sharedFoldersDeviceAllowed() {
				t.Error("shared folders allowed")
			}
			for _, persisted := range []string{"", dir} {
				path, err := windowsQEMUSharedDirectory(nil, "", persisted)
				if path != "" || (err != nil) != (level == "invalid") {
					t.Errorf("SMB path = %q, err = %v", path, err)
				}
			}
			s := new(ControlServer)
			if _, err := s.runtimeUSBAttachMassStorage(runtimeUSBRequest{}); err == nil || !strings.Contains(err.Error(), "sandbox") {
				t.Errorf("mass storage: %v", err)
			}
			if _, err := s.runtimeUSBAttachPassthrough(runtimeUSBRequest{}); err == nil || !strings.Contains(err.Error(), "sandbox") {
				t.Errorf("passthrough: %v", err)
			}
			if msg := s.handleDiskSwap(RuntimeDiskActionRequest{}).Error; !strings.Contains(msg, "sandbox") {
				t.Errorf("disk swap: %s", msg)
			}
		})
	}
}
