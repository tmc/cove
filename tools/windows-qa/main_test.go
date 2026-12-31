package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	winsetup "github.com/tmc/cove/internal/windows"
	"github.com/tmc/cove/internal/winqa"
	"github.com/tmc/cove/internal/wintransport"
)

func TestResolveScenarios(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantLen int
		wantErr bool
	}{
		{"default gates-only", "gates-only", 3, false},
		{"empty defaults to gates-only", "", 3, false},
		{"all scenarios", "all", len(allScenarios), false},
		{"explicit deduped", "cold-boot,reconnect,cold-boot", 2, false},
		{"unknown fails", "cold-boot,not-a-scenario", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveScenarios(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && len(got) != tt.wantLen {
				t.Fatalf("len = %d (%v), want %d", len(got), got, tt.wantLen)
			}
		})
	}
}

func TestDryRunEmitsArtifactsAndNeverPassesUntestedGates(t *testing.T) {
	artDir := t.TempDir()
	err := run([]string{"-artifacts-dir", artDir, "-dry-run"})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	entries, err := os.ReadDir(artDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 session dir in %s, got %d (err=%v)", artDir, len(entries), err)
	}
	sessDir := filepath.Join(artDir, entries[0].Name())
	md, err := os.ReadFile(filepath.Join(sessDir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "0 PASS") {
		t.Fatalf("dry-run must report 0 PASS:\n%s", md)
	}
}

func TestCheckLogsForSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "clean.log"), []byte("viewer listening on 127.0.0.1:49191\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLogsForSecrets(dir, []string{"deadbeef0123456789abcdef01234567"}); err != nil {
		t.Fatalf("unexpected secret hit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "leaked.log"), []byte("token=deadbeef0123456789abcdef01234567\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkLogsForSecrets(dir, []string{"deadbeef0123456789abcdef01234567"}); err == nil {
		t.Fatal("expected secret leak to be detected")
	}
}

func TestEvaluateHostSIPGate(t *testing.T) {
	tests := []struct {
		name   string
		sip    string
		status winqa.GateStatus
	}{
		{"custom sip blocked", "System Integrity Protection status: unknown (Custom Configuration).", winqa.GateBlocked},
		{"stock sip still blocked for multi-gen", "System Integrity Protection status: enabled.", winqa.GateBlocked},
		{"empty blocked", "", winqa.GateBlocked},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := winqa.NewBaselineReport("s", winqa.HostInfo{SIPStatus: tt.sip})
			evaluateHostSIPGate(&r, winqa.HostInfo{SIPStatus: tt.sip})
			for _, g := range r.Gates {
				if g.ID == winqa.GateStockSIPMultiGen {
					if g.Status != tt.status {
						t.Fatalf("status = %s, want %s", g.Status, tt.status)
					}
					return
				}
			}
			t.Fatal("missing stock_sip_multi_gen gate")
		})
	}
}

func TestWaitForConnectedFramePinnedTLS(t *testing.T) {
	dir := t.TempDir()
	ep, certPEM, keyPEM, err := wintransport.EnsureDisplayEndpoint(dir, "https://127.0.0.1:49191")
	if err != nil {
		t.Fatal(err)
	}
	srvURL, closeSrv, err := startPinnedBearerServer(certPEM, keyPEM, ep.Token)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSrv()
	statusURL := srvURL + "/status"

	t.Run("valid pinned tls and bearer succeeds", func(t *testing.T) {
		cfg := ep
		cfg.URL = srvURL
		client, err := cfg.NewHTTPClient(nil)
		if err != nil {
			t.Fatal(err)
		}
		err, early := waitForConnectedFrame(context.Background(), client, statusURL, 2*time.Second, nil, nil)
		if err != nil || early {
			t.Fatalf("waitForConnectedFrame = (%v, %v), want (nil, false)", err, early)
		}
	})

	t.Run("stale bearer token never passes", func(t *testing.T) {
		badTok, err := wintransport.GenerateToken()
		if err != nil {
			t.Fatal(err)
		}
		cfg := ep
		cfg.URL = srvURL
		cfg.Token = badTok
		client, err := cfg.NewHTTPClient(nil)
		if err != nil {
			t.Fatal(err)
		}
		err, early := waitForConnectedFrame(context.Background(), client, statusURL, 300*time.Millisecond, nil, nil)
		if err == nil || early {
			t.Fatalf("expected timeout error with wrong token, got (%v, %v)", err, early)
		}
	})

	t.Run("early vm exit returns immediately", func(t *testing.T) {
		vmDone := make(chan error, 1)
		vmDone <- errors.New("guest crashed")
		start := time.Now()
		err, early := waitForConnectedFrame(context.Background(), nil, statusURL, 5*time.Second, vmDone, nil)
		if err == nil || !early {
			t.Fatalf("expected early vm exit error, got (%v, %v)", err, early)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("early vm exit took too long: %s", time.Since(start))
		}
	})

	t.Run("early viewer exit returns immediately", func(t *testing.T) {
		viewerDone := make(chan error, 1)
		viewerDone <- errors.New("port conflict")
		start := time.Now()
		err, early := waitForConnectedFrame(context.Background(), nil, statusURL, 5*time.Second, nil, viewerDone)
		if err == nil || early {
			t.Fatalf("expected viewer exit error with vmExited=false, got (%v, %v)", err, early)
		}
		if time.Since(start) > time.Second {
			t.Fatalf("early viewer exit took too long: %s", time.Since(start))
		}
	})
}

func TestStopVMGracefully(t *testing.T) {
	t.Run("graceful exit succeeds", func(t *testing.T) {
		vmDone := make(chan error, 1)
		runCtl := func(ctx context.Context, action string) error {
			if action == "request-stop" {
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 20*time.Second {
					t.Fatalf("request deadline %v does not cover ctl timeout", deadline)
				}
				go func() {
					time.Sleep(10 * time.Millisecond)
					vmDone <- nil
				}()
			}
			return nil
		}
		graceful, err := stopVMGracefullyWithGrace(runCtl, nil, vmDone, 500*time.Millisecond, 100*time.Millisecond)
		if !graceful || err != nil {
			t.Fatalf("got (%v, %v), want (true, nil)", graceful, err)
		}
	})

	t.Run("nonzero vm exit fails", func(t *testing.T) {
		vmDone := make(chan error, 1)
		runCtl := func(_ context.Context, action string) error {
			if action == "request-stop" {
				vmDone <- errors.New("exit status 1")
			}
			return nil
		}
		graceful, err := stopVMGracefullyWithGrace(runCtl, nil, vmDone, 500*time.Millisecond, 100*time.Millisecond)
		if graceful || err == nil {
			t.Fatalf("got (%v, %v), want (false, error)", graceful, err)
		}
	})

	t.Run("timeout escalates to forced stop and fails", func(t *testing.T) {
		vmDone := make(chan error, 1)
		var forced atomic.Bool
		runCtl := func(_ context.Context, action string) error {
			if action == "stop" {
				forced.Store(true)
				vmDone <- nil
			}
			return nil
		}
		graceful, err := stopVMGracefullyWithGrace(runCtl, nil, vmDone, 40*time.Millisecond, 100*time.Millisecond)
		if graceful || err == nil || !forced.Load() {
			t.Fatalf("got (graceful=%v, err=%v, forced=%v), want (false, error, true)", graceful, err, forced.Load())
		}
	})

	t.Run("hung stop escalates to killProc without deadlock", func(t *testing.T) {
		vmDone := make(chan error, 1)
		var killed atomic.Bool
		runCtl := func(_ context.Context, action string) error {
			return nil
		}
		killProc := func() error {
			killed.Store(true)
			vmDone <- errors.New("signal: killed")
			return nil
		}
		graceful, err := stopVMGracefullyWithGrace(runCtl, killProc, vmDone, 30*time.Millisecond, 30*time.Millisecond)
		if graceful || err == nil || !killed.Load() {
			t.Fatalf("got (graceful=%v, err=%v, killed=%v), want (false, error, true)", graceful, err, killed.Load())
		}
	})

	t.Run("request-stop rpc failure forces stop", func(t *testing.T) {
		vmDone := make(chan error, 1)
		var forced atomic.Bool
		runCtl := func(_ context.Context, action string) error {
			if action == "request-stop" {
				return errors.New("connection refused")
			}
			if action == "stop" {
				forced.Store(true)
				vmDone <- nil
			}
			return nil
		}
		graceful, err := stopVMGracefullyWithGrace(runCtl, nil, vmDone, 200*time.Millisecond, 100*time.Millisecond)
		if graceful || err == nil || !forced.Load() {
			t.Fatalf("got (graceful=%v, err=%v, forced=%v), want (false, error, true)", graceful, err, forced.Load())
		}
	})
}

func TestCredentialRotationScenarioAndCloneIsolation(t *testing.T) {
	base := t.TempDir()
	srcDisk := filepath.Join(base, "offline-source.img")
	if err := os.WriteFile(srcDisk, []byte("offline-windows-image-fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	sess, err := winqa.NewSession(filepath.Join(base, "artifacts"), winqa.HostInfo{OS: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Cleanup()

	report := winqa.NewBaselineReport(sess.ID, winqa.HostInfo{OS: "darwin", Arch: "arm64"})
	r := &harnessRunner{
		cfg: config{
			sourceDisk: srcDisk,
			minFreeGB:  0,
		},
		sess:   sess,
		report: &report,
	}
	r.runCredentialRotation(context.Background())
	r.runCloneIsolation(context.Background())

	byID := make(map[winqa.GateID]winqa.GateResult)
	for _, g := range report.Gates {
		byID[g.ID] = g
	}
	rot := byID[winqa.GateCredentialRotation]
	if rot.Status != winqa.GateBlocked {
		t.Fatalf("credential_rotation status = %s (detail=%q), want BLOCKED (honest host-only verification)", rot.Status, rot.Detail)
	}
	if !strings.Contains(rot.Measured, "stale pin & stale bearer rejected") {
		t.Fatalf("unexpected credential_rotation measured: %q", rot.Measured)
	}
	iso := byID[winqa.GateCloneIsolation]
	if iso.Status != winqa.GateBlocked {
		t.Fatalf("clone_isolation status = %s (detail=%q), want BLOCKED (honest host-only verification)", iso.Status, iso.Detail)
	}
	if !strings.Contains(iso.Measured, "distinct TLS ENDPOINT.JSON") {
		t.Fatalf("unexpected clone_isolation measured: %q", iso.Measured)
	}
}

func TestRunNativeGuestTestsEvaluation(t *testing.T) {
	base := t.TempDir()
	writeSummary := func(name string, s winqa.GuestTestSummary) string {
		raw, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(base, name)
		if err := os.WriteFile(p, raw, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	allSuites := []winqa.GuestSuiteResult{
		{Suite: "vz-agent", Binary: "vz-agent.test.exe", Status: "PASS", ExitCode: 0},
		{Suite: "cove-screen", Binary: "cove-screen.test.exe", Status: "PASS", ExitCode: 0},
		{Suite: "cove-audio", Binary: "cove-audio.test.exe", Status: "PASS", ExitCode: 0},
		{Suite: "wintransport", Binary: "wintransport.test.exe", Status: "PASS", ExitCode: 0},
	}

	tests := []struct {
		name    string
		summary winqa.GuestTestSummary
		want    winqa.GateStatus
	}{
		{
			name: "all 4 required suites pass",
			summary: winqa.GuestTestSummary{
				OSVersion: "Microsoft Windows NT 10.0.26100.0",
				Arch:      "ARM64",
				Suites:    allSuites,
			},
			want: winqa.GatePass,
		},
		{
			name: "missing wintransport suite fails",
			summary: winqa.GuestTestSummary{
				OSVersion: "Microsoft Windows NT 10.0.26100.0",
				Arch:      "ARM64",
				Suites:    allSuites[:3],
			},
			want: winqa.GateFail,
		},
		{
			name: "failing suite fails",
			summary: winqa.GuestTestSummary{
				OSVersion: "Microsoft Windows NT 10.0.26100.0",
				Arch:      "ARM64",
				Failed:    1,
				Suites: []winqa.GuestSuiteResult{
					allSuites[0],
					allSuites[1],
					allSuites[2],
					{Suite: "wintransport", Binary: "wintransport.test.exe", Status: "FAIL", ExitCode: 1},
				},
			},
			want: winqa.GateFail,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess, err := winqa.NewSession(t.TempDir(), winqa.HostInfo{OS: "darwin", Arch: "arm64"})
			if err != nil {
				t.Fatal(err)
			}
			report := winqa.NewBaselineReport(sess.ID, winqa.HostInfo{OS: "darwin", Arch: "arm64"})
			r := &harnessRunner{
				cfg: config{
					guestTestResults: writeSummary(tt.name+".json", tt.summary),
				},
				sess:   sess,
				report: &report,
			}
			r.runNativeGuestTests(context.Background())
			for _, g := range report.Gates {
				if g.ID == winqa.GateNativeWindowsTests {
					if g.Status != tt.want {
						t.Fatalf("status = %s, want %s (detail=%q)", g.Status, tt.want, g.Detail)
					}
					return
				}
			}
			t.Fatal("missing native_windows_guest_tests gate")
		})
	}
}

func TestRunReleaseUpgradeManifestVerification(t *testing.T) {
	writeToolsDir := func(version, scriptBody string) string {
		dir := t.TempDir()
		script := []byte(scriptBody)
		if err := os.WriteFile(filepath.Join(dir, "install.ps1"), script, 0644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(script)
		m := &winsetup.ToolsManifest{
			SchemaVersion:        winsetup.ToolsManifestSchemaVersion,
			Version:              version,
			OS:                   "windows",
			Arch:                 "arm64",
			Signing:              winsetup.SigningMetadata{Status: "unsigned"},
			RedistributionPolicy: winsetup.DefaultRedistributionPolicy(),
			Artifacts: []winsetup.ArtifactEntry{
				{
					Name:            "install.ps1",
					Role:            "script",
					SHA256:          hex.EncodeToString(sum[:]),
					Size:            int64(len(script)),
					License:         "MIT",
					Redistributable: true,
				},
			},
		}
		if err := winsetup.WriteManifest(filepath.Join(dir, winsetup.ToolsManifestFileName), m); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	v1Dir := writeToolsDir("v0.9.0", "Write-Host v1\n")
	v2Dir := writeToolsDir("v1.0.0", "Write-Host v2\n")
	tamperedDir := writeToolsDir("v1.0.1", "Write-Host v3\n")
	if err := os.WriteFile(filepath.Join(tamperedDir, "install.ps1"), []byte("tampered\n"), 0644); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		prior    string
		cand     string
		wantStat winqa.GateStatus
	}{
		{"distinct valid manifests stay honestly blocked", v1Dir, v2Dir, winqa.GateBlocked},
		{"identical versions fail", v1Dir, v1Dir, winqa.GateFail},
		{"tampered manifest fails", v1Dir, tamperedDir, winqa.GateFail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sess, err := winqa.NewSession(t.TempDir(), winqa.HostInfo{OS: "darwin", Arch: "arm64"})
			if err != nil {
				t.Fatal(err)
			}
			report := winqa.NewBaselineReport(sess.ID, winqa.HostInfo{OS: "darwin", Arch: "arm64"})
			r := &harnessRunner{
				cfg: config{
					priorToolsDir:     tt.prior,
					candidateToolsDir: tt.cand,
				},
				sess:   sess,
				report: &report,
			}
			r.runReleaseUpgrade(context.Background())
			for _, g := range report.Gates {
				if g.ID == winqa.GateReleaseUpgrade {
					if g.Status != tt.wantStat {
						t.Fatalf("status = %s, want %s (detail=%q)", g.Status, tt.wantStat, g.Detail)
					}
					return
				}
			}
			t.Fatal("missing release_upgrade_rollback gate")
		})
	}
}

func TestEFIPersistenceValidation(t *testing.T) {
	beforeTests := []struct {
		name      string
		cycle     int
		freshMode bool
		snap      winqa.EFISnapshot
		wantMode  string
		wantErr   bool
	}{
		{"cycle 1 fresh allowed", 1, false, winqa.EFISnapshot{}, "fresh", false},
		{"cycle 2 existing non-empty passes", 2, false, winqa.EFISnapshot{Exists: true, Size: 65536}, "existing", false},
		{"cycle 2 missing fails in existing mode", 2, false, winqa.EFISnapshot{}, "", true},
		{"cycle 2 zero-byte fails in existing mode", 2, false, winqa.EFISnapshot{Exists: true, Size: 0}, "", true},
		{"cycle 2 missing allowed in fresh mode", 2, true, winqa.EFISnapshot{}, "fresh", false},
	}
	for _, tt := range beforeTests {
		t.Run("before/"+tt.name, func(t *testing.T) {
			mode, err := validateEFIBeforeCycle(tt.cycle, tt.freshMode, tt.snap)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && mode != tt.wantMode {
				t.Fatalf("mode = %q, want %q", mode, tt.wantMode)
			}
		})
	}

	t0 := time.Date(2026, 12, 22, 16, 0, 0, 0, time.UTC)
	t1 := t0.Add(30 * time.Second)
	afterTests := []struct {
		name    string
		before  winqa.EFISnapshot
		after   winqa.EFISnapshot
		wantErr bool
	}{
		{"persisted non-empty passes", winqa.EFISnapshot{Exists: true, Size: 65536, Inode: 100, ModTime: t0}, winqa.EFISnapshot{Exists: true, Size: 65536, Inode: 100, ModTime: t0}, false},
		{"reset non-empty with new inode and mtime passes", winqa.EFISnapshot{Exists: true, Size: 131072, Inode: 100, ModTime: t0}, winqa.EFISnapshot{Exists: true, Size: 131072, Inode: 200, ModTime: t1}, false},
		{"missing after cycle fails", winqa.EFISnapshot{}, winqa.EFISnapshot{}, true},
		{"zero size after cycle fails", winqa.EFISnapshot{}, winqa.EFISnapshot{Exists: true, Size: 0}, true},
		{"unexpected archive fails", winqa.EFISnapshot{Exists: true, Size: 65536, ArchivedCount: 0}, winqa.EFISnapshot{Exists: true, Size: 65536, ArchivedCount: 1}, true},
	}
	for _, tt := range afterTests {
		t.Run("after/"+tt.name, func(t *testing.T) {
			err := validateEFIAfterCycle(2, tt.before, tt.after)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
		})
	}
}

func TestRunGatesScriptValidation(t *testing.T) {
	script := filepath.Join(".", "run-gates.sh")
	if out, err := exec.Command("bash", "-n", script).CombinedOutput(); err != nil {
		t.Fatalf("bash -n run-gates.sh failed: %v\n%s", err, out)
	}
	if out, err := exec.Command("bash", script, "--help").CombinedOutput(); err != nil {
		t.Fatalf("run-gates.sh --help failed: %v\n%s", err, out)
	}
	if out, err := exec.Command("bash", script, "--artifacts-dir").CombinedOutput(); err == nil {
		t.Fatalf("expected missing --artifacts-dir value to fail, output:\n%s", out)
	}
	if out, err := exec.Command("bash", script, "--artifacts-dir", ".").CombinedOutput(); err == nil {
		t.Fatalf("expected --artifacts-dir inside repo root to fail, output:\n%s", out)
	}
	nonexistentInside := filepath.Join(".", "should-not-be-created-by-run-gates")
	if out, err := exec.Command("bash", script, "--artifacts-dir", nonexistentInside).CombinedOutput(); err == nil {
		t.Fatalf("expected nonexistent --artifacts-dir inside repo root to fail, output:\n%s", out)
	}
	if _, err := os.Lstat(nonexistentInside); !os.IsNotExist(err) {
		_ = os.RemoveAll(nonexistentInside)
		t.Fatalf("run-gates.sh created directory inside repo root before rejecting it")
	}
	raw, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{
		"./internal/wintransport",
		"./internal/winclipboard",
		"./cmd/cove-audio",
		"./cmd/cove-screen",
		"./cmd/vz-agent",
		"./tools/windows-qa",
		"./internal/...",
		"wintransport.test.exe",
		"git status --porcelain",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("run-gates.sh missing expected coverage/guard %q", want)
		}
	}
}
