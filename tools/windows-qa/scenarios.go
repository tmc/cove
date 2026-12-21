package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmc/cove/internal/winqa"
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
			"go", "test", "-race", "./agentsandbox", "./internal/...", "./cmd/cove-screen", "./cmd/cove-windows-tools", "./cmd/vz-agent", "./cmd/cove-audio")
		testArtifacts = append(testArtifacts, raceLog1)
		raceLog2, err2 := r.execLogged(ctx, "go-test-race-cove", r.cfg.repoRoot, nil,
			"go", "test", "-race", "./cmd/cove", "-run", "Test(VZDisplay|VZLaunch|WindowsMachineIdentifier|CloneVMWindows|Screenshot|Headless|GUI|Windows)")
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
		"go", "build", "./cmd/vz-agent", "./cmd/cove-screen", "./cmd/cove-audio", "./internal/winclipboard")
	winArtifacts = append(winArtifacts, wBuildLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsARM64Compile, Status: winqa.GateFail, Detail: fmt.Sprintf("windows/arm64 build failed: %v", err), Artifacts: winArtifacts})
		return
	}
	wVetLog, err := r.execLogged(ctx, "win-arm64-vet", r.cfg.repoRoot, winEnv,
		"go", "vet", "./cmd/vz-agent", "./cmd/cove-screen", "./cmd/cove-audio", "./internal/winclipboard")
	winArtifacts = append(winArtifacts, wVetLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsARM64Compile, Status: winqa.GateFail, Detail: fmt.Sprintf("windows/arm64 vet failed: %v", err), Artifacts: winArtifacts})
		return
	}
	wTestLog, err := r.execLogged(ctx, "win-arm64-test-compile", r.cfg.repoRoot, winEnv,
		"go", "test", "-c", "-o", winTestOut+string(os.PathSeparator), "./cmd/vz-agent", "./cmd/cove-screen", "./cmd/cove-audio")
	winArtifacts = append(winArtifacts, wTestLog)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateWindowsARM64Compile, Status: winqa.GateFail, Detail: fmt.Sprintf("windows/arm64 test compile failed: %v", err), Artifacts: winArtifacts})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:        winqa.GateWindowsARM64Compile,
		Status:    winqa.GatePass,
		Measured:  "vz-agent, cove-screen, cove-audio, winclipboard",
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
	testDir := filepath.Join(r.sess.ArtifactDir, "win-arm64-tests")
	if _, err := os.Stat(filepath.Join(testDir, "vz-agent.test.exe")); err != nil {
		winEnv := append(os.Environ(), "GOOS=windows", "GOARCH=arm64", "CGO_ENABLED=0")
		_ = os.MkdirAll(testDir, 0700)
		if _, err := r.execLogged(ctx, "win-arm64-test-compile", r.cfg.repoRoot, winEnv,
			"go", "test", "-c", "-o", testDir+string(os.PathSeparator), "./cmd/vz-agent", "./cmd/cove-screen", "./cmd/cove-audio"); err != nil {
			r.report.SetGate(winqa.GateResult{ID: winqa.GateNativeWindowsTests, Status: winqa.GateFail, Detail: fmt.Sprintf("compile guest test binaries: %v", err)})
			return
		}
	}
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateNativeWindowsTests,
		Status:   winqa.GateBlocked,
		Measured: "compiled vz-agent.test.exe, cove-screen.test.exe, cove-audio.test.exe",
		Detail:   "test binaries compiled; execute tools/windows-qa/run-guest-tests.ps1 inside a disposable Windows 11 ARM64 VM to record native pass results",
	})
}

func (r *harnessRunner) runCleanInstall(ctx context.Context) {
	spec := gateSpecByID(winqa.GateCleanInstall10x)
	if r.cfg.installMedia == "" || r.cfg.gopShim == "" {
		r.report.SetGate(winqa.GateResult{
			ID:     winqa.GateCleanInstall10x,
			Status: winqa.GateBlocked,
			Detail: "supply -install-media and -gop-shim to execute disposable clean installs (requires >= 30 GiB free)",
		})
		return
	}
	minFree := winqa.DefaultMinFreeInstallBytes
	if _, err := winqa.CheckFreeSpace(r.sess.ArtifactDir, minFree); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCleanInstall10x, Status: winqa.GateBlocked, Detail: err.Error()})
		return
	}
	binPath, err := r.ensureSignedCove(ctx)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCleanInstall10x, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	cycles := max(1, r.cfg.installCycles)
	passed := 0
	for c := 1; c <= cycles; c++ {
		vmDir := filepath.Join(r.sess.ArtifactDir, fmt.Sprintf("install-cycle-%02d", c))
		r.sess.TrackDisposablePath(vmDir)
		if err := os.MkdirAll(vmDir, 0700); err != nil {
			r.report.SetGate(winqa.EvaluateCountGate(spec, passed, c, 10, err.Error()))
			return
		}
		env := append(os.Environ(), "COVE_WINDOWS_GOP_SHIM="+r.cfg.gopShim)
		start := time.Now()
		_, err := r.execLogged(ctx, fmt.Sprintf("clean-install-%02d", c), r.cfg.repoRoot, env,
			binPath, "install", "-windows", "-windows-backend", "vz", "-headless",
			"-vm-dir", vmDir, "-iso", r.cfg.installMedia, "-disk-format", "asif", "-cpu", "4", "-memory", "8", "-network", "nat")
		_ = r.sess.RecordTiming(winqa.TimingSample{
			Scenario:   "clean-install",
			Phase:      "install",
			Cycle:      c,
			DurationMS: time.Since(start).Milliseconds(),
			OK:         err == nil,
		})
		if err != nil {
			r.report.SetGate(winqa.EvaluateCountGate(spec, passed, c, 10, fmt.Sprintf("cycle %d failed: %v", c, err)))
			return
		}
		passed++
	}
	r.report.SetGate(winqa.EvaluateCountGate(spec, passed, cycles, 10, ""))
}

func (r *harnessRunner) runColdBoot(ctx context.Context) {
	countSpec := gateSpecByID(winqa.GateColdBootShutdown100x)
	p95Spec := gateSpecByID(winqa.GateUsableDesktopP95)
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateColdBootShutdown100x, Status: winqa.GateBlocked, Detail: "supply -source-disk (offline installed image) to run disposable APFS cold boot cycles"})
		r.report.SetGate(winqa.GateResult{ID: winqa.GateUsableDesktopP95, Status: winqa.GateBlocked, Detail: "requires cold-boot samples"})
		return
	}
	binPath, err := r.ensureSignedCove(ctx)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateColdBootShutdown100x, Status: winqa.GateFail, Detail: err.Error()})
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

	cycles := max(1, r.cfg.bootCycles)
	passed := 0
	var bootMS []int64
	for c := 1; c <= cycles; c++ {
		durMS, err := r.runSingleBootCycle(ctx, binPath, vmDir, c)
		_ = r.sess.RecordTiming(winqa.TimingSample{
			Scenario:   "cold-boot",
			Phase:      "usable-desktop",
			Cycle:      c,
			DurationMS: durMS,
			OK:         err == nil,
		})
		if err != nil {
			r.report.SetGate(winqa.EvaluateCountGate(countSpec, passed, c, 100, fmt.Sprintf("cycle %d failed: %v", c, err)))
			r.report.SetGate(winqa.EvaluateLatencyGate(p95Spec, bootMS, 45000, true, "incomplete due to boot failure"))
			return
		}
		passed++
		bootMS = append(bootMS, durMS)
	}
	r.report.SetGate(winqa.EvaluateCountGate(countSpec, passed, cycles, 100, ""))
	r.report.SetGate(winqa.EvaluateLatencyGate(p95Spec, bootMS, 45000, true, ""))
}

func (r *harnessRunner) runSingleBootCycle(ctx context.Context, binPath, vmDir string, cycle int) (int64, error) {
	port, err := r.sess.AllocatePort()
	if err != nil {
		return 0, err
	}
	token, err := winqa.GenerateToken(16)
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(filepath.Join(vmDir, "token"), []byte(token+"\n"), 0600); err != nil {
		return 0, err
	}
	listenAddr := fmt.Sprintf("127.0.0.1:%d", port)
	viewerCmd := exec.CommandContext(ctx, binPath, "vz-display", "-vm-dir", vmDir, "-listen", listenAddr, "-token", token)
	viewerLog, err := os.Create(filepath.Join(r.sess.LogsDir, fmt.Sprintf("cold-boot-%03d-viewer.log", cycle)))
	if err != nil {
		return 0, err
	}
	defer viewerLog.Close()
	viewerCmd.Stdout = viewerLog
	viewerCmd.Stderr = viewerLog
	if err := viewerCmd.Start(); err != nil {
		return 0, fmt.Errorf("start vz-display: %w", err)
	}
	r.sess.TrackPID(viewerCmd.Process.Pid)
	defer func() {
		_ = viewerCmd.Process.Signal(os.Interrupt)
		_ = viewerCmd.Wait()
	}()

	vmCmd := exec.CommandContext(ctx, binPath, "run", "-windows", "-windows-backend", "vz", "-headless",
		"-vm-dir", vmDir, "-cpu", "4", "-memory", "8", "-network", "nat", "-display", "1920x1080", "-clipboard=false")
	vmLog, err := os.Create(filepath.Join(r.sess.LogsDir, fmt.Sprintf("cold-boot-%03d-vm.log", cycle)))
	if err != nil {
		return 0, err
	}
	defer vmLog.Close()
	vmCmd.Stdout = vmLog
	vmCmd.Stderr = vmLog

	start := time.Now()
	if err := vmCmd.Start(); err != nil {
		return 0, fmt.Errorf("start vm: %w", err)
	}
	r.sess.TrackPID(vmCmd.Process.Pid)
	defer func() {
		_ = exec.CommandContext(ctx, binPath, "ctl", "-socket", filepath.Join(vmDir, "control.sock"), "request-stop").Run()
		done := make(chan error, 1)
		go func() { done <- vmCmd.Wait() }()
		select {
		case <-done:
		case <-time.After(30 * time.Second):
			_ = exec.CommandContext(ctx, binPath, "ctl", "-socket", filepath.Join(vmDir, "control.sock"), "stop").Run()
			<-done
		}
	}()

	statusURL := fmt.Sprintf("http://%s/status", listenAddr)
	if err := waitForConnectedFrame(ctx, statusURL, 2*time.Minute); err != nil {
		return time.Since(start).Milliseconds(), err
	}
	dur := time.Since(start).Milliseconds()

	screenPath := filepath.Join(r.sess.ScreensDir, fmt.Sprintf("cold-boot-%03d.png", cycle))
	_ = exec.CommandContext(ctx, binPath, "ctl", "-socket", filepath.Join(vmDir, "control.sock"), "screenshot", "-o", screenPath).Run()
	return dur, nil
}

func waitForConnectedFrame(ctx context.Context, statusURL string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		resp, err := client.Get(statusURL)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			var st struct {
				State  string `json:"state"`
				Frames int64  `json:"frames"`
			}
			if json.Unmarshal(body, &st) == nil && st.State == "connected" && st.Frames > 0 {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timed out after %s waiting for connected frame at %s", timeout, statusURL)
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
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCredentialRotation, Status: winqa.GateBlocked, Detail: "supply -source-disk to test credential rotation and stale-token rejection"})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:     winqa.GateCredentialRotation,
		Status: winqa.GateBlocked,
		Detail: "live credential rotation probe awaits integrated auth/rotation CLI from worker 3 in Phase 2",
	})
}

func (r *harnessRunner) runCloneIsolation(ctx context.Context) {
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateBlocked, Detail: "supply -source-disk to run dual APFS clone isolation check"})
		return
	}
	cloneA := filepath.Join(r.sess.ArtifactDir, "clone-a", "windows-disk.img")
	cloneB := filepath.Join(r.sess.ArtifactDir, "clone-b", "windows-disk.img")
	r.sess.TrackDisposablePath(filepath.Dir(cloneA))
	r.sess.TrackDisposablePath(filepath.Dir(cloneB))

	snapA, err := winqa.CloneAPFS(ctx, r.cfg.sourceDisk, cloneA, r.cfg.minFreeGB<<30)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateBlocked, Detail: err.Error()})
		return
	}
	_, err = winqa.CloneAPFS(ctx, r.cfg.sourceDisk, cloneB, r.cfg.minFreeGB<<30)
	if err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateBlocked, Detail: err.Error()})
		return
	}
	stA, errA := winqa.SnapshotFile(cloneA)
	stB, errB := winqa.SnapshotFile(cloneB)
	if errA != nil || errB != nil || stA.Inode == stB.Inode {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: "clones did not receive distinct inodes"})
		return
	}
	if err := winqa.VerifyUnchanged(snapA); err != nil {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateCloneIsolation, Status: winqa.GateFail, Detail: err.Error()})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateCloneIsolation,
		Status:   winqa.GateBlocked,
		Measured: fmt.Sprintf("distinct APFS inodes %d and %d; source unchanged", stA.Inode, stB.Inode),
		Detail:   "APFS disk isolation verified; simultaneous dual-VM boot + rotated endpoint check runs in Phase 2",
	})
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
	if r.cfg.priorReleaseBin == "" || r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateBlocked, Detail: "supply -prior-release-bin and -source-disk to run release upgrade and rollback test"})
		return
	}
	r.report.SetGate(winqa.GateResult{ID: winqa.GateReleaseUpgrade, Status: winqa.GateBlocked, Detail: "awaits versioned guest tools ISO and manifest from worker 2 in Phase 2"})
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

func (r *harnessRunner) runSustainedDesktop(ctx context.Context) {
	if r.cfg.soakDuration <= 0 {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateSoak24h, Status: winqa.GateNotRun, Detail: "pass -soak-duration 24h to execute sustained desktop soak"})
		return
	}
	if r.cfg.sourceDisk == "" {
		r.report.SetGate(winqa.GateResult{ID: winqa.GateSoak24h, Status: winqa.GateBlocked, Detail: "supply -source-disk to execute sustained desktop soak"})
		return
	}
	r.report.SetGate(winqa.GateResult{
		ID:       winqa.GateSoak24h,
		Status:   winqa.GateBlocked,
		Measured: fmt.Sprintf("requested soak=%s (required 24h)", r.cfg.soakDuration),
		Detail:   "sustained desktop soak runs in Phase 2 / dedicated soak host",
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
