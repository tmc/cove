package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/tmc/cove/internal/winqa"
)

type config struct {
	artifactsDir      string
	repoRoot          string
	coveBin           string
	sourceDisk        string
	installMedia      string
	gopShim           string
	priorReleaseBin   string
	priorToolsDir     string
	candidateToolsDir string
	guestTestResults  string
	scenarios         string
	installCycles     int
	bootCycles        int
	bootVMDir         string
	bootVMDisposable  bool
	bootTimeout       time.Duration
	shutdownTimeout   time.Duration
	freshEFIPerCycle  bool
	soakDuration      time.Duration
	soakVMDir         string
	minFreeGB         uint64
	allowHostSleep    bool
	keepDisposable    bool
	dryRun            bool
}

var allScenarios = []string{
	"build-gates",
	"no-checkout-smoke",
	"native-guest-tests",
	"clean-install",
	"cold-boot",
	"reconnect",
	"credential-rotation",
	"clone-isolation",
	"file-transfer",
	"release-upgrade",
	"windows-update",
	"host-sleep-wake",
	"sustained-desktop",
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "windows-qa: %v\n", err)
		os.Exit(1)
	}
}

func parseFlags(args []string) (config, error) {
	var cfg config
	fs := flag.NewFlagSet("windows-qa", flag.ContinueOnError)
	fs.StringVar(&cfg.artifactsDir, "artifacts-dir", "/tmp/cove-winqa", "base directory for session logs, screenshots, and reports")
	fs.StringVar(&cfg.repoRoot, "repo-root", ".", "cove repository root for build/test gates")
	fs.StringVar(&cfg.coveBin, "cove-bin", "", "path to prebuilt signed cove binary (built into temp dir if omitted)")
	fs.StringVar(&cfg.sourceDisk, "source-disk", "", "offline installed Windows VZ source disk (never booted directly; APFS-cloned only)")
	fs.StringVar(&cfg.installMedia, "install-media", "", "Microsoft Windows 11 ARM64 ESD or ISO path for clean-install")
	fs.StringVar(&cfg.gopShim, "gop-shim", "", "path to INSTALLED.EFI GOP shim for clean-install")
	fs.StringVar(&cfg.priorReleaseBin, "prior-release-bin", "", "baseline release cove binary for release-upgrade scenario")
	fs.StringVar(&cfg.priorToolsDir, "prior-tools-dir", "", "baseline guest tools directory containing manifest.json for release-upgrade")
	fs.StringVar(&cfg.candidateToolsDir, "candidate-tools-dir", "", "candidate guest tools directory containing manifest.json for release-upgrade")
	fs.StringVar(&cfg.guestTestResults, "guest-test-results", "", "path to guest-tests.json from run-guest-tests.ps1 to evaluate native_windows_guest_tests")
	fs.StringVar(&cfg.scenarios, "scenarios", "gates-only", "comma-separated scenarios, 'gates-only', or 'all'")
	fs.IntVar(&cfg.installCycles, "install-cycles", 1, "number of clean disk applications (desktop verification is separate)")
	fs.StringVar(&cfg.bootVMDir, "boot-vm-dir", "", "stopped, provisioned disposable VM with running pinned vz-display")
	fs.BoolVar(&cfg.bootVMDisposable, "boot-vm-disposable", false, "confirm -boot-vm-dir points to a disposable clone; cycles modify its disk and EFI store")
	fs.IntVar(&cfg.bootCycles, "boot-cycles", 3, "number of cold boot/shutdown cycles to run (full gate: 100)")
	fs.DurationVar(&cfg.bootTimeout, "boot-timeout", 2*time.Minute, "timeout waiting for connected display frame per cold-boot cycle")
	fs.DurationVar(&cfg.shutdownTimeout, "shutdown-timeout", 45*time.Second, "graceful ACPI request-stop timeout before failing cycle and forcing stop")
	fs.BoolVar(&cfg.freshEFIPerCycle, "fresh-efi-per-cycle", false, "delete efi.nvram before each cold-boot cycle instead of testing existing-EFI restarts")
	fs.StringVar(&cfg.soakVMDir, "soak-vm-dir", "", "running disposable VM with pinned vz-display; moves pointer and writes one probe in the guest transfer directory")
	fs.DurationVar(&cfg.soakDuration, "soak-duration", 0, "duration for sustained-desktop soak (full gate: 24h)")
	fs.Uint64Var(&cfg.minFreeGB, "min-free-gb", 10, "minimum free disk space in GiB before creating disposable clones")
	fs.BoolVar(&cfg.allowHostSleep, "allow-host-sleep", false, "allow host-sleep-wake scenario to invoke pmset sleep")
	fs.BoolVar(&cfg.keepDisposable, "keep-disposable", false, "retain disposable clone directories after session cleanup")
	fs.BoolVar(&cfg.dryRun, "dry-run", false, "emit baseline report and host preflight without running scenarios")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if err := cfg.validatePreparedBoot(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func resolveScenarios(spec string) ([]string, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" || spec == "gates-only" {
		return []string{"build-gates", "no-checkout-smoke", "native-guest-tests"}, nil
	}
	if spec == "all" {
		return append([]string(nil), allScenarios...), nil
	}
	valid := make(map[string]bool, len(allScenarios))
	for _, s := range allScenarios {
		valid[s] = true
	}
	var out []string
	seen := make(map[string]bool)
	for _, raw := range strings.Split(spec, ",") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if !valid[name] {
			return nil, fmt.Errorf("unknown scenario %q (valid: %s)", name, strings.Join(allScenarios, ", "))
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no scenarios selected")
	}
	return out, nil
}

func run(args []string) error {
	cfg, err := parseFlags(args)
	if err != nil {
		return err
	}
	selected, err := resolveScenarios(cfg.scenarios)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	host := collectHostInfo(ctx, cfg.repoRoot, cfg.artifactsDir)
	sess, err := winqa.NewSession(cfg.artifactsDir, host)
	if err != nil {
		return err
	}
	if !cfg.keepDisposable {
		defer func() {
			if cerr := sess.Cleanup(); cerr != nil {
				fmt.Fprintf(os.Stderr, "windows-qa: cleanup warning: %v\n", cerr)
			}
		}()
	}

	report := winqa.NewBaselineReport(sess.ID, host)
	evaluateHostSIPGate(&report, host)

	if !cfg.dryRun {
		runner := &harnessRunner{
			cfg:    cfg,
			sess:   sess,
			report: &report,
		}
		for _, name := range selected {
			if ctx.Err() != nil {
				break
			}
			runner.runScenario(ctx, name)
		}
	}

	report.GeneratedAt = time.Now().UTC()
	if err := sess.SaveReport(report); err != nil {
		return err
	}
	s := winqa.Summarize(report)
	fmt.Printf("session:   %s\n", sess.ID)
	fmt.Printf("artifacts: %s\n", sess.ArtifactDir)
	fmt.Printf("summary:   %d PASS, %d FAIL, %d BLOCKED, %d NOT_RUN\n", s.Pass, s.Fail, s.Blocked, s.NotRun)
	fmt.Printf("report:    %s\n", filepath.Join(sess.ArtifactDir, "report.md"))
	if s.Fail > 0 {
		return fmt.Errorf("%d qualification gate(s) failed", s.Fail)
	}
	return nil
}

func collectHostInfo(ctx context.Context, repoRoot, probeDir string) winqa.HostInfo {
	info := winqa.HostInfo{
		OS:   runtime.GOOS,
		Arch: runtime.GOARCH,
	}
	if runtime.GOOS == "darwin" {
		info.MacOSVersion = cmdOutputTrim(ctx, "sw_vers", "-productVersion")
		info.MacOSBuild = cmdOutputTrim(ctx, "sw_vers", "-buildVersion")
		info.Hardware = cmdOutputTrim(ctx, "sysctl", "-n", "machdep.cpu.brand_string")
		if info.Hardware == "" {
			info.Hardware = cmdOutputTrim(ctx, "sysctl", "-n", "hw.model")
		}
		info.SIPStatus = firstLine(cmdOutputTrim(ctx, "csrutil", "status"))
	}
	if repoRoot != "" {
		cmd := exec.CommandContext(ctx, "git", "-C", repoRoot, "rev-parse", "--short=12", "HEAD")
		if out, err := cmd.Output(); err == nil {
			info.GitCommit = strings.TrimSpace(string(out))
		}
	}
	if avail, err := winqa.CheckFreeSpace(probeDir, 0); err == nil {
		info.FreeBytes = avail
	}
	return info
}

func evaluateHostSIPGate(report *winqa.Report, host winqa.HostInfo) {
	sip := strings.ToLower(host.SIPStatus)
	switch {
	case strings.Contains(sip, "custom configuration") || strings.Contains(sip, "disabled"):
		report.SetGate(winqa.GateResult{
			ID:       winqa.GateStockSIPMultiGen,
			Status:   winqa.GateBlocked,
			Measured: host.SIPStatus,
			Detail:   "host has non-stock SIP; requires >= 2 stock-SIP Apple Silicon Mac generations with notarized Developer ID build",
		})
	case strings.Contains(sip, "enabled"):
		report.SetGate(winqa.GateResult{
			ID:       winqa.GateStockSIPMultiGen,
			Status:   winqa.GateBlocked,
			Measured: host.SIPStatus,
			Detail:   "single stock-SIP host observed; multi-generation matrix + notarized Developer ID release verification still required",
		})
	default:
		report.SetGate(winqa.GateResult{
			ID:     winqa.GateStockSIPMultiGen,
			Status: winqa.GateBlocked,
			Detail: "SIP status unavailable; requires >= 2 stock-SIP Apple Silicon Mac generations",
		})
	}
}

func cmdOutputTrim(ctx context.Context, name string, args ...string) string {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil && len(out) == 0 {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return strings.TrimSpace(s)
}
