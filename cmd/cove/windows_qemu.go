package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmc/cove/internal/vmrun"
	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/wintransport"
)

type windowsBackend string

const (
	windowsBackendVZ   windowsBackend = "vz"
	windowsBackendQEMU windowsBackend = "qemu"
)

func parseWindowsBackend(s string) (windowsBackend, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", string(windowsBackendQEMU):
		return windowsBackendQEMU, nil
	case string(windowsBackendVZ), "virtualization":
		return windowsBackendVZ, nil
	default:
		return "", fmt.Errorf("invalid -windows-backend %q (must be qemu or vz)", s)
	}
}

// windowsBackendForVMDir infers which backend installed the VM in dir: the
// qemu backend writes windows.qcow2 and a qemu subdirectory, the vz backend
// writes windows-disk.img. It reports false when dir holds neither, so a fresh
// install follows the requested backend.
func windowsBackendForVMDir(dir string) (windowsBackend, bool) {
	if dir == "" {
		return "", false
	}
	if info, err := os.Stat(filepath.Join(dir, "windows.qcow2")); err == nil && !info.IsDir() {
		return windowsBackendQEMU, true
	}
	if info, err := os.Stat(filepath.Join(dir, "qemu")); err == nil && info.IsDir() {
		return windowsBackendQEMU, true
	}
	if info, err := os.Stat(filepath.Join(dir, "windows-disk.img")); err == nil && !info.IsDir() {
		return windowsBackendVZ, true
	}
	return "", false
}

// resolveWindowsBackend picks the backend for a VM directory. An explicitly
// requested backend always wins; otherwise an existing VM keeps the backend it
// was installed with, so a change of default does not strand it.
func resolveWindowsBackend(mode, vmDir string, explicit bool) (windowsBackend, error) {
	backend, err := parseWindowsBackend(mode)
	if err != nil {
		return "", err
	}
	if explicit {
		return backend, nil
	}
	if inferred, ok := windowsBackendForVMDir(vmDir); ok {
		return inferred, nil
	}
	return backend, nil
}

type windowsQEMUConfig struct {
	NetworkSettings     *windowsNetworkSettings
	QEMUPath            string
	QEMUImgPath         string
	EFICodePath         string
	EFIVarsTemplatePath string

	VMDir       string
	DiskPath    string
	DiskFormat  string
	DiskSizeGB  uint64
	EFIVarsPath string
	ISOPath     string

	CPUCount             uint
	MemoryGB             uint64
	NetworkMode          string
	Headless             bool
	DisplayDevice        string
	InputDevice          string
	Nodefaults           bool
	EnableClipboard      bool
	DisplaySize          string
	SMBSharedDirectory   string
	SerialOutput         string
	SerialLogPath        string
	MonitorSockPath      string
	VNCHost              string
	VNCPort              int
	GuestUsername        string
	GuestPassword        string
	AutounattendISOPath  string
	VirtioISOPath        string
	SpiceGuestToolsPath  string
	AgentExecutablePath  string
	AgentHostAddress     string
	AgentHostPort        int
	AgentGuestPort       int
	UserAgentHostAddress string
	UserAgentHostPort    int
	UserAgentGuestPort   int
}

var windowsQEMUOpenURL = func(url string) error {
	return exec.Command("open", url).Run()
}

func installWindowsQEMUVM() error {
	rc := vmrunRunConfig(vmrun.GuestWindows)
	hc := vmrunHostConfig()
	return installWindowsQEMUVMWithConfig(rc, hc, os.Stderr)
}

func installWindowsQEMUVMWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig, quotaWarnings io.Writer) error {
	if quotaWarnings == nil {
		quotaWarnings = io.Discard
	}
	fmt.Println("=== Windows VM Installer (QEMU/HVF) ===")

	lock, err := acquireInstallerRunLock(hc.VMDir)
	if err != nil {
		return fmt.Errorf("cove install -windows -windows-backend qemu: %w", err)
	}
	defer func() {
		if releaseErr := lock.Release(); releaseErr != nil {
			fmt.Fprintf(os.Stderr, "warning: release run.lock: %v\n", releaseErr)
		}
	}()
	diskPath := windowsQEMUResolvedDiskPath(rc.DiskPath, hc.VMDir)
	if err := checkWindowsInstallDisk(diskPath); err != nil {
		return err
	}

	noteVMRuntimePhase(hc.VMDir, "starting", "qemu-install-prepare")

	saveHardwareConfig(hc.VMDir)
	persistInstallQuota(quotaWarnings, hc.VMDir)
	if err := applyInstallDiskQuota(quotaWarnings, hc.VMDir); err != nil {
		return err
	}

	windowsISO, err := ensureWindowsISO()
	if err != nil {
		return err
	}
	rc.ResolveISO(windowsISO)
	fmt.Printf("Using Windows ISO: %s\n", windowsISO)

	cfg, err := windowsQEMUConfigFromRun(rc, hc, true)
	if err != nil {
		return err
	}
	if err := ensureWindowsQEMUDisk(cfg); err != nil {
		return err
	}
	if err := ensureWindowsQEMUEFIVars(cfg.EFIVarsPath, cfg.EFIVarsTemplatePath); err != nil {
		return err
	}
	agentPath, err := ensureWindowsQEMUAgentExecutable(hc.VMDir)
	if err != nil {
		return fmt.Errorf("build windows vz-agent: %w", err)
	}
	provConfig, err := windowsQEMUProvisionConfigFromFlags(hc.VMDir, agentPath, cfg.AgentGuestPort, cfg.UserAgentGuestPort)
	if err != nil {
		return err
	}
	creds, err := wintransport.EnsureAgentCredentials(hc.VMDir)
	if err != nil {
		return fmt.Errorf("ensure windows vz-agent credentials: %w", err)
	}
	provConfig.AgentDaemonToken = creds.Daemon.Token
	provConfig.AgentUserToken = creds.User.Token
	provConfig.AgentDaemonCertPEM = creds.Daemon.CertPEM
	provConfig.AgentDaemonKeyPEM = creds.Daemon.KeyPEM
	provConfig.AgentUserCertPEM = creds.User.CertPEM
	provConfig.AgentUserKeyPEM = creds.User.KeyPEM
	if cfg.EnableClipboard {
		spiceTools, err := winsetup.EnsureWindowsSpiceGuestTools("")
		if err != nil {
			return fmt.Errorf("ensure Windows SPICE guest tools: %w", err)
		}
		provConfig.SpiceGuestToolsExecutable = spiceTools
		cfg.SpiceGuestToolsPath = spiceTools
	}
	autounattendISO, err := winsetup.CreateAutounattendISO(hc.VMDir, provConfig)
	if err != nil {
		return fmt.Errorf("create windows autounattend ISO: %w", err)
	}
	defer os.Remove(autounattendISO)
	virtioISO, err := winsetup.EnsureVirtIODriversISO("")
	if err != nil {
		return fmt.Errorf("ensure windows virtio drivers ISO: %w", err)
	}
	cfg.AutounattendISOPath = autounattendISO
	cfg.VirtioISOPath = virtioISO
	cfg.AgentExecutablePath = agentPath
	cfg.GuestUsername = provConfig.Username

	fmt.Printf("Configuring QEMU: %d CPUs, %d GB RAM\n", cfg.CPUCount, cfg.MemoryGB)
	fmt.Printf("QEMU disk: %s\n", cfg.DiskPath)
	fmt.Printf("QEMU EFI vars: %s\n", cfg.EFIVarsPath)
	fmt.Printf("Windows autounattend ISO: %s\n", cfg.AutounattendISOPath)
	fmt.Printf("Windows VirtIO drivers ISO: %s\n", cfg.VirtioISOPath)
	if cfg.SpiceGuestToolsPath != "" {
		fmt.Printf("Windows SPICE guest tools: %s\n", cfg.SpiceGuestToolsPath)
	}
	fmt.Printf("Windows vz-agent: %s\n", cfg.AgentExecutablePath)
	if cfg.AgentHostPort != 0 {
		fmt.Printf("Windows vz-agent host endpoint: %s:%d -> guest :%d\n", cfg.AgentHostAddress, cfg.AgentHostPort, cfg.AgentGuestPort)
	}
	if cfg.UserAgentHostPort != 0 {
		fmt.Printf("Windows vz-agent user endpoint: %s:%d -> guest :%d\n", cfg.UserAgentHostAddress, cfg.UserAgentHostPort, cfg.UserAgentGuestPort)
	}
	printWindowsQEMUVNCHint(cfg)
	return runWindowsQEMU(cfg, true)
}

func runWindowsQEMUVM() error {
	rc := vmrunRunConfig(vmrun.GuestWindows)
	hc := vmrunHostConfig()
	return runWindowsQEMUVMWithConfig(rc, hc)
}

func runWindowsQEMUVMWithConfig(rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	fmt.Println("=== Windows VM Runner (QEMU/HVF) ===")

	lock, err := AcquireRunLock(hc.VMDir)
	if err != nil {
		return fmt.Errorf("cove run -windows -windows-backend qemu: %w", err)
	}
	defer func() {
		if releaseErr := lock.Release(); releaseErr != nil {
			fmt.Fprintf(os.Stderr, "warning: release run.lock: %v\n", releaseErr)
		}
	}()

	return runWindowsQEMUVMWithConfigLocked(rc, hc)
}

func runWindowsQEMUVMWithConfigLocked(rc vmrun.RunConfig, hc vmrun.HostConfig) error {
	fmt.Println("=== Windows VM Runner (QEMU/HVF) ===")

	noteVMRuntimePhase(hc.VMDir, "starting", "qemu-run-prepare")

	saveHardwareConfig(hc.VMDir)

	cfg, err := windowsQEMUConfigFromRun(rc, hc, false)
	if err != nil {
		return err
	}
	if _, err := os.Stat(cfg.DiskPath); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("windows QEMU disk image not found: %s\nrun 'cove install -windows -windows-backend qemu -iso <path>' first", cfg.DiskPath)
		}
		return fmt.Errorf("stat Windows QEMU disk image: %w", err)
	}
	if err := ensureWindowsQEMUEFIVars(cfg.EFIVarsPath, cfg.EFIVarsTemplatePath); err != nil {
		return err
	}

	fmt.Printf("Configuring QEMU: %d CPUs, %d GB RAM\n", cfg.CPUCount, cfg.MemoryGB)
	fmt.Printf("QEMU disk: %s\n", cfg.DiskPath)
	fmt.Printf("QEMU EFI vars: %s\n", cfg.EFIVarsPath)
	printWindowsQEMUVNCHint(cfg)
	return runWindowsQEMU(cfg, false)
}

func printWindowsQEMUVNCHint(cfg windowsQEMUConfig) {
	if cfg.VNCPort != 0 {
		fmt.Printf("QEMU VNC: %s\n", windowsQEMUVNCURL(cfg))
	}
}

func windowsQEMUConfigFromRun(rc vmrun.RunConfig, hc vmrun.HostConfig, install bool) (windowsQEMUConfig, error) {
	qemuPath, err := findQEMUTool("COVE_QEMU_SYSTEM_AARCH64", "qemu-system-aarch64")
	if err != nil {
		return windowsQEMUConfig{}, err
	}
	qemuImgPath, err := findQEMUTool("COVE_QEMU_IMG", "qemu-img")
	if err != nil {
		return windowsQEMUConfig{}, err
	}
	efiCodePath, err := findQEMUFile("COVE_QEMU_EFI_CODE", []string{
		"edk2-aarch64-code.fd",
		"QEMU_EFI.fd",
	})
	if err != nil {
		return windowsQEMUConfig{}, err
	}
	efiVarsTemplatePath, err := findQEMUFile("COVE_QEMU_EFI_VARS_TEMPLATE", []string{
		"edk2-arm-vars.fd",
		"QEMU_VARS.fd",
	})
	if err != nil {
		return windowsQEMUConfig{}, err
	}

	qemuDir := filepath.Join(hc.VMDir, "qemu")
	diskPath := windowsQEMUResolvedDiskPath(rc.DiskPath, hc.VMDir)

	iso := ""
	if install || rc.ISOPath != "" {
		iso = rc.ISOPath
	}
	serialLogPath := filepath.Join(qemuDir, "serial.log")
	serialOutput := rc.SerialOutput
	if !flagWasProvided(flag.CommandLine, "serial") {
		serialOutput = serialLogPath
	}
	// Values recorded by an earlier install or run of this VM outrank the
	// environment and the built-in defaults, so a later `cove run` reuses them.
	persisted := qemuMetadataForVMDir(hc.VMDir)
	smbSharedDirectory, err := windowsQEMUSharedDirectory(os.Stderr, windowsSharedDirFlag, persisted.SMBSharedDirectory)
	if err != nil {
		return windowsQEMUConfig{}, err
	}
	cfg := windowsQEMUConfig{
		QEMUPath:            qemuPath,
		QEMUImgPath:         qemuImgPath,
		EFICodePath:         efiCodePath,
		EFIVarsTemplatePath: efiVarsTemplatePath,
		VMDir:               hc.VMDir,
		DiskPath:            diskPath,
		DiskFormat:          windowsQEMUDiskFormat(diskPath),
		DiskSizeGB:          rc.DiskSizeGB,
		EFIVarsPath:         filepath.Join(qemuDir, "efi_vars.fd"),
		ISOPath:             iso,
		CPUCount:            rc.CPUCount,
		MemoryGB:            rc.MemoryGB,
		NetworkMode:         rc.NetworkMode,
		Headless:            rc.Headless,
		DisplayDevice:       windowsQEMUDisplayDeviceFromEnv(),
		InputDevice:         windowsQEMUInputDeviceFromEnv(),
		Nodefaults:          windowsQEMUNodefaultsFromEnv(),
		EnableClipboard:     rc.EnableClipboard,
		DisplaySize:         windowsQEMUChosenDisplaySize(windowsDisplaySizeFlag, persisted.DisplaySize),
		SMBSharedDirectory:  smbSharedDirectory,
		SerialOutput:        serialOutput,
		SerialLogPath:       serialLogPath,
		MonitorSockPath:     filepath.Join(qemuDir, "monitor.sock"),
	}
	if vncAddress != "" {
		port, err := parsePortSpec(vncAddress)
		if err != nil {
			return windowsQEMUConfig{}, fmt.Errorf("parse qemu vnc port: %w", err)
		}
		if port < 5900 {
			return windowsQEMUConfig{}, fmt.Errorf("qemu vnc port must be 5900 or higher")
		}
		cfg.VNCHost = "127.0.0.1"
		cfg.VNCPort = int(port)
	}
	settings, err := loadWindowsNetworkSettings(hc.VMDir)
	if err != nil {
		return windowsQEMUConfig{}, err
	}
	overrides := windowsNetworkFlags
	overrides.NetworkSet = overrides.NetworkSet || flagWasProvided(flag.CommandLine, "network") || flagWasProvided(flag.CommandLine, "net")
	settings, err = resolveWindowsNetworkSettings(settings, rc.NetworkMode, overrides)
	if err != nil {
		return windowsQEMUConfig{}, err
	}
	if err := applyWindowsNetworkSettings(&cfg, settings); err != nil {
		return windowsQEMUConfig{}, err
	}
	if err := os.Mkdir(qemuDir, 0755); err != nil && !os.IsExist(err) {
		return windowsQEMUConfig{}, err
	}
	if err := requireVMDirectory(qemuDir); err != nil {
		return windowsQEMUConfig{}, err
	}
	return cfg, nil
}

func windowsQEMUProvisionConfigFromFlags(vmDir, agentPath string, agentPort, userAgentPort int) (winsetup.ProvisionConfig, error) {
	cfg := winsetup.DefaultProvisionConfig()
	if provisionUser != "" {
		cfg.Username = provisionUser
	}
	if provisionPassword != "" {
		cfg.Password = provisionPassword
	} else {
		pw, err := winsetup.EnsureProvisionPassword(vmDir)
		if err != nil {
			return cfg, fmt.Errorf("ensure windows user password: %w", err)
		}
		cfg.Password = pw
		fmt.Printf("Windows account password saved in %s\n", winsetup.ProvisionPasswordPath(vmDir))
	}
	cfg.LocalAdmin = provisionAdmin
	cfg.AgentExecutable = agentPath
	cfg.AgentTCPPort = agentPort
	cfg.AgentUserTCPPort = userAgentPort
	return cfg, nil
}

func ensureWindowsQEMUAgentExecutable(vmDir string) (string, error) {
	if err := requireVMDirectory(vmDir); err != nil {
		return "", err
	}
	path := filepath.Join(vmDir, "qemu", "vz-agent-windows-arm64.exe")
	if err := os.Mkdir(filepath.Dir(path), 0755); err != nil && !os.IsExist(err) {
		return "", fmt.Errorf("create windows agent directory: %w", err)
	}
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags", agentBuildLDFlagsForOS("windows"), "-o", path, "./cmd/vz-agent")
	cmd.Env = agentBuildEnv("windows", "arm64", os.Getenv("COVE_SRC") == "" && coveModuleVersion() != "")
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go build ./cmd/vz-agent: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return path, nil
}

func findQEMUTool(envName, tool string) (string, error) {
	if path := strings.TrimSpace(os.Getenv(envName)); path != "" {
		if err := executableFile(path); err != nil {
			return "", fmt.Errorf("%s: %w", envName, err)
		}
		return path, nil
	}
	if path, err := exec.LookPath(tool); err == nil {
		return path, nil
	}
	for _, dir := range []string{
		"/opt/homebrew/bin",
		"/usr/local/bin",
		filepath.Join(os.Getenv("HOME"), ".local/homebrew/bin"),
	} {
		path := filepath.Join(dir, tool)
		if err := executableFile(path); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%s not found; install QEMU or set %s", tool, envName)
}

func executableFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	if info.Mode()&0111 == 0 {
		return fmt.Errorf("%s is not executable", path)
	}
	return nil
}

func findQEMUFile(envName string, names []string) (string, error) {
	if path := strings.TrimSpace(os.Getenv(envName)); path != "" {
		if err := regularFile(path); err != nil {
			return "", fmt.Errorf("%s: %w", envName, err)
		}
		return path, nil
	}
	for _, dir := range []string{
		"/Applications/UTM.app/Contents/Resources/qemu",
		"/opt/homebrew/share/qemu",
		"/usr/local/share/qemu",
		filepath.Join(os.Getenv("HOME"), ".local/homebrew/share/qemu"),
	} {
		for _, name := range names {
			path := filepath.Join(dir, name)
			if err := regularFile(path); err == nil {
				return path, nil
			}
		}
	}
	return "", fmt.Errorf("%s not found; install UTM/QEMU firmware or set %s", strings.Join(names, " or "), envName)
}

func regularFile(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	return nil
}

func windowsQEMUDiskFormat(path string) string {
	if strings.EqualFold(filepath.Ext(path), ".qcow2") {
		return "qcow2"
	}
	return "raw"
}

func windowsQEMUResolvedDiskPath(path, vmDir string) string {
	if path == "" {
		return filepath.Join(vmDir, "windows.qcow2")
	}
	if !filepath.IsAbs(path) {
		return filepath.Join(vmDir, path)
	}
	return path
}

func checkWindowsInstallDisk(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return fmt.Errorf("refuse to install Windows onto existing disk %s; use cove run or choose a new disk path", path)
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("stat Windows install disk: %w", err)
	}
	return nil
}

func ensureWindowsQEMUDisk(cfg windowsQEMUConfig) error {
	if err := checkWindowsInstallDisk(cfg.DiskPath); err != nil {
		return err
	}
	if err := requireVMDirectory(filepath.Dir(cfg.DiskPath)); err != nil {
		return fmt.Errorf("create Windows QEMU disk directory: %w", err)
	}
	if cfg.DiskFormat != "qcow2" {
		fmt.Printf("Creating raw QEMU disk image: %s (%d GB)\n", cfg.DiskPath, cfg.DiskSizeGB)
		return createInstallDiskImage(cfg.DiskPath, cfg.DiskSizeGB)
	}
	fmt.Printf("Creating QEMU disk image: %s (%d GB)\n", cfg.DiskPath, cfg.DiskSizeGB)
	cmd := exec.Command(cfg.QEMUImgPath, "create", "-f", "qcow2", cfg.DiskPath, fmt.Sprintf("%dG", cfg.DiskSizeGB))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("create QEMU disk image: %w", err)
	}
	return nil
}

func ensureWindowsQEMUEFIVars(varsPath, templatePath string) error {
	if info, err := os.Stat(varsPath); err == nil && info.Size() > 0 {
		return nil
	} else if err == nil {
		if err := os.Remove(varsPath); err != nil {
			return fmt.Errorf("remove empty QEMU EFI vars: %w", err)
		}
	} else if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("stat QEMU EFI vars: %w", err)
	}
	if err := requireVMDirectory(filepath.Dir(varsPath)); err != nil {
		return fmt.Errorf("create QEMU EFI vars directory: %w", err)
	}

	in, err := os.Open(templatePath)
	if err != nil {
		return fmt.Errorf("open QEMU EFI vars template: %w", err)
	}
	defer in.Close()

	out, err := os.OpenFile(varsPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("create QEMU EFI vars: %w", err)
	}
	removeOnError := true
	defer func() {
		out.Close()
		if removeOnError {
			os.Remove(varsPath)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy QEMU EFI vars template: %w", err)
	}
	const varsSize = 64 * 1024 * 1024
	if err := out.Truncate(varsSize); err != nil {
		return fmt.Errorf("pad QEMU EFI vars: %w", err)
	}
	removeOnError = false
	return nil
}

func runWindowsQEMU(cfg windowsQEMUConfig, install bool) error {
	return runWindowsQEMUContext(context.Background(), cfg, install)
}

func runWindowsQEMUContext(ctx context.Context, cfg windowsQEMUConfig, install bool) error {
	noteVMRuntimePhase(cfg.VMDir, "starting", "qemu-start")
	args, err := windowsQEMUArgs(cfg)
	if err != nil {
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-args")
		return err
	}
	if err := removeWindowsQEMUMonitorSocket(cfg.MonitorSockPath); err != nil {
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-monitor-socket")
		return err
	}
	commandPath := filepath.Join(filepath.Dir(cfg.MonitorSockPath), "launch.sh")
	if err := writeWindowsQEMUCommand(commandPath, cfg.QEMUPath, args); err != nil {
		fmt.Fprintf(os.Stderr, "warning: write QEMU launch script: %v\n", err)
	} else {
		fmt.Printf("QEMU launch script: %s\n", commandPath)
	}
	metadataPath := filepath.Join(filepath.Dir(cfg.MonitorSockPath), "metadata.json")
	if err := writeWindowsQEMUMetadata(metadataPath, cfg, args); err != nil {
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-metadata")
		return fmt.Errorf("write QEMU metadata: %w", err)
	}
	readmePath := filepath.Join(filepath.Dir(cfg.MonitorSockPath), "README")
	if err := writeWindowsQEMUReadme(readmePath, cfg); err != nil {
		fmt.Fprintf(os.Stderr, "warning: write QEMU README: %v\n", err)
	}
	fmt.Printf("Launching QEMU: %s\n", cfg.QEMUPath)
	if cfg.SerialOutput != "" && cfg.SerialOutput != "none" && cfg.SerialOutput != "stdout" {
		fmt.Printf("QEMU serial log: %s\n", cfg.SerialOutput)
	}

	cmd := exec.CommandContext(ctx, cfg.QEMUPath, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-start")
		return fmt.Errorf("start QEMU: %w", err)
	}
	processPath := windowsQEMUProcessPath(cfg)
	process := windowsQEMUProcessMetadata{
		State:           "running",
		CovePID:         os.Getpid(),
		QEMUPID:         cmd.Process.Pid,
		StartedAt:       time.Now().UTC(),
		MonitorSockPath: cfg.MonitorSockPath,
	}
	if err := writeWindowsQEMUProcessMetadata(processPath, process); err != nil {
		fmt.Fprintf(os.Stderr, "warning: write QEMU process metadata: %v\n", err)
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		close(done)
	}()
	if err := waitWindowsQEMUMonitor(cfg.MonitorSockPath, done, 5*time.Second); err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			<-done
		}
		process.State = "error"
		process.ExitError = err.Error()
		exitedAt := time.Now().UTC()
		process.ExitedAt = &exitedAt
		_ = writeWindowsQEMUProcessMetadata(processPath, process)
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-monitor")
		return err
	}
	controlServer, err := startWindowsQEMUControlServer(ctx, cfg.VMDir)
	if err != nil {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			<-done
		}
		process.State = "error"
		process.ExitError = err.Error()
		exitedAt := time.Now().UTC()
		process.ExitedAt = &exitedAt
		_ = writeWindowsQEMUProcessMetadata(processPath, process)
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-control")
		return fmt.Errorf("start qemu control socket: %w", err)
	}
	defer controlServer.Stop()
	noteVMRuntimePhase(cfg.VMDir, "running", "qemu-monitor-ready")
	fmt.Printf("QEMU monitor: %s\n", cfg.MonitorSockPath)
	fmt.Printf("Control socket: %s\n", controlServer.SocketPath())
	if err := openWindowsQEMUVNCIfNeeded(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "warning: open QEMU VNC console: %v\n", err)
	}
	if install && windowsQEMUAutoBootKey() {
		go windowsQEMUSendBootKeys(cfg.MonitorSockPath, windowsQEMUBootKeyConfigFromEnv())
	}
	waitErr := <-done
	exitedAt := time.Now().UTC()
	process.ExitedAt = &exitedAt
	if waitErr != nil {
		process.State = "error"
		process.ExitError = waitErr.Error()
		_ = writeWindowsQEMUProcessMetadata(processPath, process)
		noteVMRuntimePhase(cfg.VMDir, "error", "qemu-exited")
		return fmt.Errorf("QEMU exited: %w", waitErr)
	}
	process.State = "stopped"
	_ = writeWindowsQEMUProcessMetadata(processPath, process)
	noteVMRuntimeState(cfg.VMDir, "stopped")
	return nil
}

func openWindowsQEMUVNCIfNeeded(cfg windowsQEMUConfig) error {
	if cfg.Headless {
		return nil
	}
	url := windowsQEMUVNCURL(cfg)
	if url == "" {
		return nil
	}
	return windowsQEMUOpenURL(url)
}

func removeWindowsQEMUMonitorSocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat stale QEMU monitor socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("refuse to remove non-socket QEMU monitor path: %s", path)
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale QEMU monitor socket: %w", err)
	}
	return nil
}

func waitWindowsQEMUMonitor(sock string, done <-chan error, timeout time.Duration) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("QEMU exited before monitor was ready: %w", err)
			}
			return fmt.Errorf("QEMU exited before monitor was ready")
		case <-deadline.C:
			return fmt.Errorf("QEMU monitor did not become ready: %s", sock)
		case <-tick.C:
			conn, err := net.DialTimeout("unix", sock, 100*time.Millisecond)
			if err == nil {
				conn.Close()
				return nil
			}
		}
	}
}

func windowsQEMUAutoBootKey() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("COVE_QEMU_AUTO_BOOT_KEY"))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

type windowsQEMUBootKeyConfig struct {
	Delay    time.Duration
	Count    int
	Interval time.Duration
}

func windowsQEMUBootKeyConfigFromEnv() windowsQEMUBootKeyConfig {
	return windowsQEMUBootKeyConfig{
		Delay:    windowsQEMUEnvDuration("COVE_QEMU_BOOT_KEY_DELAY", 6*time.Second),
		Count:    windowsQEMUEnvInt("COVE_QEMU_BOOT_KEY_COUNT", 4),
		Interval: windowsQEMUEnvDuration("COVE_QEMU_BOOT_KEY_INTERVAL", 4*time.Second),
	}
}

func windowsQEMUEnvInt(name string, def int) int {
	s := strings.TrimSpace(os.Getenv(name))
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return def
	}
	return n
}

func windowsQEMUEnvDuration(name string, def time.Duration) time.Duration {
	s := strings.TrimSpace(os.Getenv(name))
	if s == "" {
		return def
	}
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return d
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 {
		return time.Duration(n) * time.Second
	}
	return def
}

func windowsQEMUDisplayDeviceFromEnv() string {
	s := strings.ToLower(strings.TrimSpace(os.Getenv("COVE_QEMU_DISPLAY_DEVICE")))
	if s == "" {
		return "ramfb+virtio-gpu-pci"
	}
	return strings.ReplaceAll(s, ",", "+")
}

func windowsQEMUNodefaultsFromEnv() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("COVE_QEMU_NODEFAULTS"))) {
	case "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func windowsQEMUSendBootKeys(sock string, cfg windowsQEMUBootKeyConfig) {
	time.Sleep(cfg.Delay)
	for i := 0; i < cfg.Count; i++ {
		if err := windowsQEMUSendMonitorCommand(sock, "sendkey spc"); err != nil {
			fmt.Fprintf(os.Stderr, "warning: send qemu boot key: %v\n", err)
		}
		if i+1 < cfg.Count {
			time.Sleep(cfg.Interval)
		}
	}
}

func windowsQEMUSendMonitorCommand(sock, command string) error {
	conn, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return fmt.Errorf("dial qemu monitor: %w", err)
	}
	defer conn.Close()
	if _, err := fmt.Fprintln(conn, command); err != nil {
		return err
	}
	return nil
}

func windowsQEMUArgs(cfg windowsQEMUConfig) ([]string, error) {
	if cfg.ISOPath != "" {
		if _, err := os.Stat(cfg.ISOPath); err != nil {
			return nil, fmt.Errorf("stat Windows ISO: %w", err)
		}
	}
	displayArgs, err := windowsQEMUDisplayDeviceArgsSize(cfg.DisplayDevice, windowsQEMUDisplaySizeArgFor(cfg.DisplaySize))
	if err != nil {
		return nil, err
	}

	args := []string{
		"-machine", windowsQEMUMachineArg(cfg.MemoryGB),
		"-cpu", "host",
		"-smp", strconv.Itoa(int(cfg.CPUCount)),
		"-m", fmt.Sprintf("%dG", cfg.MemoryGB),
	}
	if cfg.Nodefaults {
		args = append(args, "-nodefaults", "-vga", "none")
	}
	args = append(args,
		"-drive", "if=pflash,format=raw,readonly=on,unit=0,file.locking=off,file="+windowsQEMUOptionValue(cfg.EFICodePath),
		"-drive", "if=pflash,format=raw,unit=1,file="+windowsQEMUOptionValue(cfg.EFIVarsPath),
	)
	args = append(args, displayArgs...)
	inputArgs, err := windowsQEMUInputDeviceArgs(cfg.InputDevice)
	if err != nil {
		return nil, err
	}
	args = append(args, inputArgs...)
	args = append(args,
		"-object", "rng-random,id=rng0,filename=/dev/urandom",
		"-device", "virtio-rng-pci,rng=rng0",
		"-drive", fmt.Sprintf("if=none,id=hd0,format=%s,file=%s", cfg.DiskFormat, windowsQEMUOptionValue(cfg.DiskPath)),
		"-device", "nvme,drive=hd0,serial=covewindows001,bootindex=2",
	)
	if cfg.EnableClipboard {
		args = append(args, windowsQEMUClipboardArgs()...)
	}
	if cfg.ISOPath != "" {
		args = append(args,
			"-drive", "if=none,id=cd0,format=raw,media=cdrom,readonly=on,file="+windowsQEMUOptionValue(cfg.ISOPath),
			"-device", "usb-storage,drive=cd0,bootindex=1",
		)
	}
	if cfg.VirtioISOPath != "" {
		if _, err := os.Stat(cfg.VirtioISOPath); err != nil {
			return nil, fmt.Errorf("stat Windows VirtIO ISO: %w", err)
		}
		args = append(args,
			"-drive", "if=none,id=virtio0,format=raw,media=cdrom,readonly=on,file="+windowsQEMUOptionValue(cfg.VirtioISOPath),
			"-device", "usb-storage,drive=virtio0",
		)
	}
	if cfg.AutounattendISOPath != "" {
		if _, err := os.Stat(cfg.AutounattendISOPath); err != nil {
			return nil, fmt.Errorf("stat Windows autounattend ISO: %w", err)
		}
		args = append(args,
			"-drive", "if=none,id=oemdrv0,format=raw,media=cdrom,readonly=on,file="+windowsQEMUOptionValue(cfg.AutounattendISOPath),
			"-device", "usb-storage,drive=oemdrv0",
		)
	}
	netArgs, err := windowsQEMUNetworkArgs(cfg)
	if err != nil {
		return nil, err
	}
	args = append(args, netArgs...)
	args = append(args, windowsQEMUSerialArgs(cfg)...)
	args = append(args,
		"-monitor", "unix:"+cfg.MonitorSockPath+",server=on,wait=off",
	)
	if cfg.VNCPort != 0 {
		args = append(args, "-display", "none", "-vnc", windowsQEMUVNCArg(cfg))
	} else if cfg.Headless {
		args = append(args, "-display", "none")
	} else {
		args = append(args, "-display", "cocoa,zoom-to-fit=on,show-cursor=on")
	}
	return args, nil
}

func windowsQEMUOptionValue(s string) string {
	return strings.ReplaceAll(s, ",", ",,")
}

func windowsQEMUClipboardArgs() []string {
	return []string{
		"-device", "virtio-serial-pci,id=virtio-serial0,max_ports=16",
		"-chardev", "qemu-vdagent,id=vdagent0,name=vdagent,clipboard=on,mouse=off",
		"-device", "virtserialport,bus=virtio-serial0.0,chardev=vdagent0,name=com.redhat.spice.0",
	}
}

func windowsQEMUDisplayDeviceArgs(device string) ([]string, error) {
	return windowsQEMUDisplayDeviceArgsSize(device, windowsQEMUDisplaySizeArg())
}

func windowsQEMUDisplayDeviceArgsSize(device, sizeArg string) ([]string, error) {
	virtioGPU := "virtio-gpu-pci," + sizeArg
	switch strings.ToLower(strings.TrimSpace(device)) {
	case "", "ramfb":
		return []string{"-device", "ramfb"}, nil
	case "virtio-gpu", "virtio-gpu-pci":
		return []string{"-device", virtioGPU}, nil
	case "ramfb+virtio-gpu", "ramfb+virtio-gpu-pci", "virtio-gpu+ramfb", "virtio-gpu-pci+ramfb":
		return []string{
			"-device", "ramfb",
			"-device", virtioGPU,
		}, nil
	case "bochs", "bochs-display":
		return []string{"-device", "bochs-display"}, nil
	case "none":
		return nil, nil
	default:
		return nil, fmt.Errorf("invalid COVE_QEMU_DISPLAY_DEVICE %q (must be ramfb, virtio-gpu-pci, ramfb+virtio-gpu-pci, bochs-display, or none)", device)
	}
}

// windowsQEMUDefaultDisplaySize is the guest display geometry used when
// neither -windows-display-size, the VM metadata, nor COVE_QEMU_DISPLAY_SIZE applies.
const windowsQEMUDefaultDisplaySize = "1280x800"

// The virtio-gpu device rejects geometries below VGA, so sizes smaller than
// this are refused when they are parsed rather than silently replaced.
const (
	windowsQEMUMinDisplayWidth  = 640
	windowsQEMUMinDisplayHeight = 480
)

// parseDisplaySize parses a WxH display geometry such as "1440x900".
func parseDisplaySize(s string) (width, height int, err error) {
	trimmed := strings.ToLower(strings.TrimSpace(s))
	w, h, ok := strings.Cut(trimmed, "x")
	if !ok {
		return 0, 0, fmt.Errorf("invalid display size %q (must be WxH, for example 1280x800)", s)
	}
	width, err = strconv.Atoi(strings.TrimSpace(w))
	if err != nil || width <= 0 {
		return 0, 0, fmt.Errorf("invalid display size %q (width must be a positive integer)", s)
	}
	height, err = strconv.Atoi(strings.TrimSpace(h))
	if err != nil || height <= 0 {
		return 0, 0, fmt.Errorf("invalid display size %q (height must be a positive integer)", s)
	}
	if width < windowsQEMUMinDisplayWidth || height < windowsQEMUMinDisplayHeight {
		return 0, 0, fmt.Errorf("display size %q is smaller than the minimum %dx%d", s, windowsQEMUMinDisplayWidth, windowsQEMUMinDisplayHeight)
	}
	return width, height, nil
}

// windowsQEMUChosenDisplaySize resolves the guest display geometry the user
// asked for from, in order of precedence, the -windows-display-size flag, the
// size persisted in the VM metadata, and COVE_QEMU_DISPLAY_SIZE. It returns ""
// when none of them applies, so the built-in default is never persisted and a
// later COVE_QEMU_DISPLAY_SIZE still takes effect. Unparseable values are
// skipped; the flag is validated when it is parsed.
func windowsQEMUChosenDisplaySize(flagValue, persisted string) string {
	for _, s := range []string{flagValue, persisted, os.Getenv("COVE_QEMU_DISPLAY_SIZE")} {
		width, height, err := parseDisplaySize(s)
		if err != nil {
			continue
		}
		return fmt.Sprintf("%dx%d", width, height)
	}
	return ""
}

// windowsQEMUDisplaySize is windowsQEMUChosenDisplaySize with the built-in
// default filled in.
func windowsQEMUDisplaySize(flagValue, persisted string) string {
	if size := windowsQEMUChosenDisplaySize(flagValue, persisted); size != "" {
		return size
	}
	return windowsQEMUDefaultDisplaySize
}

// windowsQEMUDisplaySizeArgFor renders a WxH size as virtio-gpu device options.
func windowsQEMUDisplaySizeArgFor(size string) string {
	width, height, err := parseDisplaySize(size)
	if err != nil {
		width, height, _ = parseDisplaySize(windowsQEMUDefaultDisplaySize)
	}
	return fmt.Sprintf("xres=%d,yres=%d", width, height)
}

func windowsQEMUDisplaySizeArg() string {
	return windowsQEMUDisplaySizeArgFor(windowsQEMUDisplaySize("", ""))
}

func windowsQEMUInputDeviceFromEnv() string {
	s := strings.TrimSpace(os.Getenv("COVE_QEMU_INPUT_DEVICE"))
	if s == "" {
		return "usb-tablet"
	}
	return s
}

func windowsQEMUInputDeviceArgs(device string) ([]string, error) {
	switch strings.ToLower(strings.TrimSpace(device)) {
	case "", "tablet", "usb-tablet":
		return []string{
			"-device", "qemu-xhci,id=xhci",
			"-device", "usb-kbd,bus=xhci.0",
			"-device", "usb-tablet,bus=xhci.0",
		}, nil
	case "mouse", "usb-mouse":
		return []string{
			"-device", "qemu-xhci,id=xhci",
			"-device", "usb-kbd,bus=xhci.0",
			"-device", "usb-mouse,bus=xhci.0",
		}, nil
	default:
		return nil, fmt.Errorf("invalid COVE_QEMU_INPUT_DEVICE %q (must be usb-mouse or usb-tablet)", device)
	}
}

func windowsQEMUMachineArg(memoryGB uint64) string {
	if memoryGB > 3 {
		return "virt,accel=hvf"
	}
	return "virt,accel=hvf,highmem=off"
}

func pickFreeLocalTCPPort() (int, error) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("allocate qemu agent host port: %w", err)
	}
	defer lis.Close()
	addr, ok := lis.Addr().(*net.TCPAddr)
	if !ok || addr.Port == 0 {
		return 0, fmt.Errorf("allocate qemu agent host port: unexpected address %s", lis.Addr())
	}
	return addr.Port, nil
}

// windowsQEMUSharedDirectory resolves the host directory shared with the guest
// over SMB from, in order of precedence, the -windows-shared-dir flag, the
// directory persisted in the VM metadata, and COVE_QEMU_SMB_DIR. It returns ""
// when none is set. A directory named for this run must exist, but a persisted
// one that has since been deleted or renamed is reported on warn and skipped
// rather than failing the boot.
func windowsQEMUSharedDirectory(warn io.Writer, flagValue, persisted string) (string, error) {
	for _, src := range []struct {
		name     string
		path     string
		optional bool
	}{
		{name: "-windows-shared-dir", path: flagValue},
		{name: "qemu/metadata.json smbSharedDirectory", path: persisted, optional: true},
		{name: "COVE_QEMU_SMB_DIR", path: os.Getenv("COVE_QEMU_SMB_DIR")},
	} {
		path := strings.TrimSpace(src.path)
		if path == "" {
			continue
		}
		dir, err := validateWindowsQEMUSharedDirectory(src.name, path)
		if err != nil {
			if src.optional {
				if warn != nil {
					fmt.Fprintf(warn, "warning: ignoring shared directory: %v\n", err)
				}
				continue
			}
			return "", err
		}
		return dir, nil
	}
	return "", nil
}

func validateWindowsQEMUSharedDirectory(source, path string) (string, error) {
	abs, err := filepath.Abs(expandTilde(path))
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", fmt.Errorf("%s: %w", source, err)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s: %s is not a directory", source, abs)
	}
	if strings.Contains(abs, ",") {
		return "", fmt.Errorf("%s: %s contains comma, which qemu -netdev user cannot parse", source, abs)
	}
	return abs, nil
}

func windowsQEMUNetworkArgs(cfg windowsQEMUConfig) ([]string, error) {
	switch strings.TrimSpace(strings.ToLower(cfg.NetworkMode)) {
	case "", "nat":
		netdev := "user,id=net0"
		if cfg.SMBSharedDirectory != "" {
			netdev += ",smb=" + cfg.SMBSharedDirectory
		}
		if cfg.AgentHostPort != 0 && cfg.AgentGuestPort != 0 {
			netdev += fmt.Sprintf(",hostfwd=tcp:%s:%d-:%d", cfg.AgentHostAddress, cfg.AgentHostPort, cfg.AgentGuestPort)
		}
		if cfg.UserAgentHostPort != 0 && cfg.UserAgentGuestPort != 0 {
			netdev += fmt.Sprintf(",hostfwd=tcp:%s:%d-:%d", cfg.UserAgentHostAddress, cfg.UserAgentHostPort, cfg.UserAgentGuestPort)
		}
		return []string{
			"-netdev", netdev,
			"-device", "virtio-net-pci,netdev=net0",
		}, nil
	case "none":
		return nil, nil
	default:
		return nil, fmt.Errorf("-windows-backend qemu supports -network nat or none, not %q", cfg.NetworkMode)
	}
}

func windowsQEMUSerialArgs(cfg windowsQEMUConfig) []string {
	switch strings.TrimSpace(cfg.SerialOutput) {
	case "", "stdout":
		return []string{"-serial", "stdio"}
	case "none":
		return []string{"-serial", "none"}
	default:
		return []string{"-serial", "file:" + cfg.SerialOutput}
	}
}

type windowsQEMUMetadata struct {
	NetworkMode          string   `json:"networkMode,omitempty"`
	Backend              string   `json:"backend"`
	QEMUPath             string   `json:"qemuPath"`
	QEMUVersion          string   `json:"qemuVersion,omitempty"`
	EFICodePath          string   `json:"efiCodePath"`
	EFIVarsTemplatePath  string   `json:"efiVarsTemplatePath"`
	EFIVarsPath          string   `json:"efiVarsPath"`
	DiskPath             string   `json:"diskPath"`
	DiskFormat           string   `json:"diskFormat"`
	ISOPath              string   `json:"isoPath,omitempty"`
	Display              string   `json:"display"`
	DisplaySize          string   `json:"displaySize,omitempty"`
	InputDevice          string   `json:"inputDevice,omitempty"`
	Clipboard            bool     `json:"clipboard"`
	SMBSharedDirectory   string   `json:"smbSharedDirectory,omitempty"`
	SerialOutput         string   `json:"serialOutput"`
	MonitorSockPath      string   `json:"monitorSockPath"`
	VNCEndpoint          string   `json:"vncEndpoint,omitempty"`
	VNCURL               string   `json:"vncURL,omitempty"`
	GuestUsername        string   `json:"guestUsername,omitempty"`
	GuestPassword        string   `json:"guestPassword,omitempty"`
	AutounattendISOPath  string   `json:"autounattendIsoPath,omitempty"`
	VirtioISOPath        string   `json:"virtioIsoPath,omitempty"`
	SpiceGuestToolsPath  string   `json:"spiceGuestToolsPath,omitempty"`
	AgentExecutablePath  string   `json:"agentExecutablePath,omitempty"`
	AgentHostAddress     string   `json:"agentHostAddress,omitempty"`
	AgentHostPort        int      `json:"agentHostPort,omitempty"`
	AgentGuestPort       int      `json:"agentGuestPort,omitempty"`
	UserAgentHostAddress string   `json:"userAgentHostAddress,omitempty"`
	UserAgentHostPort    int      `json:"userAgentHostPort,omitempty"`
	UserAgentGuestPort   int      `json:"userAgentGuestPort,omitempty"`
	Args                 []string `json:"args"`
}

type windowsQEMUProcessMetadata struct {
	State           string     `json:"state"`
	CovePID         int        `json:"covePid"`
	QEMUPID         int        `json:"qemuPid"`
	StartedAt       time.Time  `json:"startedAt"`
	ExitedAt        *time.Time `json:"exitedAt,omitempty"`
	ExitError       string     `json:"exitError,omitempty"`
	MonitorSockPath string     `json:"monitorSockPath"`
}

func windowsQEMUProcessPath(cfg windowsQEMUConfig) string {
	return filepath.Join(filepath.Dir(cfg.MonitorSockPath), "process.json")
}

func writeWindowsQEMUProcessMetadata(path string, metadata windowsQEMUProcessMetadata) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func writeWindowsQEMUMetadata(path string, cfg windowsQEMUConfig, args []string) error {
	if cfg.NetworkSettings != nil {
		if err := saveWindowsNetworkSettings(cfg.VMDir, *cfg.NetworkSettings); err != nil {
			return err
		}
	}
	metadata := windowsQEMUMetadata{
		NetworkMode:          cfg.NetworkMode,
		Backend:              "qemu-hvf",
		QEMUPath:             cfg.QEMUPath,
		QEMUVersion:          windowsQEMUVersion(cfg.QEMUPath),
		EFICodePath:          cfg.EFICodePath,
		EFIVarsTemplatePath:  cfg.EFIVarsTemplatePath,
		EFIVarsPath:          cfg.EFIVarsPath,
		DiskPath:             cfg.DiskPath,
		DiskFormat:           cfg.DiskFormat,
		ISOPath:              cfg.ISOPath,
		Display:              cfg.DisplayDevice,
		DisplaySize:          cfg.DisplaySize,
		InputDevice:          cfg.InputDevice,
		Clipboard:            cfg.EnableClipboard,
		SMBSharedDirectory:   cfg.SMBSharedDirectory,
		SerialOutput:         cfg.SerialOutput,
		MonitorSockPath:      cfg.MonitorSockPath,
		VNCEndpoint:          windowsQEMUVNCEndpoint(cfg),
		VNCURL:               windowsQEMUVNCURL(cfg),
		GuestUsername:        cfg.GuestUsername,
		AutounattendISOPath:  cfg.AutounattendISOPath,
		VirtioISOPath:        cfg.VirtioISOPath,
		SpiceGuestToolsPath:  cfg.SpiceGuestToolsPath,
		AgentExecutablePath:  cfg.AgentExecutablePath,
		AgentHostAddress:     cfg.AgentHostAddress,
		AgentHostPort:        cfg.AgentHostPort,
		AgentGuestPort:       cfg.AgentGuestPort,
		UserAgentHostAddress: cfg.UserAgentHostAddress,
		UserAgentHostPort:    cfg.UserAgentHostPort,
		UserAgentGuestPort:   cfg.UserAgentGuestPort,
		Args:                 append([]string(nil), args...),
	}
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0644)
}

func windowsQEMUVersion(qemuPath string) string {
	out, err := exec.Command(qemuPath, "--version").Output()
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

func windowsQEMUDisplay(cfg windowsQEMUConfig) string {
	if cfg.Headless {
		return "none"
	}
	return "cocoa"
}

func writeWindowsQEMUReadme(path string, cfg windowsQEMUConfig) error {
	text := fmt.Sprintf(`cove Windows QEMU/HVF backend artifacts

This is a direct QEMU/HVF backend. UTM is used only as a firmware asset source
when firmware is found under /Applications/UTM.app/Contents/Resources/qemu.

Monitor:
  nc -U %s

Display:
  %s

Useful monitor commands:
  info status
  screendump /tmp/cove-windows-qemu-screen.ppm
  sendkey spc

Artifacts:
  metadata: %s
  process metadata: %s
	  launch script: %s
	  display device: %s
	  clipboard: %t
	  vnc: %s
	  guest username: %s
	  guest password: %s
	  SMB shared directory: %s
	  serial: %s
  EFI vars: %s
  disk: %s
  autounattend ISO: %s
  VirtIO drivers ISO: %s
  SPICE guest tools: %s
  Windows vz-agent: %s
  Windows vz-agent host endpoint: %s
  Windows vz-agent user endpoint: %s

Display experiment:
  COVE_QEMU_DISPLAY_DEVICE=ramfb+virtio-gpu-pci
  COVE_QEMU_DISPLAY_DEVICE=virtio-gpu-pci
  COVE_QEMU_DISPLAY_DEVICE=ramfb
`, cfg.MonitorSockPath,
		windowsQEMUVNCHelp(cfg),
		filepath.Join(filepath.Dir(cfg.MonitorSockPath), "metadata.json"),
		windowsQEMUProcessPath(cfg),
		filepath.Join(filepath.Dir(cfg.MonitorSockPath), "launch.sh"),
		cfg.DisplayDevice,
		cfg.EnableClipboard,
		windowsQEMUVNCEndpoint(cfg),
		cfg.GuestUsername,
		"stored in " + winsetup.ProvisionPasswordPath(cfg.VMDir) + " (0600)",
		cfg.SMBSharedDirectory,
		cfg.SerialOutput,
		cfg.EFIVarsPath,
		cfg.DiskPath,
		cfg.AutounattendISOPath,
		cfg.VirtioISOPath,
		cfg.SpiceGuestToolsPath,
		cfg.AgentExecutablePath,
		windowsQEMUAgentEndpoint(cfg),
		windowsQEMUUserAgentEndpoint(cfg),
	)
	return os.WriteFile(path, []byte(text), 0644)
}

func windowsQEMUAgentEndpoint(cfg windowsQEMUConfig) string {
	if cfg.AgentHostAddress == "" || cfg.AgentHostPort == 0 {
		return ""
	}
	return net.JoinHostPort(cfg.AgentHostAddress, strconv.Itoa(cfg.AgentHostPort))
}

func windowsQEMUUserAgentEndpoint(cfg windowsQEMUConfig) string {
	if cfg.UserAgentHostAddress == "" || cfg.UserAgentHostPort == 0 {
		return ""
	}
	return net.JoinHostPort(cfg.UserAgentHostAddress, strconv.Itoa(cfg.UserAgentHostPort))
}

func windowsQEMUVNCArg(cfg windowsQEMUConfig) string {
	host := cfg.VNCHost
	if host == "" {
		host = "127.0.0.1"
	}
	return fmt.Sprintf("%s:%d", host, cfg.VNCPort-5900)
}

func windowsQEMUVNCEndpoint(cfg windowsQEMUConfig) string {
	if cfg.VNCPort == 0 {
		return ""
	}
	host := cfg.VNCHost
	if host == "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(cfg.VNCPort))
}

func windowsQEMUVNCURL(cfg windowsQEMUConfig) string {
	endpoint := windowsQEMUVNCEndpoint(cfg)
	if endpoint == "" {
		return ""
	}
	return "vnc://" + endpoint
}

func windowsQEMUVNCHelp(cfg windowsQEMUConfig) string {
	url := windowsQEMUVNCURL(cfg)
	if url == "" {
		return "QEMU Cocoa window, or pass -vnc :5901 to expose a local VNC console."
	}
	if cfg.Headless {
		return "open " + url
	}
	return "opens automatically for headed runs; reopen with cove gui -vm <name> or open " + url
}

func writeWindowsQEMUCommand(path, qemuPath string, args []string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	fmt.Fprintln(w, "#!/bin/sh")
	fmt.Fprintln(w, "set -eu")
	fmt.Fprintf(w, "exec %s", shellQuote(qemuPath))
	for _, arg := range args {
		fmt.Fprintf(w, " %s", shellQuote(arg))
	}
	fmt.Fprintln(w)
	if err := w.Flush(); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}

const (
	windowsQEMUAgentDaemonTokenFile = "agent-daemon.token"
	windowsQEMUAgentUserTokenFile   = "agent-user.token"
	windowsQEMUAgentTokenMinLen     = 32
)

func windowsQEMUAgentDaemonTokenPath(vmDir string) string {
	if vmDir == "" {
		return ""
	}
	return filepath.Join(vmDir, "qemu", windowsQEMUAgentDaemonTokenFile)
}

func windowsQEMUAgentUserTokenPath(vmDir string) string {
	if vmDir == "" {
		return ""
	}
	return filepath.Join(vmDir, "qemu", windowsQEMUAgentUserTokenFile)
}

func ensureWindowsQEMUAgentTokens(vmDir string) (daemonToken, userToken string, err error) {
	if vmDir == "" {
		return "", "", fmt.Errorf("vm dir is empty")
	}
	qemuDir := filepath.Join(vmDir, "qemu")
	if err := os.MkdirAll(qemuDir, 0755); err != nil {
		return "", "", fmt.Errorf("create qemu dir: %w", err)
	}
	daemonToken, err = ensureWindowsQEMUAgentTokenFile(windowsQEMUAgentDaemonTokenPath(vmDir))
	if err != nil {
		return "", "", fmt.Errorf("daemon token: %w", err)
	}
	userToken, err = ensureWindowsQEMUAgentTokenFile(windowsQEMUAgentUserTokenPath(vmDir))
	if err != nil {
		return "", "", fmt.Errorf("user token: %w", err)
	}
	if daemonToken == userToken {
		return "", "", fmt.Errorf("daemon and user agent tokens must be distinct")
	}
	return daemonToken, userToken, nil
}

func readWindowsQEMUAgentDaemonToken(vmDir string) (string, error) {
	if vmDir == "" {
		return "", os.ErrNotExist
	}
	if tok, err := readWindowsQEMUAgentTokenFile(wintransport.AgentTokenPath(vmDir, wintransport.AgentRoleDaemon)); err == nil || !os.IsNotExist(err) {
		return tok, err
	}
	return readWindowsQEMUAgentTokenFile(windowsQEMUAgentDaemonTokenPath(vmDir))
}

func readWindowsQEMUAgentUserToken(vmDir string) (string, error) {
	if vmDir == "" {
		return "", os.ErrNotExist
	}
	if tok, err := readWindowsQEMUAgentTokenFile(wintransport.AgentTokenPath(vmDir, wintransport.AgentRoleUser)); err == nil || !os.IsNotExist(err) {
		return tok, err
	}
	return readWindowsQEMUAgentTokenFile(windowsQEMUAgentUserTokenPath(vmDir))
}

func ensureWindowsQEMUAgentTokenFile(path string) (string, error) {
	token, err := readWindowsQEMUAgentTokenFile(path)
	if err == nil {
		return token, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	token = hex.EncodeToString(raw[:])
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agent-token-*")
	if err != nil {
		return "", fmt.Errorf("create temp token file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		tmp.Close()
		return "", fmt.Errorf("chmod temp token file: %w", err)
	}
	if _, err := tmp.WriteString(token + "\n"); err != nil {
		tmp.Close()
		return "", fmt.Errorf("write temp token file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("close temp token file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return "", fmt.Errorf("install token file: %w", err)
	}
	cleanup = false
	return token, nil
}

func readWindowsQEMUAgentTokenFile(path string) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if len(token) < windowsQEMUAgentTokenMinLen {
		return "", fmt.Errorf("invalid agent token in %s: must be at least %d characters", path, windowsQEMUAgentTokenMinLen)
	}
	for i := 0; i < len(token); i++ {
		if token[i] <= 0x20 || token[i] >= 0x7f {
			return "", fmt.Errorf("invalid agent token in %s: contains whitespace or non-ASCII characters", path)
		}
	}
	return token, nil
}
