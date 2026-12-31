package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/winqa"
	"github.com/tmc/cove/internal/wintransport"
	"golang.org/x/sys/unix"
)

var (
	windowsARM64BuildPackages = []string{
		"./cmd/vz-agent",
		"./cmd/cove-screen",
		"./cmd/cove-audio",
		"./internal/winclipboard",
		"./internal/wintransport",
	}
	requiredGuestTestSuites = []string{
		"vz-agent",
		"cove-screen",
		"cove-audio",
		"wintransport",
	}
)

type harnessRunner struct {
	cfg     config
	sess    *winqa.Session
	report  *winqa.Report
	coveBin string
}

func (r *harnessRunner) runScenario(ctx context.Context, name string) {
	switch name {
	case "build-gates":
		r.runBuildGates(ctx)
	case "no-checkout-smoke":
		r.runNoCheckoutSmoke(ctx)
	case "native-guest-tests":
		r.runNativeGuestTests(ctx)
	case "clean-install":
		r.runCleanInstall(ctx)
	case "cold-boot":
		r.runColdBoot(ctx)
	case "reconnect":
		r.runReconnect(ctx)
	case "credential-rotation":
		r.runCredentialRotation(ctx)
	case "clone-isolation":
		r.runCloneIsolation(ctx)
	case "file-transfer":
		r.runFileTransfer(ctx)
	case "release-upgrade":
		r.runReleaseUpgrade(ctx)
	case "windows-update":
		r.runWindowsUpdate(ctx)
	case "host-sleep-wake":
		r.runHostSleepWake(ctx)
	case "sustained-desktop":
		r.runSustainedDesktop(ctx)
	}
}

func (r *harnessRunner) execLogged(ctx context.Context, logName, dir string, env []string, name string, args ...string) (string, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, name, args...)
	if dir != "" {
		cmd.Dir = dir
	}
	if len(env) > 0 {
		cmd.Env = env
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	logPath := filepath.Join(r.sess.LogsDir, logName+".log")
	_ = os.WriteFile(logPath, buf.Bytes(), 0600)
	_ = r.sess.RecordTiming(winqa.TimingSample{
		Scenario:   "exec",
		Phase:      logName,
		DurationMS: time.Since(start).Milliseconds(),
		OK:         err == nil,
	})
	return logPath, err
}

func (r *harnessRunner) ensureSignedCove(ctx context.Context) (string, error) {
	if r.coveBin != "" {
		return r.coveBin, nil
	}
	if r.cfg.coveBin != "" {
		abs, err := filepath.Abs(r.cfg.coveBin)
		if err != nil {
			return "", err
		}
		r.coveBin = abs
		return abs, nil
	}
	binDir := filepath.Join(r.sess.ArtifactDir, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return "", err
	}
	binPath := filepath.Join(binDir, "cove")
	if _, err := r.execLogged(ctx, "host-build-cove", r.cfg.repoRoot, nil, "go", "build", "-o", binPath, "./cmd/cove"); err != nil {
		return "", fmt.Errorf("build cove: %w", err)
	}
	entitlements := filepath.Join(r.cfg.repoRoot, "cmd", "cove", "vz.entitlements")
	if _, err := r.execLogged(ctx, "host-codesign-cove", r.cfg.repoRoot, nil, "codesign", "-s", "-", "-f", "--entitlements", entitlements, binPath); err != nil {
		return "", fmt.Errorf("codesign cove: %w", err)
	}
	logPath, err := r.execLogged(ctx, "host-codesign-verify", r.cfg.repoRoot, nil, "codesign", "-dv", "--entitlements", "-", binPath)
	if err != nil {
		return "", fmt.Errorf("verify codesign: %w", err)
	}
	raw, _ := os.ReadFile(logPath)
	if !strings.Contains(string(raw), "com.apple.security.virtualization") {
		return "", fmt.Errorf("signed binary missing com.apple.security.virtualization entitlement")
	}
	r.coveBin = binPath
	return binPath, nil
}

func (r *harnessRunner) runBuildGates(ctx context.Context) {
	var buildArtifacts []string
	buildLog, err := r.execLogged(ctx, "go-build-all", r.cfg.repoRoot, nil, "go", "build", "./...")
	buildArtifacts = append(buildArtifacts, buildLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateBuildAndVet, Status: winqa.GateFail, Detail: fmt.Sprintf("go build ./... failed: %v", err), Artifacts: buildArtifacts})
		return
	}
	vetLog, err := r.execLogged(ctx, "go-vet-all", r.cfg.repoRoot, nil, "go", "vet", "./...")
	buildArtifacts = append(buildArtifacts, vetLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateBuildAndVet, Status: winqa.GateFail, Detail: fmt.Sprintf("go vet ./... failed: %v", err), Artifacts: buildArtifacts})
		return
	}
	binPath, err := r.ensureSignedCove(ctx)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateBuildAndVet, Status: winqa.GateFail, Detail: err.Error(), Artifacts: buildArtifacts})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:        winqa.GateBuildAndVet,
		Status:    winqa.GatePass,
		Measured:  filepath.Base(binPath) + " signed with com.apple.security.virtualization",
		Detail:    "go build ./..., go vet ./..., and codesign verification passed",
		Artifacts: buildArtifacts,
	})

	var testArtifacts []string
	unitLog, err := r.execLogged(ctx, "go-test-all", r.cfg.repoRoot, nil, "go", "test", "./...", "-count=1", "-timeout=300s")
	testArtifacts = append(testArtifacts, unitLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateUnitAndRace, Status: winqa.GateFail, Detail: fmt.Sprintf("go test ./... failed: %v", err), Artifacts: testArtifacts})
	} else {
		raceLog1, err1 := r.execLogged(ctx, "go-test-race-pkgs", r.cfg.repoRoot, nil,
			"go", "test", "-race", "./agentsandbox", "./internal/...", "./cmd/cove-screen", "./cmd/cove-windows-tools", "./cmd/vz-agent", "./cmd/cove-audio", "./tools/windows-qa")
		testArtifacts = append(testArtifacts, raceLog1)
		raceLog2, err2 := r.execLogged(ctx, "go-test-race-cove", r.cfg.repoRoot, nil,
			"go", "test", "-race", "./cmd/cove", "-run", "Test(VZDisplay|VZLaunch|Windows|CloneVMWindows|Screenshot|Headless|GUI)")
		testArtifacts = append(testArtifacts, raceLog2)
		if err1 != nil || err2 != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateUnitAndRace, Status: winqa.GateFail, Detail: fmt.Sprintf("race tests failed: pkgs=%v cove=%v", err1, err2), Artifacts: testArtifacts})
		} else {
			r.report.SetGate(winqa.GateResult{
				ID:        winqa.GateUnitAndRace,
				Status:    winqa.GatePass,
				Measured:  "go test ./... + targeted -race suites",
				Detail:    "all unit and targeted race tests passed",
				Artifacts: testArtifacts,
			})
		}
	}

	winEnv := append(os.Environ(), "GOOS=windows", "GOARCH=arm64", "CGO_ENABLED=0")
	winTestOut := filepath.Join(r.sess.ArtifactDir, "win-arm64-tests")
	_ = os.MkdirAll(winTestOut, 0700)
	var winArtifacts []string
	wBuildLog, err := r.execLogged(ctx, "win-arm64-build", r.cfg.repoRoot, winEnv,
		"go", append([]string{"build"}, windowsARM64BuildPackages...)...)
	winArtifacts = append(winArtifacts, wBuildLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsARM64Compile, Status: winqa.GateFail, Detail: fmt.Sprintf("windows/arm64 build failed: %v", err), Artifacts: winArtifacts})
		return
	}
	wVetLog, err := r.execLogged(ctx, "win-arm64-vet", r.cfg.repoRoot, winEnv,
		"go", append([]string{"vet"}, windowsARM64BuildPackages...)...)
	winArtifacts = append(winArtifacts, wVetLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsARM64Compile, Status: winqa.GateFail, Detail: fmt.Sprintf("windows/arm64 vet failed: %v", err), Artifacts: winArtifacts})
		return
	}
	wTestLog, err := r.execLogged(ctx, "win-arm64-test-compile", r.cfg.repoRoot, winEnv,
		"go", append([]string{"test", "-c", "-o", winTestOut + string(os.PathSeparator)}, windowsARM64BuildPackages...)...)
	winArtifacts = append(winArtifacts, wTestLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsARM64Compile, Status: winqa.GateFail, Detail: fmt.Sprintf("windows/arm64 test compile failed: %v", err), Artifacts: winArtifacts})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:        winqa.GateWindowsARM64Compile,
		Status:    winqa.GatePass,
		Measured:  "vz-agent, cove-screen, cove-audio, winclipboard, wintransport",
		Detail:    "GOOS=windows GOARCH=arm64 CGO_ENABLED=0 build, vet, and test -c passed",
		Artifacts: winArtifacts,
	})
}

func (r *harnessRunner) runNoCheckoutSmoke(ctx context.Context) {
	binPath, err := r.ensureSignedCove(ctx)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateNoSourceCheckout, Status: winqa.GateBlocked, Detail: fmt.Sprintf("no signed cove binary: %v", err)})
		return
	}
	isolatedDir := filepath.Join(r.sess.ArtifactDir, "no-checkout-workdir")
	if err := os.MkdirAll(isolatedDir, 0700); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateNoSourceCheckout, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	cleanEnv := []string{
		"HOME=" + os.Getenv("HOME"),
		"PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		"TMPDIR=" + isolatedDir,
	}
	logPath, err := r.execLogged(ctx, "no-checkout-doctor", isolatedDir, cleanEnv, binPath, "doctor", "windows-vz", "-json")
	if err != nil {
		r.report.SetGate(winqa.GateResult{
			ID:        winqa.GateNoSourceCheckout,
			Status:    winqa.GateFail,
			Detail:    fmt.Sprintf("doctor windows-vz failed outside checkout without Go on PATH: %v", err),
			Artifacts: []string{logPath},
		})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:        winqa.GateNoSourceCheckout,
		Status:    winqa.GateBlocked,
		Measured:  "doctor windows-vz succeeded outside checkout with PATH=/usr/bin:/bin:/usr/sbin:/sbin",
		Detail:    "smoke check passed; full gate requires end-to-end install+boot on a clean Mac with no dev toolchain",
		Artifacts: []string{logPath},
	})
}

func (r *harnessRunner) runNativeGuestTests(ctx context.Context) {
	spec := gateSpecByID(winqa.GateNativeWindowsTests)
	if r.cfg.guestTestResults != "" {
		summary, err := winqa.ReadGuestTestSummary(r.cfg.guestTestResults)
		if err != nil {
			r.report.SetGate(winqa.GateResult{
				ID:        winqa.GateNativeWindowsTests,
				Status:    winqa.GateFail,
				Detail:    err.Error(),
				Artifacts: []string{r.cfg.guestTestResults},
			})
			return
		}
		res := winqa.EvaluateGuestTestSummary(spec, summary, requiredGuestTestSuites)
		res.Artifacts = []string{r.cfg.guestTestResults}
		r.report.SetGate(res)
		return
	}

	testDir := filepath.Join(r.sess.ArtifactDir, "win-arm64-tests")
	missingCompiled := false
	for _, suite := range requiredGuestTestSuites {
		if _, err := os.Stat(filepath.Join(testDir, suite+".test.exe")); err != nil {
			missingCompiled = true
			break
		}
	}
	if missingCompiled {
		winEnv := append(os.Environ(), "GOOS=windows", "GOARCH=arm64", "CGO_ENABLED=0")
		_ = os.MkdirAll(testDir, 0700)
		if _, err := r.execLogged(ctx, "win-arm64-test-compile", r.cfg.repoRoot, winEnv,
			"go", append([]string{"test", "-c", "-o", testDir + string(os.PathSeparator)}, windowsARM64BuildPackages...)...); err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateNativeWindowsTests, Status: winqa.GateFail, Detail: fmt.Sprintf("compile guest test binaries: %v", err)})
			return
		}
	}
	for _, suite := range requiredGuestTestSuites {
		bin := filepath.Join(testDir, suite+".test.exe")
		if _, err := os.Stat(bin); err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateNativeWindowsTests, Status: winqa.GateFail, Detail: fmt.Sprintf("missing compiled guest test binary %s", filepath.Base(bin))})
			return
		}
	}
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateNativeWindowsTests,
		Status:   winqa.GateBlocked,
		Measured: "compiled vz-agent.test.exe, cove-screen.test.exe, cove-audio.test.exe, wintransport.test.exe",
		Detail:   "test binaries compiled; run tools/windows-qa/run-guest-tests.ps1 inside a disposable Windows 11 ARM64 VM and pass -guest-test-results guest-tests.json",
	})
}

func (r *harnessRunner) runCleanInstall(ctx context.Context) {
	if r.cfg.installMedia == "" || r.cfg.gopShim == "" {
		r.report.SetGate(installDiskResult(0, "supply -install-media and -gop-shim to execute disposable clean installs (requires >= 40 GiB free)"))
		return
	}
	cycles := max(1, r.cfg.installCycles)
	for c := 1; c <= cycles; c++ {
		if _, err := winqa.CheckFreeSpace(r.sess.ArtifactDir, winqa.DefaultMinFreeInstallBytes); err != nil {
			r.report.SetGate(installDiskResult(c-1, err.Error()))
			return
		}
		if err := r.installCycle(ctx, c); err != nil {
			res := installDiskResult(c-1, fmt.Sprintf("cycle %d failed: %v", c, err))
			res.Status = winqa.GateFail
			r.report.SetGate(res)
			return
		}
	}
	r.report.SetGate(installDiskResult(cycles, "usable desktop after first boot still requires separate verification"))
}

func installDiskResult(count int, detail string) winqa.GateResult {
	return winqa.GateResult{
		ID:       winqa.GateCleanInstall10x,
		Status:   winqa.GateBlocked,
		Measured: fmt.Sprintf("%d disk applications, no desktops verified", count),
		Detail:   detail,
	}
}

func (r *harnessRunner) installCycle(ctx context.Context, cycle int) error {
	binPath, err := r.ensureSignedCove(ctx)
	if err != nil {
		return err
	}
	// Never register these paths for unconditional session cleanup. Keep
	// incomplete installs and any VM that might still be in use.
	dir := filepath.Join(r.sess.ArtifactDir, fmt.Sprintf("install-cycle-%02d", cycle))
	if err := os.Mkdir(dir, 0700); err != nil {
		return err
	}
	owner, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	env := append(os.Environ(), "COVE_WINDOWS_GOP_SHIM="+r.cfg.gopShim)
	start := time.Now()
	_, err = r.execLogged(ctx, fmt.Sprintf("clean-install-%02d", cycle), "", env,
		binPath, "install", "-windows", "-windows-backend", "vz", "-headless",
		"-vm-dir", dir, "-iso", r.cfg.installMedia, "-disk-format", "asif", "-cpu", "4", "-memory", "8", "-network", "nat")
	if err == nil {
		err = finishInstall(ctx, dir, owner, r.cfg.keepDisposable)
	}
	timingErr := r.sess.RecordTiming(winqa.TimingSample{
		Scenario:   "clean-install",
		Phase:      "disk_applied",
		Cycle:      cycle,
		DurationMS: time.Since(start).Milliseconds(),
		OK:         err == nil,
	})
	return errors.Join(err, timingErr)
}

func finishInstall(ctx context.Context, dir string, owner os.FileInfo, keep bool) error {
	current, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !current.IsDir() || !os.SameFile(owner, current) {
		return errors.New("installer VM directory changed")
	}
	st, err := winsetup.LoadSetupState(dir)
	if err != nil {
		return err
	}
	if st.Backend != "vz" || !st.PhaseCompleted(winsetup.PhaseDiskApplied) {
		return errors.New("Windows VZ installer did not complete disk_applied")
	}
	// Only the desktop installer checks WinPE's APPLIED.TAG and saves its log.
	for _, name := range []string{"windows-install.log", "windows-disk.img"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return fmt.Errorf("missing installation evidence in %s", name)
		}
	}
	if err := winqa.CheckFileOffline(ctx, dir); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dir, "run.lock"), os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("lock installed VM: %w", err)
	}
	if keep {
		return nil
	}
	current, err = os.Lstat(dir)
	if err != nil || !os.SameFile(owner, current) {
		return errors.New("installer VM directory changed before cleanup")
	}
	return os.RemoveAll(dir)
}

func (r *harnessRunner) runColdBoot(ctx context.Context) {
	if r.cfg.sourceDisk == "" && r.cfg.bootVMDir == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateColdBootShutdown100x, Status: winqa.GateBlocked, Detail: "supply -source-disk or a disposable -boot-vm-dir for cold boot cycles"})
		r.report.SetGate(winqa.GateResult{ID: winqa.GateUsableDesktopP95, Status: winqa.GateBlocked, Detail: "requires cold-boot samples"})
		return
	}
	binPath, err := r.ensureSignedCove(ctx)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateColdBootShutdown100x, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	if r.cfg.bootVMDir != "" {
		desktop, err := r.preparedBoot()
		if err != nil {
			for _, id := range []winqa.GateID{winqa.GateColdBootShutdown100x, winqa.GateUsableDesktopP95} {
				r.report.SetGate(winqa.GateResult{ID: id, Status: winqa.GateBlocked, Detail: err.Error()})
			}
			return
		}
		r.runBootCycles(ctx, binPath, r.cfg.bootVMDir, desktop.cycle)
		return
	}
	vmDir := filepath.Join(r.sess.ArtifactDir, "cold-boot-vm")
	r.sess.TrackDisposablePath(vmDir)
	cloneDisk := filepath.Join(vmDir, "windows-disk.img")
	snap, err := winqa.CloneAPFS(ctx, r.cfg.sourceDisk, cloneDisk, r.cfg.minFreeGB<<30)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateColdBootShutdown100x, Status: winqa.GateBlocked, Detail: err.Error()})
		return
	}
	defer func() {
		if verr := winqa.VerifyUnchanged(snap); verr != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: verr.Error()})
		}
	}()

	r.runBootCycles(ctx, binPath, vmDir, r.runSingleBootCycle)
}

func (r *harnessRunner) runBootCycles(ctx context.Context, binPath, vmDir string, runCycle func(context.Context, string, string, int) (int64, string, []string, error)) {
	countSpec := gateSpecByID(winqa.GateColdBootShutdown100x)
	p95Spec := gateSpecByID(winqa.GateUsableDesktopP95)
	cycles := max(1, r.cfg.bootCycles)
	passed := 0
	var bootMS []int64
	var mintedSecrets []string
	for c := 1; c <= cycles; c++ {
		durMS, detail, secrets, err := runCycle(ctx, binPath, vmDir, c)
		mintedSecrets = append(mintedSecrets, secrets...)
		timingErr := r.sess.RecordTiming(winqa.TimingSample{
			Scenario:   "cold-boot",
			Phase:      "usable-desktop",
			Cycle:      c,
			DurationMS: durMS,
			OK:         err == nil,
			Detail:     detail,
		})
		if err == nil {
			err = timingErr
		}
		if err != nil {
			r.report.SetGate(winqa.EvaluateCountGate(countSpec, passed, c, 100, fmt.Sprintf("cycle %d failed: %v", c, err)))
			r.report.SetGate(winqa.EvaluateLatencyGateMinSamples(p95Spec, bootMS, 45000, 100, true, "incomplete due to boot/shutdown failure"))
			return
		}
		passed++
		bootMS = append(bootMS, durMS)
	}
	if err := checkLogsForSecrets(r.sess.LogsDir, mintedSecrets); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateColdBootShutdown100x, Status: winqa.GateFail, Detail: err.Error()})
		r.report.SetGate(winqa.EvaluateLatencyGateMinSamples(p95Spec, bootMS, 45000, 100, true, err.Error()))
		return
	}
	r.report.SetGate(winqa.EvaluateCountGate(countSpec, passed, cycles, 100, ""))
	r.report.SetGate(winqa.EvaluateLatencyGateMinSamples(p95Spec, bootMS, 45000, 100, true, ""))
}

func (r *harnessRunner) runSingleBootCycle(ctx context.Context, binPath, vmDir string, cycle int) (int64, string, []string, error) {
	if r.cfg.freshEFIPerCycle && cycle > 1 {
		_ = os.Remove(filepath.Join(vmDir, "efi.nvram"))
		_ = os.Remove(filepath.Join(vmDir, "efi.nvram.disk"))
	}
	beforeEFI, err := winqa.SnapshotEFI(vmDir)
	if err != nil {
		return 0, "", nil, fmt.Errorf("snapshot efi before cycle %d: %w", cycle, err)
	}
	efiMode, err := validateEFIBeforeCycle(cycle, r.cfg.freshEFIPerCycle, beforeEFI)
	if err != nil {
		return 0, "efi=missing", nil, err
	}

	port, err := r.sess.AllocatePort()
	if err != nil {
		return 0, "", nil, err
	}
	guestListenAddr := fmt.Sprintf("192.168.64.1:%d", port)
	guestListenURL := fmt.Sprintf("https://%s", guestListenAddr)
	ep, _, _, err := wintransport.EnsureDisplayEndpoint(vmDir, guestListenURL)
	if err != nil {
		return 0, "", nil, fmt.Errorf("ensure tls display endpoint: %w", err)
	}
	secrets := []string{ep.Token}
	statusClient, err := ep.NewHTTPClient(nil)
	if err != nil {
		return 0, "", secrets, fmt.Errorf("build pinned tls status client: %w", err)
	}
	statusClient.Timeout = 2 * time.Second

	viewerCmd := exec.CommandContext(ctx, binPath, "vz-display", "-vm-dir", vmDir, "-listen", guestListenAddr)
	viewerLog, err := os.Create(filepath.Join(r.sess.LogsDir, fmt.Sprintf("cold-boot-%03d-viewer.log", cycle)))
	if err != nil {
		return 0, "", secrets, err
	}
	defer viewerLog.Close()
	viewerCmd.Stdout = viewerLog
	viewerCmd.Stderr = viewerLog
	if err := viewerCmd.Start(); err != nil {
		return 0, "", secrets, fmt.Errorf("start vz-display: %w", err)
	}
	viewerPID := viewerCmd.Process.Pid
	r.sess.TrackPID(viewerPID)
	viewerDone := make(chan error, 1)
	go func() { viewerDone <- viewerCmd.Wait() }()
	defer func() {
		stopProcessBounded(viewerCmd.Process, viewerDone, 5*time.Second)
		r.sess.UntrackPID(viewerPID)
	}()

	vmCmd := exec.CommandContext(ctx, binPath, "run", "-windows", "-windows-backend", "vz", "-headless",
		"-vm-dir", vmDir, "-cpu", "4", "-memory", "8", "-network", "nat", "-display", "1920x1080", "-clipboard=false")
	vmLog, err := os.Create(filepath.Join(r.sess.LogsDir, fmt.Sprintf("cold-boot-%03d-vm.log", cycle)))
	if err != nil {
		return 0, "", secrets, err
	}
	defer vmLog.Close()
	vmCmd.Stdout = vmLog
	vmCmd.Stderr = vmLog

	start := time.Now()
	if err := vmCmd.Start(); err != nil {
		return 0, "", secrets, fmt.Errorf("start vm: %w", err)
	}
	vmPID := vmCmd.Process.Pid
	r.sess.TrackPID(vmPID)
	vmDone := make(chan error, 1)
	go func() { vmDone <- vmCmd.Wait() }()
	vmExited := false
	defer func() {
		if !vmExited {
			_, _ = stopVMGracefully(newCtlActionFunc(binPath, vmDir), vmCmd.Process.Kill, vmDone, 10*time.Second)
		}
		r.sess.UntrackPID(vmPID)
	}()

	bootTimeout := r.cfg.bootTimeout
	if bootTimeout <= 0 {
		bootTimeout = 2 * time.Minute
	}
	shutdownTimeout := r.cfg.shutdownTimeout
	if shutdownTimeout <= 0 {
		shutdownTimeout = 45 * time.Second
	}

	statusURL := fmt.Sprintf("https://127.0.0.1:%d/status", port)
	frameErr, exitedEarly := waitForConnectedFrame(ctx, statusClient, statusURL, bootTimeout, vmDone, viewerDone)
	if exitedEarly {
		vmExited = true
	}
	dur := time.Since(start).Milliseconds()
	if frameErr != nil {
		return dur, fmt.Sprintf("efi=%s", efiMode), secrets, fmt.Errorf("efi=%s: %w", efiMode, frameErr)
	}

	screenPath := filepath.Join(r.sess.ScreensDir, fmt.Sprintf("cold-boot-%03d.png", cycle))
	shotCtx, shotCancel := context.WithTimeout(context.Background(), 10*time.Second)
	_ = exec.CommandContext(shotCtx, binPath, "ctl", "-socket", filepath.Join(vmDir, "control.sock"), "screenshot", "-o", screenPath).Run()
	shotCancel()

	stopStart := time.Now()
	graceful, stopErr := stopVMGracefully(newCtlActionFunc(binPath, vmDir), vmCmd.Process.Kill, vmDone, shutdownTimeout)
	vmExited = true
	_ = r.sess.RecordTiming(winqa.TimingSample{
		Scenario:   "cold-boot",
		Phase:      "request-stop",
		Cycle:      cycle,
		DurationMS: time.Since(stopStart).Milliseconds(),
		OK:         graceful && stopErr == nil,
		Detail:     fmt.Sprintf("efi=%s graceful=%v", efiMode, graceful),
	})
	if stopErr != nil {
		return dur, fmt.Sprintf("efi=%s graceful=%v", efiMode, graceful), secrets, stopErr
	}

	afterEFI, err := winqa.SnapshotEFI(vmDir)
	if err != nil {
		return dur, fmt.Sprintf("efi=%s", efiMode), secrets, fmt.Errorf("snapshot efi after cycle %d: %w", cycle, err)
	}
	if err := validateEFIAfterCycle(cycle, beforeEFI, afterEFI); err != nil {
		return dur, fmt.Sprintf("efi=%s archived=%d", efiMode, afterEFI.ArchivedCount), secrets, err
	}

	return dur, fmt.Sprintf("efi=%s nvram=%dB graceful=true", efiMode, afterEFI.Size), secrets, nil
}

func validateEFIBeforeCycle(cycle int, freshPerCycle bool, before winqa.EFISnapshot) (string, error) {
	efiMode := "fresh"
	if before.Exists {
		efiMode = "existing"
	}
	if cycle > 1 && !freshPerCycle {
		if !before.Exists || before.Size <= 0 {
			return "", fmt.Errorf("existing-EFI restart on cycle %d expected non-empty efi.nvram (exists=%v size=%d)", cycle, before.Exists, before.Size)
		}
	}
	return efiMode, nil
}

func validateEFIAfterCycle(cycle int, before, after winqa.EFISnapshot) error {
	if !after.Exists || after.Size <= 0 {
		return fmt.Errorf("efi.nvram missing or empty after cycle %d (exists=%v size=%d)", cycle, after.Exists, after.Size)
	}
	if after.ArchivedCount > before.ArchivedCount {
		return fmt.Errorf("efi.nvram was archived during cycle %d (%d -> %d)", cycle, before.ArchivedCount, after.ArchivedCount)
	}
	return nil
}

type ctlActionFunc func(ctx context.Context, action string) error

func newCtlActionFunc(binPath, vmDir string) ctlActionFunc {
	sock := filepath.Join(vmDir, "control.sock")
	return func(ctx context.Context, action string) error {
		out, err := exec.CommandContext(ctx, binPath, "ctl", "-socket", sock, action).CombinedOutput()
		if err != nil {
			return fmt.Errorf("ctl %s: %w (%s)", action, err, strings.TrimSpace(string(out)))
		}
		return nil
	}
}

// Allow the 20s ctl request-stop RPC plus process startup. The guest
// shutdown wait starts after the server acknowledges the request.
const stopRequestBudget = 25 * time.Second

func stopVMGracefully(runCtl ctlActionFunc, killProc func() error, vmDone <-chan error, timeout time.Duration) (bool, error) {
	return stopVMGracefullyWithGrace(runCtl, killProc, vmDone, timeout, 15*time.Second)
}

func stopVMGracefullyWithGrace(runCtl ctlActionFunc, killProc func() error, vmDone <-chan error, timeout, forceGrace time.Duration) (bool, error) {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	if forceGrace <= 0 {
		forceGrace = 15 * time.Second
	}
	reqCtx, reqCancel := context.WithTimeout(context.Background(), stopRequestBudget)
	reqErr := runCtl(reqCtx, "request-stop")
	reqCancel()

	if reqErr != nil {
		select {
		case waitErr := <-vmDone:
			if waitErr != nil {
				return false, fmt.Errorf("request-stop failed (%v) and vm exited with error: %w", reqErr, waitErr)
			}
			return true, nil
		default:
		}
		forceStopVM(runCtl, killProc, vmDone, forceGrace)
		return false, fmt.Errorf("graceful request-stop failed: %w (forced stop executed)", reqErr)
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case waitErr := <-vmDone:
		if waitErr != nil {
			return false, fmt.Errorf("vm exited with error after request-stop: %w", waitErr)
		}
		return true, nil
	case <-timer.C:
		forceStopVM(runCtl, killProc, vmDone, forceGrace)
		return false, fmt.Errorf("graceful request-stop timed out after %s (forced stop required)", timeout)
	}
}

func forceStopVM(runCtl ctlActionFunc, killProc func() error, vmDone <-chan error, grace time.Duration) {
	stopCtx, stopCancel := context.WithTimeout(context.Background(), grace)
	_ = runCtl(stopCtx, "stop")
	stopCancel()

	select {
	case <-vmDone:
		return
	case <-time.After(grace):
	}
	if killProc != nil {
		_ = killProc()
	}
	select {
	case <-vmDone:
	case <-time.After(min(5*time.Second, grace)):
	}
}

func stopProcessBounded(proc *os.Process, done <-chan error, grace time.Duration) {
	if proc == nil {
		return
	}
	select {
	case <-done:
		return
	default:
	}
	_ = proc.Signal(os.Interrupt)
	select {
	case <-done:
		return
	case <-time.After(grace):
	}
	_ = proc.Kill()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func waitForConnectedFrame(ctx context.Context, client *http.Client, statusURL string, timeout time.Duration, vmDone <-chan error, viewerDone <-chan error) (error, bool) {
	deadline := time.Now().Add(timeout)
	if client == nil {
		client = &http.Client{Timeout: 2 * time.Second}
	}
	for {
		select {
		case err := <-vmDone:
			return fmt.Errorf("vm exited before connected frame: %v", err), true
		case err := <-viewerDone:
			return fmt.Errorf("vz-display exited before connected frame: %v", err), false
		case <-ctx.Done():
			return ctx.Err(), false
		default:
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("timed out after %s waiting for connected frame at %s", timeout, statusURL), false
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
		if err != nil {
			return fmt.Errorf("build status request: %w", err), false
		}
		resp, err := client.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var st struct {
					State  string `json:"state"`
					Frames int64  `json:"frames"`
				}
				if json.Unmarshal(body, &st) == nil && st.State == "connected" && st.Frames > 0 {
					return nil, false
				}
			}
		}
		sleep := min(500*time.Millisecond, time.Until(deadline))
		if sleep <= 0 {
			continue
		}
		t := time.NewTimer(sleep)
		select {
		case err := <-vmDone:
			t.Stop()
			return fmt.Errorf("vm exited before connected frame: %v", err), true
		case err := <-viewerDone:
			t.Stop()
			return fmt.Errorf("vz-display exited before connected frame: %v", err), false
		case <-ctx.Done():
			t.Stop()
			return ctx.Err(), false
		case <-t.C:
		}
	}
}

func (r *harnessRunner) runReconnect(ctx context.Context) {
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateReconnect5s, Status: winqa.GateBlocked, Detail: "supply -source-disk to measure live viewer/agent reconnect latency (< 5s)"})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:     winqa.GateReconnect5s,
		Status: winqa.GateBlocked,
		Detail: "live reconnect probe awaits integrated transport contract from workers 3-5 in Phase 2",
	})
}

func (r *harnessRunner) runCredentialRotation(ctx context.Context) {
	rotDir := filepath.Join(r.sess.ArtifactDir, "credential-rotation-vm")
	r.sess.TrackDisposablePath(rotDir)
	if err := os.MkdirAll(rotDir, 0700); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCredentialRotation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}

	var srcSnap *winqa.DiskSnapshot
	if r.cfg.sourceDisk != "" {
		cloneDisk := filepath.Join(rotDir, "windows-disk.img")
		snap, err := winqa.CloneAPFS(ctx, r.cfg.sourceDisk, cloneDisk, r.cfg.minFreeGB<<30)
		if err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateCredentialRotation, Status: winqa.GateBlocked, Detail: err.Error()})
			return
		}
		srcSnap = &snap
	}

	measured, secrets, err := verifyCredentialRotation(ctx, rotDir)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCredentialRotation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	if srcSnap != nil {
		if err := winqa.VerifyUnchanged(*srcSnap); err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateCredentialRotation, Status: winqa.GateFail, Detail: err.Error()})
			return
		}
	}
	if err := checkLogsForSecrets(r.sess.LogsDir, secrets); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCredentialRotation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateCredentialRotation,
		Status:   winqa.GateBlocked,
		Measured: measured,
		Detail:   "host TLS 1.3 + Bearer credential rotation and stale-credential rejection verified; live in-guest C:\\Cove\\ENDPOINT.JSON and vz-agent rotation still required for full Beta PASS",
	})
}

func (r *harnessRunner) runCloneIsolation(ctx context.Context) {
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateBlocked, Detail: "supply -source-disk to run dual APFS clone isolation check"})
		return
	}
	cloneDirA := filepath.Join(r.sess.ArtifactDir, "clone-a")
	cloneDirB := filepath.Join(r.sess.ArtifactDir, "clone-b")
	cloneA := filepath.Join(cloneDirA, "windows-disk.img")
	cloneB := filepath.Join(cloneDirB, "windows-disk.img")
	r.sess.TrackDisposablePath(cloneDirA)
	r.sess.TrackDisposablePath(cloneDirB)

	snapA, err := winqa.CloneAPFS(ctx, r.cfg.sourceDisk, cloneA, r.cfg.minFreeGB<<30)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateBlocked, Detail: err.Error()})
		return
	}
	if _, err := winqa.CloneAPFS(ctx, r.cfg.sourceDisk, cloneB, r.cfg.minFreeGB<<30); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateBlocked, Detail: err.Error()})
		return
	}
	stA, errA := winqa.SnapshotFile(cloneA)
	stB, errB := winqa.SnapshotFile(cloneB)
	if errA != nil || errB != nil || stA.Inode == stB.Inode || stA.Inode == snapA.Inode || stB.Inode == snapA.Inode {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: "clones did not receive distinct inodes isolated from source"})
		return
	}

	measured, secrets, err := verifyDualCloneTLSIsolation(ctx, cloneDirA, cloneDirB, filepath.Base(r.cfg.sourceDisk))
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	if err := winqa.VerifyUnchanged(snapA); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	if err := checkLogsForSecrets(r.sess.LogsDir, secrets); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateCloneIsolation,
		Status:   winqa.GateBlocked,
		Measured: fmt.Sprintf("inodes %d/%d distinct, source unchanged, %s", stA.Inode, stB.Inode, measured),
		Detail:   "APFS disk and pinned TLS ENDPOINT.JSON/agent isolation verified; simultaneous dual-VM live boot with rotated guest endpoints still required for full Beta PASS",
	})
}

func startPinnedBearerServer(certPEM, keyPEM []byte, token string) (string, func(), error) {
	tlsCfg, err := wintransport.ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		return "", nil, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"state":"connected","frames":1}`)
	})
	srv := &http.Server{
		Handler:           wintransport.RequireBearerAuth(token, mux),
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 5 * time.Second,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	go func() {
		_ = srv.Serve(tls.NewListener(ln, tlsCfg))
	}()
	return "https://" + ln.Addr().String(), func() {
		_ = srv.Close()
		_ = ln.Close()
	}, nil
}

func probeStatus(ctx context.Context, client *http.Client, baseURL string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/status", nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}

func verifyCredentialRotation(ctx context.Context, vmDir string) (string, []string, error) {
	ep1, cert1, key1, err := wintransport.EnsureDisplayEndpoint(vmDir, "https://127.0.0.1:49191")
	if err != nil {
		return "", nil, fmt.Errorf("mint gen1 display endpoint: %w", err)
	}
	ag1, err := wintransport.EnsureAgentCredentials(vmDir)
	if err != nil {
		return "", nil, fmt.Errorf("mint gen1 agent credentials: %w", err)
	}
	secrets := []string{ep1.Token, ag1.Daemon.Token, ag1.User.Token}

	urlWithToken := ep1
	urlWithToken.URL = ep1.URL + "?token=" + ep1.Token
	if err := urlWithToken.Validate(); err == nil {
		return "", secrets, errors.New("endpoint validation accepted query-embedded token")
	}

	srvURL1, close1, err := startPinnedBearerServer(cert1, key1, ep1.Token)
	if err != nil {
		return "", secrets, fmt.Errorf("start gen1 tls server: %w", err)
	}
	ep1Live := ep1
	ep1Live.URL = srvURL1
	client1, err := ep1Live.NewHTTPClient(nil)
	if err != nil {
		close1()
		return "", secrets, err
	}
	code, err := probeStatus(ctx, client1, srvURL1)
	if err != nil || code != http.StatusOK {
		close1()
		return "", secrets, fmt.Errorf("gen1 valid client failed: code=%d err=%v", code, err)
	}
	unauthedTLS, err := wintransport.ClientTLSConfig(ep1.CertSHA256)
	if err != nil {
		close1()
		return "", secrets, err
	}
	unauthedClient := &http.Client{Transport: &http.Transport{TLSClientConfig: unauthedTLS}, Timeout: 2 * time.Second}
	if code, err := probeStatus(ctx, unauthedClient, srvURL1); err != nil || code != http.StatusUnauthorized {
		close1()
		return "", secrets, fmt.Errorf("unauthenticated request got code=%d err=%v, want 401", code, err)
	}
	close1()

	ep2, cert2, key2, err := wintransport.RotateDisplayEndpoint(vmDir, "https://127.0.0.1:49192")
	if err != nil {
		return "", secrets, fmt.Errorf("rotate display endpoint: %w", err)
	}
	ag2, err := wintransport.RotateAgentCredentials(vmDir)
	if err != nil {
		return "", secrets, fmt.Errorf("rotate agent credentials: %w", err)
	}
	secrets = append(secrets, ep2.Token, ag2.Daemon.Token, ag2.User.Token)

	if ep2.Generation != ep1.Generation+1 {
		return "", secrets, fmt.Errorf("rotated generation = %d, want %d", ep2.Generation, ep1.Generation+1)
	}
	if ep2.Token == ep1.Token || ep2.CertSHA256 == ep1.CertSHA256 {
		return "", secrets, errors.New("rotated display endpoint reused prior token or cert pin")
	}
	if ag2.Daemon.Token == ag1.Daemon.Token || ag2.Daemon.CertSHA256 == ag1.Daemon.CertSHA256 ||
		ag2.User.Token == ag1.User.Token || ag2.User.CertSHA256 == ag1.User.CertSHA256 ||
		ag2.Daemon.Token == ag2.User.Token || ag2.Daemon.CertSHA256 == ag2.User.CertSHA256 {
		return "", secrets, errors.New("rotated agent credentials reused prior secret or collapsed roles")
	}

	srvURL2, close2, err := startPinnedBearerServer(cert2, key2, ep2.Token)
	if err != nil {
		return "", secrets, fmt.Errorf("start gen2 tls server: %w", err)
	}
	defer close2()

	if _, err := probeStatus(ctx, client1, srvURL2); err == nil {
		return "", secrets, errors.New("stale gen1 TLS pin was unexpectedly accepted by rotated gen2 server")
	}
	staleTokenCfg := ep2
	staleTokenCfg.URL = srvURL2
	staleTokenCfg.Token = ep1.Token
	staleTokenClient, err := staleTokenCfg.NewHTTPClient(nil)
	if err != nil {
		return "", secrets, err
	}
	if code, err := probeStatus(ctx, staleTokenClient, srvURL2); err != nil || code != http.StatusUnauthorized {
		return "", secrets, fmt.Errorf("stale gen1 bearer token against gen2 server got code=%d err=%v, want 401", code, err)
	}

	ep2Live := ep2
	ep2Live.URL = srvURL2
	client2, err := ep2Live.NewHTTPClient(nil)
	if err != nil {
		return "", secrets, err
	}
	if code, err := probeStatus(ctx, client2, srvURL2); err != nil || code != http.StatusOK {
		return "", secrets, fmt.Errorf("rotated gen2 client failed: code=%d err=%v", code, err)
	}

	marker := wintransport.RotationRequired{
		ParentVM:         "source",
		ParentDisplayPin: ep1.CertSHA256,
		ParentDaemonPin:  ag1.Daemon.CertSHA256,
		Reason:           "qa rotation lifecycle verification",
	}
	if err := wintransport.WriteRotationRequired(vmDir, marker); err != nil {
		return "", secrets, fmt.Errorf("write rotation-required marker: %w", err)
	}
	readBack, err := wintransport.ReadRotationRequired(vmDir)
	if err != nil || readBack == nil || readBack.ParentDisplayPin != ep1.CertSHA256 {
		return "", secrets, fmt.Errorf("verify rotation-required marker failed: %v", err)
	}
	if err := wintransport.ClearRotationRequired(vmDir); err != nil {
		return "", secrets, fmt.Errorf("clear rotation-required marker: %w", err)
	}
	if cleared, err := wintransport.ReadRotationRequired(vmDir); err != nil || cleared != nil {
		return "", secrets, fmt.Errorf("rotation-required marker not cleared: %v", err)
	}

	return fmt.Sprintf("gen %d->%d rotated; stale pin & stale bearer rejected; gen2 accepted", ep1.Generation, ep2.Generation), secrets, nil
}

func verifyDualCloneTLSIsolation(ctx context.Context, cloneDirA, cloneDirB, parentName string) (string, []string, error) {
	epA, certA, keyA, err := wintransport.RotateDisplayEndpoint(cloneDirA, "https://127.0.0.1:49201")
	if err != nil {
		return "", nil, fmt.Errorf("clone-a display endpoint: %w", err)
	}
	epB, certB, keyB, err := wintransport.RotateDisplayEndpoint(cloneDirB, "https://127.0.0.1:49202")
	if err != nil {
		return "", nil, fmt.Errorf("clone-b display endpoint: %w", err)
	}
	agA, err := wintransport.RotateAgentCredentials(cloneDirA)
	if err != nil {
		return "", nil, fmt.Errorf("clone-a agent credentials: %w", err)
	}
	agB, err := wintransport.RotateAgentCredentials(cloneDirB)
	if err != nil {
		return "", nil, fmt.Errorf("clone-b agent credentials: %w", err)
	}
	secrets := []string{epA.Token, epB.Token, agA.Daemon.Token, agA.User.Token, agB.Daemon.Token, agB.User.Token}

	if epA.Token == epB.Token || epA.CertSHA256 == epB.CertSHA256 {
		return "", secrets, errors.New("clone-a and clone-b share display token or TLS pin")
	}
	if agA.Daemon.Token == agB.Daemon.Token || agA.Daemon.CertSHA256 == agB.Daemon.CertSHA256 ||
		agA.User.Token == agB.User.Token || agA.User.CertSHA256 == agB.User.CertSHA256 {
		return "", secrets, errors.New("clone-a and clone-b share agent credentials")
	}
	if err := wintransport.WriteRotationRequired(cloneDirA, wintransport.RotationRequired{ParentVM: parentName, Reason: "clone-a"}); err != nil {
		return "", secrets, err
	}
	if err := wintransport.WriteRotationRequired(cloneDirB, wintransport.RotationRequired{ParentVM: parentName, Reason: "clone-b"}); err != nil {
		return "", secrets, err
	}

	urlA, closeA, err := startPinnedBearerServer(certA, keyA, epA.Token)
	if err != nil {
		return "", secrets, fmt.Errorf("start clone-a tls server: %w", err)
	}
	defer closeA()
	urlB, closeB, err := startPinnedBearerServer(certB, keyB, epB.Token)
	if err != nil {
		return "", secrets, fmt.Errorf("start clone-b tls server: %w", err)
	}
	defer closeB()

	cfgA := epA
	cfgA.URL = urlA
	clientA, err := cfgA.NewHTTPClient(nil)
	if err != nil {
		return "", secrets, err
	}
	cfgB := epB
	cfgB.URL = urlB
	clientB, err := cfgB.NewHTTPClient(nil)
	if err != nil {
		return "", secrets, err
	}

	if code, err := probeStatus(ctx, clientA, urlA); err != nil || code != http.StatusOK {
		return "", secrets, fmt.Errorf("clone-a self probe failed: code=%d err=%v", code, err)
	}
	if code, err := probeStatus(ctx, clientB, urlB); err != nil || code != http.StatusOK {
		return "", secrets, fmt.Errorf("clone-b self probe failed: code=%d err=%v", code, err)
	}
	if _, err := probeStatus(ctx, clientA, urlB); err == nil {
		return "", secrets, errors.New("clone-a TLS pin unexpectedly accepted by clone-b")
	}
	if _, err := probeStatus(ctx, clientB, urlA); err == nil {
		return "", secrets, errors.New("clone-b TLS pin unexpectedly accepted by clone-a")
	}

	crossAtoB := epB
	crossAtoB.URL = urlB
	crossAtoB.Token = epA.Token
	crossClientAtoB, err := crossAtoB.NewHTTPClient(nil)
	if err != nil {
		return "", secrets, err
	}
	if code, err := probeStatus(ctx, crossClientAtoB, urlB); err != nil || code != http.StatusUnauthorized {
		return "", secrets, fmt.Errorf("clone-a token accepted by clone-b: code=%d err=%v, want 401", code, err)
	}

	crossBtoA := epA
	crossBtoA.URL = urlA
	crossBtoA.Token = epB.Token
	crossClientBtoA, err := crossBtoA.NewHTTPClient(nil)
	if err != nil {
		return "", secrets, err
	}
	if code, err := probeStatus(ctx, crossClientBtoA, urlA); err != nil || code != http.StatusUnauthorized {
		return "", secrets, fmt.Errorf("clone-b token accepted by clone-a: code=%d err=%v, want 401", code, err)
	}

	return "distinct TLS ENDPOINT.JSON + agent pins/tokens; cross-clone pin & bearer rejected", secrets, nil
}

func (r *harnessRunner) runFileTransfer(ctx context.Context) {
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateBytePerfectTransfer, Status: winqa.GateBlocked, Detail: "supply -source-disk to run byte-perfect file transfer and interruption recovery"})
		return
	}
	payload := make([]byte, 1<<20)
	for i := range payload {
		payload[i] = byte((i*31 + 17) & 0xff)
	}
	sum := sha256.Sum256(payload)
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateBytePerfectTransfer,
		Status:   winqa.GateBlocked,
		Measured: "1 MiB test fixture sha256=" + hex.EncodeToString(sum[:8]),
		Detail:   "live guest transfer roundtrip + interruption recovery runs in Phase 2 against integrated transport",
	})
}

func (r *harnessRunner) runReleaseUpgrade(ctx context.Context) {
	if r.cfg.priorReleaseBin == "" && r.cfg.priorToolsDir == "" && r.cfg.candidateToolsDir == "" {
		r.report.SetGate(winqa.GateResult{
			ID:     winqa.GateReleaseUpgrade,
			Status: winqa.GateBlocked,
			Detail: "supply -prior-release-bin and/or -prior-tools-dir/-candidate-tools-dir with -source-disk to verify release upgrade and rollback",
		})
		return
	}

	var verified []string
	var artifacts []string
	var priorVer, candVer string

	if r.cfg.priorToolsDir != "" {
		m, err := winsetup.VerifyManifestDir(r.cfg.priorToolsDir)
		if err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateFail, Detail: fmt.Sprintf("verify prior tools dir: %v", err)})
			return
		}
		priorVer = m.Version
		verified = append(verified, fmt.Sprintf("prior-tools=%s(%d artifacts)", m.Version, len(m.Artifacts)))
	}
	if r.cfg.candidateToolsDir != "" {
		m, err := winsetup.VerifyManifestDir(r.cfg.candidateToolsDir)
		if err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateFail, Detail: fmt.Sprintf("verify candidate tools dir: %v", err)})
			return
		}
		candVer = m.Version
		verified = append(verified, fmt.Sprintf("candidate-tools=%s(%d artifacts)", m.Version, len(m.Artifacts)))
	}
	if priorVer != "" && candVer != "" && priorVer == candVer {
		r.report.SetGate(winqa.GateResult{
			ID:     winqa.GateReleaseUpgrade,
			Status: winqa.GateFail,
			Detail: fmt.Sprintf("prior and candidate tools manifests share identical version %q", priorVer),
		})
		return
	}

	if r.cfg.priorReleaseBin != "" {
		priorAbs, err := filepath.Abs(r.cfg.priorReleaseBin)
		if err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateFail, Detail: err.Error()})
			return
		}
		if info, err := os.Stat(priorAbs); err != nil || info.IsDir() || info.Mode()&0111 == 0 {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateFail, Detail: fmt.Sprintf("prior release binary %q is missing or not executable", priorAbs)})
			return
		}
		logPath, err := r.execLogged(ctx, "prior-release-codesign-verify", r.cfg.repoRoot, nil, "codesign", "-dv", "--entitlements", "-", priorAbs)
		artifacts = append(artifacts, logPath)
		if err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateFail, Detail: fmt.Sprintf("prior release codesign verify failed: %v", err), Artifacts: artifacts})
			return
		}
		raw, _ := os.ReadFile(logPath)
		if !strings.Contains(string(raw), "com.apple.security.virtualization") {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateFail, Detail: "prior release binary missing com.apple.security.virtualization entitlement", Artifacts: artifacts})
			return
		}
		verified = append(verified, "prior-bin-entitled")
	}

	r.report.SetGate(winqa.GateResult{
		ID:        winqa.GateReleaseUpgrade,
		Status:    winqa.GateBlocked,
		Measured:  strings.Join(verified, "; "),
		Detail:    "host release/manifest verification passed; live guest install -> upgrade -> rollback -> hash verification on a disposable Windows VM still required for full Beta PASS",
		Artifacts: artifacts,
	})
}

func (r *harnessRunner) runWindowsUpdate(ctx context.Context) {
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsUpdateReboot, Status: winqa.GateBlocked, Detail: "supply -source-disk to exercise Windows Update reboot survival"})
		return
	}
	r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsUpdateReboot, Status: winqa.GateBlocked, Detail: "requires live Windows Update reboot cycle on disposable clone in Phase 2"})
}

func (r *harnessRunner) runHostSleepWake(ctx context.Context) {
	if !r.cfg.allowHostSleep {
		r.report.SetGate(winqa.GateResult{
			ID:     winqa.GateHostSleepWake,
			Status: winqa.GateBlocked,
			Detail: "host sleep disabled by default; rerun with -allow-host-sleep on a dedicated physical Mac with pmset schedule wake",
		})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:     winqa.GateHostSleepWake,
		Status: winqa.GateBlocked,
		Detail: "requires live running disposable VM + pmset wake schedule in Phase 2",
	})
}

func gateSpecByID(id winqa.GateID) winqa.GateSpec {
	for _, s := range winqa.StandardGates() {
		if s.ID == id {
			return s
		}
	}
	return winqa.GateSpec{ID: id}
}

func checkLogsForSecrets(logsDir string, secrets []string) error {
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return fmt.Errorf("read logs dir: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(logsDir, entry.Name()))
		if err != nil {
			continue
		}
		text := string(raw)
		for _, secret := range secrets {
			if secret != "" && strings.Contains(text, secret) {
				return fmt.Errorf("secret leaked in log %q", entry.Name())
			}
		}
	}
	return nil
}
