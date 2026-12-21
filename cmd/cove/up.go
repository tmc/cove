// up.go — Single command to install, provision, and optionally run vzscripts.

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmc/cove/internal/controlserver"
	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmrun"
	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/wintransport"
	controlpb "github.com/tmc/cove/proto/controlpb"
	"golang.org/x/tools/txtar"
)

// upConfig holds all configuration for the "up" command.
// It is built from flags and used to drive the install/inject/run pipeline.
type upConfig struct {
	user                     string
	password                 string
	vmName                   string
	vmDir                    string
	ipswPath                 string
	vzscripts                string
	setupScriptPath          string
	cpuCount                 uint
	memoryGB                 uint64
	diskSizeGB               uint64
	diskImageFormat          string
	automationBackend        string
	automationCaptureBackend string
	automationInputBackend   string
	gui                      bool
	force                    bool
	noShutdown               bool
	verbose                  bool
	linux                    bool
	windows                  bool
	windowsNetwork           windowsNetworkOverrides
	windowsBackend           string
	windowsBackendSet        bool
	windowsDisplaySize       string
	windowsSharedDir         string
	acceptWindowsLicense     bool
	isoPath                  string
	desktop                  bool
	desktopInstaller         string
	diskSync                 string
	distro                   string
	nested                   bool
	nvme                     bool
	cpuExplicit              bool
	rosetta                  bool
	networkMode              string
	portForwards             portForwardSpecs
}

// handleUp implements the "up" subcommand: install -> inject -> run -> vzscripts.
func handleUp(env commandEnv, args []string) error {
	cfg, err := parseUpFlags(env, args)
	if err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if err := denyAppleAppSandboxHostAccess("up"); err != nil {
		return err
	}
	opts := runtimeOptionsForUp(cfg)
	return withUpRuntimeOptions(opts, func() error {
		maybeStartPprofServer()
		return runUpPipeline(env, cfg, opts)
	})
}

// parseUpFlags parses flags and prompts for missing values.
// Returns a fully populated upConfig or an error.
func parseUpFlags(env commandEnv, args []string) (upConfig, error) {
	for _, arg := range args {
		if arg == "-v" || strings.HasPrefix(arg, "-v=") {
			return upConfig{}, fmt.Errorf("cove up: -v is not a verbose flag here; use -verbose")
		}
	}

	fs, cfg, headless := newUpFlagSet(env.Stderr)

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return upConfig{}, err
		}
		return upConfig{}, err
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "cpu":
			cfg.cpuExplicit = true
		case "network", "net":
			cfg.windowsNetwork.NetworkSet = true
		case "windows-backend":
			cfg.windowsBackendSet = true
		}
	})
	// -desktop, -nested, and -nvme imply -linux.
	if cfg.desktop || cfg.nested || cfg.nvme {
		cfg.linux = true
	}
	if cfg.windows && cfg.linux {
		return upConfig{}, fmt.Errorf("-windows and -linux are mutually exclusive")
	}
	variant, err := parseLinuxVariant(cfg.distro, cfg.desktop)
	if err != nil {
		return upConfig{}, err
	}
	if cfg.nested && !cfg.cpuExplicit && cfg.cpuCount < 4 {
		cfg.cpuCount = 4
	}
	// For Linux and Windows, user is optional (defaults to distro user or "cove").
	if cfg.user == "" && !cfg.linux && !cfg.windows {
		return upConfig{}, fmt.Errorf("missing required flag: -user\n  try: cove up -user <name>")
	}
	if cfg.linux && cfg.user == "" {
		cfg.user = defaultLinuxUser(variant)
	}
	if cfg.windows && cfg.user == "" {
		cfg.user = "cove"
	}
	if cfg.windows {
		if _, err := parseWindowsBackend(cfg.windowsBackend); err != nil {
			return upConfig{}, err
		}
		if cfg.setupScriptPath != "" {
			return upConfig{}, fmt.Errorf("cove up -windows does not support -setup-script; use -vzscripts <recipe> instead")
		}
		if s := strings.TrimSpace(cfg.windowsDisplaySize); s != "" {
			if _, _, err := parseDisplaySize(s); err != nil {
				return upConfig{}, fmt.Errorf("-windows-display-size: %w", err)
			}
		}
	}
	if *headless {
		cfg.gui = false
	}
	if _, err := parseAutomationBackend(cfg.automationBackend); err != nil {
		return upConfig{}, err
	}
	if strings.TrimSpace(cfg.automationCaptureBackend) != "" {
		if _, err := parseAutomationCaptureBackend(cfg.automationCaptureBackend); err != nil {
			return upConfig{}, err
		}
	}
	if strings.TrimSpace(cfg.automationInputBackend) != "" {
		if _, err := parseAutomationInputBackend(cfg.automationInputBackend); err != nil {
			return upConfig{}, err
		}
	}
	if err := validateNetworkMode(cfg.networkMode); err != nil {
		return upConfig{}, err
	}
	format, err := parseDiskImageFormat(cfg.diskImageFormat)
	if err != nil {
		return upConfig{}, err
	}
	if rawDisk && format != diskImageFormatRaw {
		return upConfig{}, fmt.Errorf("-raw-disk requires -disk-format raw")
	}

	// Validate setup script is readable before doing any heavy work.
	if cfg.setupScriptPath != "" {
		if _, err := os.Stat(cfg.setupScriptPath); err != nil {
			return upConfig{}, fmt.Errorf("setup-script: %w", err)
		}
	}

	if cfg.vmName == "" {
		cfg.vmName = vmName
	}
	vzlog("parseUpFlags: resolving cfg.vmName=%q with global vmDir=%q", cfg.vmName, vmDir)
	dir, err := vmconfig.EnsureDir(cfg.vmName, vmDir)
	if err != nil {
		return upConfig{}, err
	}
	cfg.vmDir = dir
	vzlog("parseUpFlags: resolved cfg.vmDir=%q", cfg.vmDir)

	// Prompt for password if not provided (skip for Linux with defaults, and
	// generate a per-VM password in <vmDir>/windows-password for Windows).
	if cfg.password == "" && cfg.windows {
		pw, _, err := ensureWindowsPerVMPassword(cfg.vmDir)
		if err != nil {
			return upConfig{}, err
		}
		cfg.password = pw
	} else if cfg.password == "" && !cfg.linux {
		preferPasswordDialog = cfg.gui
		pw, err := readPassword(fmt.Sprintf("Password for %s: ", cfg.user))
		if err != nil {
			return upConfig{}, fmt.Errorf("read password: %w", err)
		}
		cfg.password = string(pw)
		if cfg.password == "" {
			return upConfig{}, fmt.Errorf("password required")
		}
	} else if cfg.password == "" && cfg.linux {
		cfg.password = cfg.user // Default: password = username for Linux.
	}

	return *cfg, nil
}

func newUpFlagSet(errOut io.Writer) (*flag.FlagSet, *upConfig, *bool) {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.SetOutput(errOut)
	cfg := &upConfig{
		linux:              linuxMode,
		windows:            windowsMode,
		windowsBackend:     windowsBackendMode,
		windowsNetwork:     windowsNetworkFlags,
		windowsDisplaySize: windowsDisplaySizeFlag,
		windowsSharedDir:   windowsSharedDirFlag,
		isoPath:            isoPath,
		distro:             linuxDistro,
	}
	if flagWasProvided(flag.CommandLine, "network") || flagWasProvided(flag.CommandLine, "net") {
		cfg.networkMode = networkMode
		cfg.windowsNetwork.NetworkSet = true
	}
	if cfg.networkMode == "" {
		cfg.networkMode = "nat"
	}
	registerWindowsNetworkFlags(fs, &cfg.windowsNetwork)
	headless := new(bool)

	fs.StringVar(&cfg.user, "user", "", "Username for the provisioned user (required)")
	fs.StringVar(&cfg.password, "password", "", "Password for the provisioned user (prompts if empty)")
	fs.StringVar(&cfg.vzscripts, "vzscripts", "", "Comma-separated vzscript recipes to run after boot (e.g. homebrew,openclaw)")
	fs.StringVar(&cfg.setupScriptPath, "setup-script", "", "Path to a plain text script: each non-blank, non-# line runs via the guest agent after boot")
	fs.StringVar(&cfg.ipswPath, "ipsw", "", "Path to IPSW restore image (downloads latest if empty)")
	fs.BoolVar(&cfg.force, "force", false, "Force install even if the VM disk already exists")
	fs.BoolVar(&cfg.gui, "gui", true, "Show VM display in a window")
	fs.BoolVar(headless, "headless", false, "Run without a GUI window")
	fs.UintVar(&cfg.cpuCount, "cpu", 2, "Number of CPUs")
	fs.Uint64Var(&cfg.memoryGB, "memory", 4, "Memory in GB")
	fs.Uint64Var(&cfg.diskSizeGB, "disk-size", 64, "Disk size in GB")
	fs.StringVar(&cfg.diskImageFormat, "disk-format", "raw", "disk image format for new disks: raw or asif")
	fs.StringVar(&cfg.automationBackend, "automation-backend", "auto", "UI automation backend: auto, framebuffer, or window")
	fs.StringVar(&cfg.automationCaptureBackend, "automation-capture-backend", "", "override screenshot backend: auto, framebuffer, or window")
	fs.StringVar(&cfg.automationInputBackend, "automation-input-backend", "", "override input backend: auto, direct, or window")
	fs.BoolVar(&cfg.noShutdown, "no-shutdown", false, "Leave the VM running after vzscripts complete")
	fs.BoolVar(&cfg.verbose, "verbose", false, "Verbose output")
	fs.StringVar(&pprofAddr, "pprof", "", "serve net/http/pprof on localhost for diagnostics (for example 6060 or localhost:6060)")
	fs.StringVar(&cfg.vmName, "vm", "", "VM name (default: active VM or 'default')")
	fs.BoolVar(&cfg.linux, "linux", cfg.linux, "Install a Linux VM instead of macOS")
	fs.BoolVar(&cfg.windows, "windows", cfg.windows, "Install a Windows ARM64 VM instead of macOS")
	fs.StringVar(&cfg.windowsBackend, "windows-backend", cfg.windowsBackend, "Windows VM backend: qemu (default, Beta) or vz (research-only)")
	fs.StringVar(&cfg.windowsDisplaySize, "windows-display-size", cfg.windowsDisplaySize, "Windows guest display size WxH (default 1280x800; overrides COVE_QEMU_DISPLAY_SIZE)")
	fs.StringVar(&cfg.windowsSharedDir, "windows-shared-dir", cfg.windowsSharedDir, "host directory shared with the Windows guest over SMB (overrides COVE_QEMU_SMB_DIR)")
	fs.BoolVar(&cfg.acceptWindowsLicense, "accept-windows-license", false, "accept Microsoft Windows 11 license terms for unattended setup")
	fs.StringVar(&cfg.isoPath, "iso", cfg.isoPath, "Path to Windows ISO when using -windows")
	fs.BoolVar(&cfg.desktop, "desktop", false, "Use Ubuntu Desktop ISO (implies -linux)")
	fs.StringVar(&cfg.desktopInstaller, "desktop-installer", "oem", "ubuntu desktop install path: 'oem' (default Desktop ISO autoinstall) or 'server' (boot Server ISO + apt install ubuntu-desktop)")
	fs.StringVar(&cfg.diskSync, "disk-sync", "", "disk image synchronization override: fsync, none, or full")
	fs.StringVar(&cfg.distro, "distro", cfg.distro, "Linux distro: ubuntu, debian, fedora, alpine")
	fs.BoolVar(&cfg.nested, "nested", false, "Enable nested virtualization for Linux guests (M3/M4 on macOS 15+)")
	fs.BoolVar(&cfg.nvme, "nvme", false, "Attach Linux root disk through NVMe instead of virtio-blk")
	fs.BoolVar(&cfg.rosetta, "rosetta", true, "Enable Rosetta translation support for Linux VMs")
	fs.StringVar(&cfg.networkMode, "network", cfg.networkMode, "network mode: nat, bridged:<iface>, host-only, none")
	fs.StringVar(&cfg.networkMode, "net", cfg.networkMode, "alias for -network")
	fs.Var(&cfg.portForwards, "port-forward", "forward host TCP to guest vsock: hostPort:guestVsockPort (repeatable)")
	fs.Var(&cfg.portForwards, "pf", "alias for -port-forward")
	fs.Usage = func() {
		printUpUsage(errOut, fs)
	}
	return fs, cfg, headless
}

func printUpUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintf(w, `Usage: cove up [options]

Install, provision, and boot a VM in one command.

macOS: install -> provision -> run [-> vzscripts]
Linux: install (cloud-init provisions) -> run [-> vzscripts]
Windows (QEMU default): install (Autounattend provisions) -> windows-install vzscript
Windows (-windows-backend vz, research-only): unattended install -> boot (+ vz-display)

Options:
`)
	fs.VisitAll(func(f *flag.Flag) {
		if f.Name == "disk-sync" {
			return
		}
		if f.Name == "nvme" {
			return
		}
		fmt.Fprintf(w, "  -%s", f.Name)
		if f.DefValue != "false" && f.DefValue != "" {
			fmt.Fprintf(w, " %s", f.DefValue)
		}
		if f.Usage != "" {
			fmt.Fprintf(w, "\n    \t%s", f.Usage)
		}
		if f.DefValue != "" && f.DefValue != "false" {
			fmt.Fprintf(w, " (default %q)", f.DefValue)
		}
		fmt.Fprintln(w)
	})
	fmt.Fprintf(w, `
Examples:
  cove up -user me                                        # macOS VM
  cove up -user me -vzscripts homebrew,openclaw            # macOS + recipes
  cove up -user me -setup-script ./setup.sh                # macOS + plain script
  cove up -user me -ipsw ~/restore.ipsw                   # macOS with IPSW
  cove up -linux                                           # Ubuntu Server (ubuntu/ubuntu)
  cove up -linux -distro alpine                            # Alpine (alpine/alpine)
  cove up -linux -nested                                   # Linux with KVM on supported hosts
  cove up -linux -desktop -nested -vzscripts kvm-test -no-shutdown
                                                          # Ubuntu GUI with KVM verified
  cove up -linux -user tmc -password <password>                # Linux with custom user
  cove up -linux -desktop -user me                         # Ubuntu Desktop
  cove up -linux -headless -cpu 4 -memory 8                # Headless Linux Server
  cove up -windows -iso ~/Win11_ARM64.iso -user me          # Windows (QEMU/HVF)

Linux username/password defaults are for disposable local VMs. Pass -user and
-password for reusable images, remote access, or shared runners.

Windows defaults to the QEMU/HVF backend (Beta, recommended); first install
runs the windows-install vzscript, plus windows-clipboard when clipboard
sharing is enabled. Pass -windows-backend vz for the research-only Apple VZ
backend on qualified hosts (check with 'cove doctor windows-vz').
`)
}

func runtimeOptionsForUp(cfg upConfig) runtimeOptions {
	opts := currentRuntimeOptions()
	opts.VMName = cfg.vmName
	opts.VMDir = cfg.vmDir
	if cfg.ipswPath != "" {
		opts.IPSWPath = cfg.ipswPath
	}
	if cfg.isoPath != "" {
		opts.ISOPath = cfg.isoPath
	}
	opts.ForceInstall = cfg.force
	opts.CPUCount = cfg.cpuCount
	opts.MemoryGB = cfg.memoryGB
	opts.DiskSizeGB = cfg.diskSizeGB
	opts.DiskImageFormat = cfg.diskImageFormat
	opts.Verbose = cfg.verbose
	opts.GUI = cfg.gui
	opts.Headless = !cfg.gui
	opts.AutomationBackend = cfg.automationBackend
	opts.AutomationCaptureBackend = cfg.automationCaptureBackend
	opts.AutomationInputBackend = cfg.automationInputBackend
	opts.InstallVM = true
	opts.Linux = cfg.linux
	opts.Windows = cfg.windows
	opts.WindowsNetwork = cfg.windowsNetwork
	opts.WindowsBackendMode = cfg.windowsBackend
	opts.WindowsBackendSet = cfg.windowsBackendSet
	opts.WindowsDisplaySize = cfg.windowsDisplaySize
	opts.WindowsSharedDir = cfg.windowsSharedDir
	opts.ProvisionUser = cfg.user
	opts.ProvisionPassword = cfg.password
	opts.ProvisionAdmin = true
	opts.ProvisionStrategy = "disk"
	opts.EnableRosetta = cfg.rosetta
	opts.DiskSyncMode = cfg.diskSync
	opts.LinuxNested = cfg.nested
	opts.LinuxNVMe = cfg.nvme
	opts.CPUExplicit = cfg.cpuExplicit
	opts.NetworkMode = cfg.networkMode
	opts.StartupPortForwards = cfg.portForwards
	return opts
}

func withUpRuntimeOptions(opts runtimeOptions, fn func() error) error {
	prev := currentRuntimeOptions()
	prevControlVerbose := controlserver.Verbose
	vmName = opts.VMName
	vmDir = opts.VMDir
	ipswPath = opts.IPSWPath
	isoPath = opts.ISOPath
	forceInstall = opts.ForceInstall
	cpuCount = opts.CPUCount
	memoryGB = opts.MemoryGB
	diskSizeGB = opts.DiskSizeGB
	rawDisk = opts.RawDisk
	diskImageFormatFlag = opts.DiskImageFormat
	verbose = opts.Verbose
	controlserver.Verbose = opts.Verbose
	guiMode = opts.GUI
	headlessMode = opts.Headless
	automationBackend = opts.AutomationBackend
	automationCaptureBackend = opts.AutomationCaptureBackend
	automationInputBackend = opts.AutomationInputBackend
	installVM = opts.InstallVM
	linuxMode = opts.Linux
	windowsMode = opts.Windows
	windowsNetworkFlags = opts.WindowsNetwork
	windowsBackendMode = opts.WindowsBackendMode
	windowsBackendExplicit = opts.WindowsBackendSet
	windowsDisplaySizeFlag = opts.WindowsDisplaySize
	windowsSharedDirFlag = opts.WindowsSharedDir
	provisionUser = opts.ProvisionUser
	provisionPassword = opts.ProvisionPassword
	provisionAdmin = opts.ProvisionAdmin
	provisionStrategy = opts.ProvisionStrategy
	enableRosetta = opts.EnableRosetta
	diskSyncMode = opts.DiskSyncMode
	linuxNested = opts.LinuxNested
	linuxNVMe = opts.LinuxNVMe
	cpuExplicit = opts.CPUExplicit
	networkMode = opts.NetworkMode
	startupPortForwards = opts.StartupPortForwards
	defer func() {
		vmName = prev.VMName
		vmDir = prev.VMDir
		ipswPath = prev.IPSWPath
		isoPath = prev.ISOPath
		forceInstall = prev.ForceInstall
		cpuCount = prev.CPUCount
		memoryGB = prev.MemoryGB
		diskSizeGB = prev.DiskSizeGB
		rawDisk = prev.RawDisk
		diskImageFormatFlag = prev.DiskImageFormat
		verbose = prev.Verbose
		controlserver.Verbose = prevControlVerbose
		guiMode = prev.GUI
		headlessMode = prev.Headless
		automationBackend = prev.AutomationBackend
		automationCaptureBackend = prev.AutomationCaptureBackend
		automationInputBackend = prev.AutomationInputBackend
		installVM = prev.InstallVM
		linuxMode = prev.Linux
		windowsMode = prev.Windows
		windowsNetworkFlags = prev.WindowsNetwork
		windowsBackendMode = prev.WindowsBackendMode
		windowsBackendExplicit = prev.WindowsBackendSet
		windowsDisplaySizeFlag = prev.WindowsDisplaySize
		windowsSharedDirFlag = prev.WindowsSharedDir
		provisionUser = prev.ProvisionUser
		provisionPassword = prev.ProvisionPassword
		provisionAdmin = prev.ProvisionAdmin
		provisionStrategy = prev.ProvisionStrategy
		enableRosetta = prev.EnableRosetta
		diskSyncMode = prev.DiskSyncMode
		linuxNested = prev.LinuxNested
		linuxNVMe = prev.LinuxNVMe
		cpuExplicit = prev.CPUExplicit
		networkMode = prev.NetworkMode
		startupPortForwards = prev.StartupPortForwards
	}()
	return fn()
}

// vmAlreadyInstalled reports whether the VM disk already exists, meaning
// a previous install completed. When true, up can skip directly to boot.
func vmAlreadyInstalled(dir string, linux bool) bool {
	if linux {
		if _, ok := loadInstalledLinuxBootArtifacts(dir); ok {
			return true
		}
		info, err := os.Stat(linuxInstalledMarkerPath(dir))
		return err == nil && info.Size() > 0
	}
	name := "disk.img"
	info, err := os.Stat(filepath.Join(dir, name))
	return err == nil && info.Size() > 0
}

func windowsQEMUUpDiskExists(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "windows.qcow2"))
	return err == nil && info.Size() > 0
}

func windowsVZUpDiskExists(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "windows-disk.img"))
	return err == nil && info.Size() > 0
}

// runUpPipeline executes the install -> inject -> run pipeline.
// If the VM is already installed (disk exists) and -force is not set,
// it skips install and provisioning and proceeds to boot + vzscripts.
func runUpPipeline(env commandEnv, cfg upConfig, opts runtimeOptions) (err error) {
	target := opts.vmSelection()
	rc, hc := opts.vmrunRunConfig(vmrun.GuestMacOS), opts.vmrunHostConfig()
	metricsRun, metricsErr := beginStandaloneMetricsRun(target.Name, "")
	if metricsErr != nil {
		fmt.Fprintf(env.Stderr, "warning: metrics init: %v\n", metricsErr)
	}
	defer finishStandaloneMetricsRun(metricsRun)
	defer func(started time.Time) {
		if metricsRun != nil {
			status := "ok"
			if err != nil {
				status = err.Error()
			}
			metricsRun.EmitMetricEvent("run_complete", started, status, map[string]any{"command": "up"})
		}
	}(time.Now())
	if cfg.linux {
		rc, hc = opts.vmrunRunConfig(vmrun.GuestLinux), opts.vmrunHostConfig()
		return runLinuxUpPipeline(env, cfg, target, rc, hc, metricsRun)
	}
	if cfg.windows {
		return runWindowsUpPipeline(cfg)
	}

	installed := vmAlreadyInstalled(target.Directory, false)
	if err := requireRootForMacOSUpProvisioning(cfg, target, installed); err != nil {
		return err
	}

	// Step 1: Install macOS (skip if already installed).
	if installed && !cfg.force {
		fmt.Fprintln(env.Stdout, "=== Step 1/3: Install (already done) ===")
	} else {
		fmt.Fprintln(env.Stdout, "=== Step 1/3: Installing macOS ===")
		createStarted := time.Now()
		installErr := installMacOSLikeVZWithProvision(context.Background(), env.Stderr, macOSInstallProvisionForUp(cfg), opts.IPSWPath, rc, hc)
		if installErr != nil && !errors.Is(installErr, errRestartVM) {
			metricsRun.EmitMetricEvent("vm_create", createStarted, installErr.Error(), map[string]any{"command": "up"})
			return fmt.Errorf("install: %w", installErr)
		}
		metricsRun.EmitMetricEvent("vm_create", createStarted, "ok", map[string]any{"command": "up"})
	}

	// Step 2: Inject provisioning files.
	// The install step may have already injected (via stopVMAndInject) in
	// headless mode and stamped the marker. If the marker is missing, the
	// inject was either never attempted or failed mid-flight — retry it
	// either way. The staging dir is reused if present (stageProvisioningFiles
	// is idempotent).
	verifyProvisionedUser := ""
	if !didInjectSucceedForVM(target) {
		fmt.Fprintln(env.Stdout)
		fmt.Fprintln(env.Stdout, "=== Step 2/3: Provisioning VM ===")
		opts := InjectOptions{
			Config: ProvisionConfig{
				Username:          cfg.user,
				Password:          cfg.password,
				Admin:             true,
				BootstrapRecovery: true,
			},
			SkipSetupAssistant: true,
			AutoLogin:          true,
			InjectAgent:        sandboxAllowsAgentProvision(),
			InjectGuestTools:   !sandboxActive(),
		}
		if _, err := stageProvisioningFilesForVM(target, opts); err != nil {
			return fmt.Errorf("stage provisioning: %w", err)
		}
		// Stage inject directives from vzscript recipes before applying.
		if cfg.vzscripts != "" {
			if err := stageVZScriptInjectsForVM(env, target, splitRecipes(cfg.vzscripts)); err != nil {
				return fmt.Errorf("stage vzscript injects: %w", err)
			}
		}
		if err := applyProvisioningFilesForVM(target); err != nil {
			return fmt.Errorf("apply provisioning: %w", err)
		}
		verifyProvisionedUser = cfg.user
	} else {
		fmt.Fprintln(env.Stdout)
		fmt.Fprintln(env.Stdout, "=== Step 2/3: Provisioning (already done) ===")
	}

	// Step 3: Boot VM and optionally run vzscripts and/or setup-script.
	recipes := splitRecipes(cfg.vzscripts)
	if len(recipes) > 0 || cfg.setupScriptPath != "" {
		if len(recipes) > 0 {
			savePostInstallRecipes(target.Directory, cfg.vzscripts)
		}
		fmt.Fprintln(env.Stdout)
		switch {
		case len(recipes) > 0 && cfg.setupScriptPath != "":
			fmt.Fprintf(env.Stdout, "=== Step 3/3: Boot + vzscripts (%s) + setup-script (%s) ===\n", cfg.vzscripts, cfg.setupScriptPath)
		case len(recipes) > 0:
			fmt.Fprintf(env.Stdout, "=== Step 3/3: Boot + vzscripts (%s) ===\n", cfg.vzscripts)
		default:
			fmt.Fprintf(env.Stdout, "=== Step 3/3: Boot + setup-script (%s) ===\n", cfg.setupScriptPath)
		}
		return runUpWithVZScripts(env, recipes, cfg.setupScriptPath, cfg.noShutdown, cfg.verbose, verifyProvisionedUser, cfg.user, cfg.password, rc, hc, metricsRun)
	}

	fmt.Fprintln(env.Stdout)
	fmt.Fprintln(env.Stdout, "=== Step 3/3: Booting VM ===")
	return runUpMacOSVM(env, verifyProvisionedUser, cfg.verbose, rc, hc, metricsRun)
}

func macOSInstallProvisionForUp(cfg upConfig) macOSInstallProvision {
	return macOSInstallProvision{
		Config: ProvisionConfig{
			Username: cfg.user,
			Password: cfg.password,
			Admin:    true,
		},
		Strategy: "disk",
	}
}

var upEffectiveUID = os.Geteuid

var errVMExitedDuringVZScripts = errors.New("vm exited during vzscripts")

func requireRootForMacOSUpProvisioning(cfg upConfig, target vmSelection, installed bool) error {
	if cfg.linux || upEffectiveUID() == 0 {
		return nil
	}
	if installed && didInjectSucceedForVM(target) {
		return nil
	}
	// Provisioning writes auto-login files as root:wheel. In a restricted shell
	// (tmux, ssh, sandboxed, CI) the native admin dialog cannot appear, so the
	// only way to elevate is the privileged helper. Fail here, before install
	// and staging run, so a non-interactive caller stops in under a second
	// instead of after a full install. Mirrors the gate in injectAgentOnly.
	if restrictedEnvironment() && !helperInstalled() {
		return fmt.Errorf("auto-login provisioning needs the native macOS admin dialog or the privileged helper; install it once with 'cove helper install' (needs sudo) or re-run cove up from a normal terminal")
	}
	return nil
}

func runWindowsUpPipeline(cfg upConfig) error {
	target := currentVMSelection()
	backend, err := resolveWindowsBackend(cfg.windowsBackend, target.Directory, cfg.windowsBackendSet)
	if err != nil {
		return err
	}
	if cfg.force {
		if err := winsetup.ResetSetupState(target.Directory); err != nil {
			return fmt.Errorf("reset windows setup state: %w", err)
		}
	}
	state, err := winsetup.LoadOrCreateSetupState(target.Directory, string(backend))
	if err != nil {
		return fmt.Errorf("load windows setup state: %w", err)
	}

	if !state.PhaseCompleted(winsetup.PhasePreflight) {
		_ = state.StartPhase(target.Directory, winsetup.PhasePreflight, "checking disk space and media")
		if _, err := winsetup.CheckDiskSpace(target.Directory, windowsMinimumFreeBytes); err != nil {
			_ = state.FailPhase(target.Directory, winsetup.PhasePreflight, err)
			return err
		}
		if cfg.isoPath != "" && !isURL(cfg.isoPath) {
			v, err := winsetup.VerifyMedia(cfg.isoPath, winsetup.MediaVerifyOptions{})
			if err != nil {
				_ = state.FailPhase(target.Directory, winsetup.PhasePreflight, err)
				return err
			}
			state.MediaPath = v.Path
		}
		_ = state.CompletePhase(target.Directory, winsetup.PhasePreflight, "ok")
	}

	if backend == windowsBackendVZ {
		installed := windowsVZUpDiskExists(target.Directory)
		if cfg.force || !installed || state.Phases[winsetup.PhaseDiskApplied].Status == winsetup.PhaseFailed {
			if err := ensureWindowsUpLicense(target.Directory, state, cfg); err != nil {
				return err
			}
		}
		return runWindowsVZUpPipeline(cfg)
	}
	if backend != windowsBackendQEMU {
		return fmt.Errorf("cove up -windows currently supports -windows-backend qemu or vz")
	}
	if err := handleDoctorQEMU(nil, os.Stdout); err != nil {
		return err
	}

	installed := windowsQEMUUpDiskExists(target.Directory)
	if !installed || cfg.force {
		if err := ensureWindowsUpLicense(target.Directory, state, cfg); err != nil {
			return err
		}
	}

	recipes := splitRecipes(cfg.vzscripts)
	if !installed || cfg.force {
		if len(recipes) == 0 {
			recipes = defaultWindowsQEMUUpRecipes()
		}
		fmt.Println("=== Step 1/2: Installing Windows (QEMU/HVF) ===")
		fmt.Println()
		fmt.Printf("=== Step 2/2: Boot + vzscripts (%s) ===\n", strings.Join(recipes, ", "))
		_ = state.StartPhase(target.Directory, winsetup.PhaseDiskApplied, "qemu unattended install")
		err := runWindowsQEMUUpWithVZScripts(true, recipes, cfg.noShutdown, cfg.verbose)
		if err != nil {
			_ = state.FailPhase(target.Directory, winsetup.PhaseDiskApplied, err)
			return err
		}
		_ = state.CompletePhase(target.Directory, winsetup.PhaseDiskApplied, "ok")
		_ = state.CompletePhase(target.Directory, winsetup.PhaseFirstBoot, "ok")
		_ = state.CompletePhase(target.Directory, winsetup.PhaseAgentProvisioned, "ok")
		_ = state.CompletePhase(target.Directory, winsetup.PhaseReady, "ok")
		return nil
	}

	fmt.Println("=== Step 1/2: Install (Windows QEMU disk exists) ===")
	if len(recipes) == 0 {
		fmt.Println()
		fmt.Println("=== Step 2/2: Booting Windows (QEMU/HVF) ===")
		return runWindowsQEMUVM()
	}
	fmt.Println()
	fmt.Printf("=== Step 2/2: Boot + vzscripts (%s) ===\n", strings.Join(recipes, ", "))
	return runWindowsQEMUUpWithVZScripts(false, recipes, cfg.noShutdown, cfg.verbose)
}

func defaultWindowsQEMUUpRecipes() []string {
	recipes := []string{"windows-install"}
	if enableClipboard {
		recipes = append(recipes, "windows-clipboard")
	}
	return recipes
}

func runWindowsQEMUUpWithVZScripts(install bool, recipes []string, noShutdown, verboseMode bool) error {
	if err := validateVZScriptRecipes(recipes); err != nil {
		return err
	}
	target := currentVMSelection()
	vmErr := make(chan error, 1)
	go func() {
		if install {
			vmErr <- installWindowsQEMUVM()
			return
		}
		vmErr <- runWindowsQEMUVM()
	}()

	monitor := qemuMonitorPathForVMDir(target.Directory)
	if err := waitWindowsQEMUUpMonitor(monitor, vmErr, 5*time.Minute); err != nil {
		return err
	}
	cfg := vzscriptConfig{
		execTimeout:          30 * time.Minute,
		verbose:              verboseMode,
		guestOS:              "windows",
		qemuMonitorPath:      monitor,
		qemuAgentAddress:     qemuAgentAddressForVMDir(target.Directory),
		qemuUserAgentAddress: qemuUserAgentAddressForVMDir(target.Directory),
		qemuArtifactDir:      filepath.Join(target.Directory, "qemu", "vzscript"),
		env: []string{
			"USERNAME=" + provisionUser,
			"PASSWORD=" + provisionPassword,
		},
	}
	if err := runVZScriptWithDepsOrVMErr(recipes, cfg, vmErr); err != nil {
		if !errors.Is(err, errVMExitedDuringVZScripts) {
			_ = qemuMonitorCommand(monitor, "quit")
			_ = waitWindowsQEMUUpExit(vmErr, 30*time.Second)
		}
		return err
	}
	fmt.Println("=== Done: vzscripts ===")

	if noShutdown {
		fmt.Println("\nAll post-boot scripts complete. VM is still running.")
		return <-vmErr
	}

	fmt.Println("\nShutting down Windows VM...")
	script := []byte("guest-exec shutdown.exe /s /t 0\n")
	if err := runVZScriptOrVMErr(script, "windows-qemu-shutdown", cfg, vmErr); err != nil {
		return err
	}
	if err := waitWindowsQEMUUpExit(vmErr, 5*time.Minute); err != nil {
		return err
	}
	fmt.Println("\nPost-install complete.")
	return nil
}

var (
	windowsVZUpInstallLocked = installWindowsVZVMWithConfigLocked
	windowsVZUpBoot          = runWindowsVZUpBoot
)

// runWindowsVZUpPipeline installs (when missing or -force) and boots a Windows
// VZ VM. During install, it holds run.lock continuously across -force disk
// removal and installWindowsVZVMWithConfigLocked (lock order:
// mutationguard(coveRoot) -> run.lock(vmDir) -> release mutationguard) so no
// competing run or install can interleave between removal and install.
func ensureWindowsUpLicense(vmDir string, state *winsetup.SetupState, cfg upConfig) error {
	if state.PhaseCompleted(winsetup.PhaseLicenseAccepted) {
		return nil
	}
	_ = state.StartPhase(vmDir, winsetup.PhaseLicenseAccepted, "awaiting license acceptance")
	if _, err := winsetup.EnsureLicenseAccepted(vmDir, winsetup.LicenseOptions{
		AcceptFlag:  cfg.acceptWindowsLicense,
		MediaSource: cfg.isoPath,
		IsTTY:       stdinIsTTY(),
	}); err != nil {
		_ = state.FailPhase(vmDir, winsetup.PhaseLicenseAccepted, err)
		return err
	}
	_ = state.CompletePhase(vmDir, winsetup.PhaseLicenseAccepted, "accepted")
	return nil
}

func runWindowsVZUpPipeline(cfg upConfig) error {
	target := currentVMSelection()
	state, err := winsetup.LoadOrCreateSetupState(target.Directory, "vz")
	if err != nil {
		return fmt.Errorf("load windows setup state: %w", err)
	}

	installed := windowsVZUpDiskExists(target.Directory)
	needsInstall := cfg.force || !installed || (state.Phases[winsetup.PhaseDiskApplied].Status == winsetup.PhaseFailed)
	if needsInstall {
		if err := runWindowsVZUpInstallStep(cfg, target); err != nil {
			return err
		}
		if reloaded, err := winsetup.LoadSetupState(target.Directory); err == nil {
			state = reloaded
		}
		if !state.PhaseCompleted(winsetup.PhaseDiskApplied) {
			_ = state.CompletePhase(target.Directory, winsetup.PhaseDiskApplied, "disk applied")
		}
	} else {
		fmt.Println("=== Step 1/2: Install (Windows VZ disk exists; resuming boot) ===")
	}

	fmt.Println()
	fmt.Println("=== Step 2/2: Booting Windows (Apple VZ) ===")
	_ = state.StartPhase(target.Directory, winsetup.PhaseFirstBoot, "booting installed disk")
	savedISO := isoPath
	isoPath = ""
	defer func() { isoPath = savedISO }()
	if err := windowsVZUpBoot(cfg, target); err != nil {
		_ = state.FailPhase(target.Directory, winsetup.PhaseFirstBoot, err)
		return err
	}
	_ = state.CompletePhase(target.Directory, winsetup.PhaseFirstBoot, "boot completed")
	_ = state.CompletePhase(target.Directory, winsetup.PhaseAgentProvisioned, "viewer/agent session active")
	_ = state.CompletePhase(target.Directory, winsetup.PhaseReady, "ready")
	return nil
}

func runWindowsVZUpInstallStep(cfg upConfig, target vmSelection) error {
	lock, err := acquireInstallerRunLock(target.Directory)
	if err != nil {
		return fmt.Errorf("install windows vz: %w", err)
	}
	released := false
	defer func() {
		if !released {
			_ = lock.Release()
		}
	}()

	installed := windowsVZUpDiskExists(target.Directory)
	if installed && !cfg.force {
		fmt.Println("=== Step 1/2: Install (Windows VZ disk exists) ===")
		released = true
		if err := lock.Release(); err != nil {
			return fmt.Errorf("release installer lock: %w", err)
		}
		return nil
	}

	fmt.Println("=== Step 1/2: Installing Windows (Apple VZ unattended) ===")
	rc, hc := currentWindowsRunAndHostConfig()
	if err := checkWindowsVZDevices(rc); err != nil {
		return err
	}
	if cfg.force && installed {
		if _, err := resolveVZDisplayToken(target.Directory, ""); err != nil {
			return fmt.Errorf("resolve installer token: %w", err)
		}
		if err := os.Remove(filepath.Join(target.Directory, "windows-disk.img")); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove existing windows disk: %w", err)
		}
	}

	if err := windowsVZUpInstallLocked(rc, hc, os.Stderr); err != nil {
		return fmt.Errorf("install windows vz: %w", err)
	}
	released = true
	if err := lock.Release(); err != nil {
		return fmt.Errorf("release installer lock: %w", err)
	}
	return nil
}

func runWindowsVZUpBoot(cfg upConfig, target vmSelection) error {
	ep, certPEM, keyPEM, err := wintransport.EnsureDisplayEndpoint(target.Directory, "https://"+vzDisplayDefault)
	if err != nil {
		return fmt.Errorf("ensure vz-display endpoint: %w", err)
	}
	if cfg.gui {
		return runVZDisplayAndVM(runWindowsVM, func(ctx context.Context, ready func()) error {
			return runWindowsVZDisplayWindow(ctx, target.Directory, target.Name, vzDisplayDefault, ep.Token, 16*time.Millisecond,
				func(s *vzDisplayServer) { s.onReady = ready })
		})
	}

	srvTLS, err := wintransport.ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("configure vz-display tls: %w", err)
	}
	server := newVZDisplayServer(ep.Token)
	defer server.close()
	listener, err := vzDisplayListen(vzDisplayDefault)
	if err != nil {
		return fmt.Errorf("listen %s: %w", vzDisplayDefault, err)
	}
	defer listener.Close()
	if err := server.prepareStaging(target.Directory); err != nil {
		return fmt.Errorf("prepare staging dir: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	ep.URL = fmt.Sprintf("https://%s:%d", vzDisplayGateway, port)
	if err := wintransport.WriteEndpointConfig(wintransport.DisplayEndpointPath(target.Directory), ep); err != nil {
		return fmt.Errorf("write display-endpoint.json: %w", err)
	}
	httpServer := newVZDisplayHTTPServer(server.handler())
	httpServer.TLSConfig = srvTLS
	go httpServer.Serve(tls.NewListener(listener, srvTLS))
	defer httpServer.Close()
	if loopbackListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		defer loopbackListener.Close()
		go httpServer.Serve(tls.NewListener(loopbackListener, srvTLS))
	}
	fmt.Printf("vz-display listening on https://%s\n", listener.Addr().String())
	return runWindowsVM()
}

func waitWindowsQEMUUpMonitor(sock string, vmErr <-chan error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case err := <-vmErr:
			if err != nil {
				return fmt.Errorf("windows qemu exited before monitor was ready: %w", err)
			}
			return fmt.Errorf("windows qemu exited before monitor was ready")
		case <-timer.C:
			return fmt.Errorf("timed out waiting for qemu monitor %s", sock)
		case <-ticker.C:
			if err := qemuMonitorCommand(sock, "info status"); err == nil {
				return nil
			}
		}
	}
}

func runVZScriptWithDepsOrVMErr(recipes []string, cfg vzscriptConfig, vmErr <-chan error) error {
	scriptErr := make(chan error, 1)
	go func() {
		scriptErr <- runVZScriptWithDeps(recipes, cfg)
	}()
	select {
	case err := <-scriptErr:
		if err != nil {
			return err
		}
		return nil
	case err := <-vmErr:
		if err != nil {
			return fmt.Errorf("%w: %v", errVMExitedDuringVZScripts, err)
		}
		return errVMExitedDuringVZScripts
	}
}

func waitWindowsQEMUUpExit(vmErr <-chan error, timeout time.Duration) error {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-vmErr:
		return err
	case <-timer.C:
		return fmt.Errorf("timed out waiting for windows qemu vm to exit")
	}
}

// runUpWithVZScripts boots the VM in a goroutine, runs the given vzscript
// recipes followed by an optional plain setup-script, and either shuts down
// the VM or leaves it running based on noShutdown. If the VM exits
// unexpectedly during script execution, the error is returned immediately.
func runUpWithVZScripts(env commandEnv, recipes []string, setupScript string, noShutdown, verboseMode bool, verifyUser, envUser, envPassword string, rc vmrun.RunConfig, hc vmrun.HostConfig, metrics *standaloneMetricsRun) error {
	if err := validateVZScriptRecipes(recipes); err != nil {
		return err
	}

	sock := GetControlSocketPath()
	cfg := vzscriptConfig{
		socketPath:  sock,
		execTimeout: 30 * time.Minute,
		verbose:     verboseMode,
		env: []string{
			"USERNAME=" + envUser,
			"PASSWORD=" + envPassword,
		},
	}

	// Run vzscripts in a goroutine. The VM must run on the main thread
	// because runMacOSVM does AppKit operations (NSWindow, VZVirtualMachineView)
	// that require the main OS thread.
	scriptsDone := make(chan error, 1)
	go func() {
		// Wait for the guest agent.
		fmt.Fprintln(env.Stdout, "Waiting for VM to boot and guest agent...")
		waitScript := []byte("guest-wait 15m\n")
		if err := runVZScript(waitScript, "wait-for-agent", cfg); err != nil {
			scriptsDone <- fmt.Errorf("wait-for-agent: %w", err)
			return
		}
		metrics.MarkAgentReady()
		if err := verifyProvisioningForUp(env, sock, verifyUser); err != nil {
			_, _ = ctlSendRequest(sock, &controlpb.ControlRequest{Type: "agent-shutdown"}, 30*time.Second, "agent-shutdown")
			scriptsDone <- err
			return
		}

		if len(recipes) > 0 {
			fmt.Fprintf(env.Stdout, "\n=== Running vzscripts: %s ===\n", strings.Join(recipes, ", "))
			if err := runVZScriptWithDeps(recipes, cfg); err != nil {
				scriptsDone <- err
				return
			}
			fmt.Fprintln(env.Stdout, "=== Done: vzscripts ===")
		}

		if setupScript != "" {
			fmt.Fprintf(env.Stdout, "\n=== Running setup-script: %s ===\n", setupScript)
			if err := runSetupScript(setupScript); err != nil {
				scriptsDone <- err
				return
			}
			fmt.Fprintf(env.Stdout, "=== Done: setup-script ===\n")
		}

		if noShutdown {
			fmt.Fprintln(env.Stdout, "\nAll post-boot scripts complete. VM is still running.")
			fmt.Fprintln(env.Stdout, "Use 'cove ctl stop' to shut it down.")
			scriptsDone <- nil
			return
		}

		// Shut down the VM gracefully.
		fmt.Fprintln(env.Stdout, "\nShutting down VM...")
		_, _ = ctlSendRequest(sock, &controlpb.ControlRequest{Type: "agent-shutdown"}, 30*time.Second, "agent-shutdown")
		fmt.Fprintln(env.Stdout, "\nPost-install complete.")
		scriptsDone <- nil
	}()

	// Run the VM on the main thread (required for AppKit).
	// This blocks until the VM exits (user closes window, shutdown, or crash).
	vmErr := runMacOSVMWithConfig(rc, hc, nil, metrics)

	// Check if scripts reported an error before VM exited.
	select {
	case err := <-scriptsDone:
		if err != nil {
			return err
		}
	default:
	}

	return vmErr
}

func runUpMacOSVM(env commandEnv, verifyUser string, verboseMode bool, rc vmrun.RunConfig, hc vmrun.HostConfig, metrics *standaloneMetricsRun) error {
	if strings.TrimSpace(verifyUser) == "" {
		return runMacOSVMWithConfig(rc, hc, nil, metrics)
	}
	sock := GetControlSocketPath()
	cfg := vzscriptConfig{
		socketPath:  sock,
		execTimeout: 30 * time.Minute,
		verbose:     verboseMode,
	}
	verifyDone := make(chan error, 1)
	go func() {
		fmt.Fprintln(env.Stdout, "Waiting for VM to boot and guest agent...")
		waitScript := []byte("guest-wait 15m\n")
		if err := runVZScript(waitScript, "wait-for-agent", cfg); err != nil {
			verifyDone <- fmt.Errorf("wait-for-agent: %w", err)
			return
		}
		if err := verifyProvisioningForUp(env, sock, verifyUser); err != nil {
			_, _ = ctlSendRequest(sock, &controlpb.ControlRequest{Type: "agent-shutdown"}, 30*time.Second, "agent-shutdown")
			verifyDone <- err
			return
		}
		verifyDone <- nil
	}()

	vmErr := runMacOSVMWithConfig(rc, hc, nil, metrics)
	select {
	case err := <-verifyDone:
		if err != nil {
			return err
		}
	default:
	}
	return vmErr
}

func verifyProvisioningForUp(env commandEnv, sock, user string) error {
	if strings.TrimSpace(user) == "" {
		return nil
	}
	client := NewControlClient(sock)
	info, err := verifyProvisionedGuestUser(client, user)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "Provisioning verified: user %s uid=%d home=%s\n", user, info.UID, info.Home)
	return nil
}

// runLinuxUpPipeline executes the install -> run pipeline for Linux VMs.
// Cloud-init handles user provisioning during install, so no inject step is needed.
func runLinuxUpPipeline(env commandEnv, cfg upConfig, target vmSelection, rc vmrun.RunConfig, hc vmrun.HostConfig, metrics *standaloneMetricsRun) error {
	installed := vmAlreadyInstalled(target.Directory, true)

	// Step 1: Install Linux VM (skip if already installed).
	if installed && !cfg.force {
		fmt.Fprintln(env.Stdout, "=== Step 1/2: Install (already done) ===")
	} else {
		fmt.Fprintln(env.Stdout, "=== Step 1/2: Installing Linux VM ===")
		createStarted := time.Now()
		provConfig, err := linuxProvisionConfigForUp(cfg)
		if err != nil {
			return err
		}
		if err := installLinuxVMWithConfig(env.Stderr, provConfig); err != nil {
			metrics.EmitMetricEvent("vm_create", createStarted, err.Error(), map[string]any{"command": "up", "guest_os": "linux"})
			return fmt.Errorf("install: %w", err)
		}
		metrics.EmitMetricEvent("vm_create", createStarted, "ok", map[string]any{"command": "up", "guest_os": "linux"})
	}

	// Step 2: Boot VM and optionally run vzscripts and/or setup-script.
	recipes := splitRecipes(cfg.vzscripts)
	if len(recipes) > 0 || cfg.setupScriptPath != "" {
		if len(recipes) > 0 {
			savePostInstallRecipes(target.Directory, cfg.vzscripts)
		}
		fmt.Fprintln(env.Stdout)
		switch {
		case len(recipes) > 0 && cfg.setupScriptPath != "":
			fmt.Fprintf(env.Stdout, "=== Step 2/2: Boot + vzscripts (%s) + setup-script (%s) ===\n", cfg.vzscripts, cfg.setupScriptPath)
		case len(recipes) > 0:
			fmt.Fprintf(env.Stdout, "=== Step 2/2: Boot + vzscripts (%s) ===\n", cfg.vzscripts)
		default:
			fmt.Fprintf(env.Stdout, "=== Step 2/2: Boot + setup-script (%s) ===\n", cfg.setupScriptPath)
		}
		return runLinuxUpWithVZScripts(env, recipes, cfg.setupScriptPath, cfg.noShutdown, cfg.verbose, cfg.user, cfg.password, rc, hc, metrics)
	}

	fmt.Fprintln(env.Stdout)
	fmt.Fprintln(env.Stdout, "=== Step 2/2: Booting Linux VM ===")
	return runLinuxVMWithConfig(rc, hc, nil, metrics)
}

func linuxProvisionConfigForUp(cfg upConfig) (LinuxProvisionConfig, error) {
	variant, err := parseLinuxVariant(cfg.distro, cfg.desktop)
	if err != nil {
		return LinuxProvisionConfig{}, err
	}
	provConfig := DefaultLinuxProvisionConfigForVariant(variant, cfg.desktopInstaller)
	provConfig.Username = cfg.user
	provConfig.Password = cfg.password
	if variant == LinuxVariantDesktop {
		provConfig.AutoLogin = true
	}
	return provConfig, nil
}

// runLinuxUpWithVZScripts boots a Linux VM, runs vzscript recipes and an
// optional plain setup-script, then shuts down (unless noShutdown).
func runLinuxUpWithVZScripts(env commandEnv, recipes []string, setupScript string, noShutdown, verboseMode bool, envUser, envPassword string, rc vmrun.RunConfig, hc vmrun.HostConfig, metrics *standaloneMetricsRun) error {
	if err := validateVZScriptRecipes(recipes); err != nil {
		return err
	}

	sock := GetControlSocketPath()
	cfg := vzscriptConfig{
		socketPath:  sock,
		execTimeout: 30 * time.Minute,
		verbose:     verboseMode,
		env: []string{
			"USERNAME=" + envUser,
			"PASSWORD=" + envPassword,
		},
	}

	scriptsDone := make(chan error, 1)
	go func() {
		fmt.Fprintln(env.Stdout, "Waiting for VM to boot and guest agent...")
		waitScript := []byte("guest-wait 15m\n")
		if err := runVZScript(waitScript, "wait-for-agent", cfg); err != nil {
			scriptsDone <- fmt.Errorf("wait-for-agent: %w", err)
			return
		}
		metrics.MarkAgentReady()

		if len(recipes) > 0 {
			fmt.Fprintf(env.Stdout, "\n=== Running vzscripts: %s ===\n", strings.Join(recipes, ", "))
			if err := runVZScriptWithDeps(recipes, cfg); err != nil {
				scriptsDone <- err
				return
			}
			fmt.Fprintln(env.Stdout, "=== Done: vzscripts ===")
		}

		if setupScript != "" {
			fmt.Fprintf(env.Stdout, "\n=== Running setup-script: %s ===\n", setupScript)
			if err := runSetupScript(setupScript); err != nil {
				scriptsDone <- err
				return
			}
			fmt.Fprintf(env.Stdout, "=== Done: setup-script ===\n")
		}

		if noShutdown {
			fmt.Fprintln(env.Stdout, "\nAll post-boot scripts complete. VM is still running.")
			fmt.Fprintln(env.Stdout, "Use 'cove ctl stop' to shut it down.")
			scriptsDone <- nil
			return
		}

		fmt.Fprintln(env.Stdout, "\nShutting down VM...")
		_, _ = ctlSendRequest(sock, &controlpb.ControlRequest{Type: "agent-shutdown"}, 30*time.Second, "agent-shutdown")
		fmt.Fprintln(env.Stdout, "\nPost-install complete.")
		scriptsDone <- nil
	}()

	vmErr := runLinuxVMWithConfig(rc, hc, nil, metrics)

	select {
	case err := <-scriptsDone:
		if err != nil && vmErr == nil {
			return err
		}
	default:
	}

	return vmErr
}

// runVZScriptOrVMErr runs a vzscript while also monitoring the VM error
// channel. If the VM exits before the script completes, the VM error is
// returned. This prevents scripts from hanging if the VM crashes during boot.
func runVZScriptOrVMErr(script []byte, name string, cfg vzscriptConfig, vmErr <-chan error) error {
	scriptErr := make(chan error, 1)
	go func() {
		scriptErr <- runVZScript(script, name, cfg)
	}()
	select {
	case err := <-scriptErr:
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		return nil
	case err := <-vmErr:
		if err != nil {
			return fmt.Errorf("vm exited during %s: %w", name, err)
		}
		return fmt.Errorf("vm exited unexpectedly during %s", name)
	}
}

// splitRecipes splits a comma-separated recipe list, trimming whitespace.
func splitRecipes(s string) []string {
	var names []string
	for _, name := range strings.Split(s, ",") {
		name = strings.TrimSpace(name)
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func validateVZScriptRecipes(recipes []string) error {
	seen := map[string]bool{}
	inProgress := map[string]bool{}

	var walk func(name, requiredBy string) error
	walk = func(name, requiredBy string) error {
		if seen[name] {
			return nil
		}
		if inProgress[name] {
			return fmt.Errorf("dependency cycle detected at %s", name)
		}

		data, err := loadVZScriptData(name)
		if err != nil {
			if requiredBy != "" {
				return fmt.Errorf("dependency %q (required by %s) cannot be resolved: %w", name, requiredBy, err)
			}
			return fmt.Errorf("recipe %q: %w", name, err)
		}

		inProgress[name] = true
		defer delete(inProgress, name)

		meta := parseScriptMeta(txtar.Parse(data).Comment)
		for _, dep := range meta.requires {
			if err := walk(dep, name); err != nil {
				return err
			}
		}

		seen[name] = true
		return nil
	}

	for _, name := range recipes {
		if err := walk(name, ""); err != nil {
			return err
		}
	}
	return nil
}

// stageVZScriptInjectsForVM loads the named vzscript recipes and their transitive
// dependencies, extracts any # inject: directives from their metadata, and
// stages the referenced txtar files into the existing provisioning staging
// directory. This runs between stageProvisioningFilesForVM and applyProvisioningFilesForVM
// so the inject files are included in the same disk-write pass.
func stageVZScriptInjectsForVM(env commandEnv, target vmSelection, recipes []string) error {
	stagingDir := provisionStagingDirForVM(target)
	manifest, err := readManifest(stagingDir)
	if err != nil {
		return fmt.Errorf("read staging manifest: %w", err)
	}

	staged := 0
	seen := map[string]bool{}

	// walk recursively resolves dependencies and stages inject directives.
	var walk func(name string) error
	walk = func(name string) error {
		if seen[name] {
			return nil
		}
		seen[name] = true

		data, err := loadVZScriptData(name)
		if err != nil {
			return fmt.Errorf("load recipe %s: %w", name, err)
		}
		ar := txtar.Parse(data)
		meta := parseScriptMeta(ar.Comment)

		// Resolve dependencies first (depth-first).
		for _, dep := range meta.requires {
			if err := walk(dep); err != nil {
				return err
			}
		}

		if len(meta.inject) == 0 {
			return nil
		}

		// Index txtar files by name for lookup.
		fileIndex := map[string][]byte{}
		for _, f := range ar.Files {
			fileIndex[f.Name] = f.Data
		}

		for _, inj := range meta.inject {
			content, ok := fileIndex[inj.txtarFile]
			if !ok {
				return fmt.Errorf("recipe %s: inject references txtar file %q, but it is not in the archive", name, inj.txtarFile)
			}
			mode := parseFileMode(inj.mode, 0644)
			if err := stageFile(stagingDir, inj.guestPath, content, mode, inj.owner, manifest); err != nil {
				return fmt.Errorf("recipe %s: stage inject %s: %w", name, inj.guestPath, err)
			}
			staged++
		}
		return nil
	}

	for _, name := range recipes {
		if err := walk(name); err != nil {
			return err
		}
	}

	if staged > 0 {
		if err := writeManifest(stagingDir, manifest); err != nil {
			return fmt.Errorf("update manifest: %w", err)
		}
		fmt.Fprintf(env.Stdout, "Staged %d file(s) from vzscript inject directives\n", staged)
	}
	return nil
}

// parseFileMode parses an octal mode string like "0755". Returns defaultMode
// if s is empty or unparseable.
func parseFileMode(s string, defaultMode os.FileMode) os.FileMode {
	if s == "" {
		return defaultMode
	}
	v, err := strconv.ParseUint(s, 8, 32)
	if err != nil {
		return defaultMode
	}
	return os.FileMode(v)
}
