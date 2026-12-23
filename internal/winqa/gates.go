package winqa

import (
	"fmt"
	"strings"
	"time"
)

func StandardGates() []GateSpec {
	return []GateSpec{
		{
			ID:          GateBuildAndVet,
			Name:        "Host build, vet, and codesign",
			MinTier:     TierPreview,
			Target:      "go build ./..., go vet ./..., codesign with vz.entitlements",
			Description: "All packages build and vet cleanly on darwin/arm64 and host binary carries com.apple.security.virtualization.",
		},
		{
			ID:          GateUnitAndRace,
			Name:        "Unit and targeted race tests",
			MinTier:     TierPreview,
			Target:      "go test ./... and targeted -race suites pass",
			Description: "Full unit suite and Windows/VZ race tests pass without data races.",
		},
		{
			ID:          GateWindowsARM64Compile,
			Name:        "Windows ARM64 cross-compile, vet, and test build",
			MinTier:     TierPreview,
			Target:      "GOOS=windows GOARCH=arm64 CGO_ENABLED=0 build/vet/test -c",
			Description: "All Windows guest tools and libraries compile, vet, and produce test binaries.",
		},
		{
			ID:          GateNativeWindowsTests,
			Name:        "Native Windows ARM64 guest tool tests",
			MinTier:     TierBeta,
			Target:      "vz-agent, cove-screen, cove-audio test binaries pass in guest",
			Description: "Compiled test binaries execute and pass inside a disposable Windows 11 ARM64 VM.",
		},
		{
			ID:          GateCleanInstall10x,
			Name:        "Clean Windows 11 ARM64 installs",
			MinTier:     TierProduction,
			Target:      "10/10 clean installs",
			Description: "Unattended installation from verified Microsoft media reaches usable desktop 10/10 times.",
		},
		{
			ID:          GateColdBootShutdown100x,
			Name:        "Cold boot and shutdown cycles",
			MinTier:     TierProduction,
			Target:      "100/100 cycles",
			Description: "Repeated cold boot to usable desktop and clean guest shutdown on disposable clone.",
		},
		{
			ID:          GateUsableDesktopP95,
			Name:        "Cold boot p95 usable desktop latency",
			MinTier:     TierProduction,
			Target:      "p95 < 45s",
			Description: "95th percentile cold boot time to interactive 1080p desktop is under 45 seconds.",
		},
		{
			ID:          GateSoak24h,
			Name:        "Sustained desktop soak",
			MinTier:     TierProduction,
			Target:      "24h continuous run without crash or hang",
			Description: "Continuous desktop session with periodic frame, input, and transfer checks for 24 hours.",
		},
		{
			ID:          GateReconnect5s,
			Name:        "Viewer and agent reconnect latency",
			MinTier:     TierBeta,
			Target:      "reconnect < 5s",
			Description: "Reconnecting display viewer or guest transport resumes frames and control within 5 seconds.",
		},
		{
			ID:          GateBytePerfectTransfer,
			Name:        "Byte-perfect file transfer and interruption recovery",
			MinTier:     TierBeta,
			Target:      "SHA-256 match + interrupted transfer recovery + path confinement",
			Description: "Round-trip file transfers preserve SHA-256 digests, recover from interruption, and reject path escapes.",
		},
		{
			ID:          GateCloneIsolation,
			Name:        "APFS clone isolation and source integrity",
			MinTier:     TierBeta,
			Target:      "distinct clones isolated; source disk inode/size/mtime unchanged",
			Description: "Concurrent disposable clones use separate ports/credentials and never mutate sibling or source disks.",
		},
		{
			ID:          GateCredentialRotation,
			Name:        "Per-VM credential rotation and secret hygiene",
			MinTier:     TierBeta,
			Target:      "stale credentials rejected; rotated credentials accepted; zero secret leaks",
			Description: "Rotating VM credentials invalidates prior tokens and leaks no secrets into URLs, argv, or logs.",
		},
		{
			ID:          GateReleaseUpgrade,
			Name:        "Release package upgrade and rollback",
			MinTier:     TierBeta,
			Target:      "upgrade from prior release and rollback cleanly",
			Description: "Upgrading guest tools and host release package preserves VM state and supports rollback.",
		},
		{
			ID:          GateWindowsUpdateReboot,
			Name:        "Windows Update reboot survival",
			MinTier:     TierProduction,
			Target:      "EFI shim, drivers, and agent survive Windows Update reboot",
			Description: "Guest completes Windows Update reboot and returns to a reachable desktop.",
		},
		{
			ID:          GateHostSleepWake,
			Name:        "Host sleep and wake recovery",
			MinTier:     TierProduction,
			Target:      "guest and viewer recover cleanly after host sleep/wake",
			Description: "Running VM and viewer resume cleanly after macOS host sleep/wake cycle.",
		},
		{
			ID:          GateStockSIPMultiGen,
			Name:        "Multiple stock-SIP Apple Silicon Mac generations",
			MinTier:     TierProduction,
			Target:      ">= 2 Apple Silicon generations with stock SIP and notarized Developer ID build",
			Description: "Verified on multiple stock-SIP Apple Silicon Macs using a notarized public-entitlement release.",
		},
		{
			ID:          GateNoSourceCheckout,
			Name:        "No source checkout or Go toolchain dependence",
			MinTier:     TierBeta,
			Target:      "signed release binary runs outside repo with no Go toolchain",
			Description: "Install, boot, viewer, and recovery flows run from packaged release artifacts without source checkout.",
		},
	}
}

func NewBaselineReport(sessionID string, host HostInfo) Report {
	specs := StandardGates()
	gates := make([]GateResult, 0, len(specs))
	for _, s := range specs {
		gates = append(gates, GateResult{
			ID:      s.ID,
			Name:    s.Name,
			MinTier: s.MinTier,
			Target:  s.Target,
			Status:  GateNotRun,
			Detail:  "not executed in this session",
		})
	}
	return Report{
		SessionID:   sessionID,
		GeneratedAt: time.Now().UTC(),
		Host:        host,
		Gates:       gates,
	}
}

func (r *Report) SetGate(res GateResult) {
	for i := range r.Gates {
		if r.Gates[i].ID == res.ID {
			if res.Name == "" {
				res.Name = r.Gates[i].Name
			}
			if res.MinTier == "" {
				res.MinTier = r.Gates[i].MinTier
			}
			if res.Target == "" {
				res.Target = r.Gates[i].Target
			}
			r.Gates[i] = res
			return
		}
	}
	r.Gates = append(r.Gates, res)
}

func EvaluateCountGate(spec GateSpec, passed, total, required int, detail string) GateResult {
	res := GateResult{
		ID:      spec.ID,
		Name:    spec.Name,
		MinTier: spec.MinTier,
		Target:  spec.Target,
		Passed:  passed,
		Total:   total,
		Detail:  detail,
	}
	if required <= 0 {
		res.Status = GateFail
		res.Measured = fmt.Sprintf("%d/%d (invalid required %d)", passed, total, required)
		if res.Detail == "" {
			res.Detail = fmt.Sprintf("invalid required count %d", required)
		}
		return res
	}
	if total <= 0 {
		if passed != 0 {
			res.Status = GateFail
			res.Measured = fmt.Sprintf("%d/%d (required %d/%d)", passed, total, required, required)
			if res.Detail == "" {
				res.Detail = fmt.Sprintf("invalid count: passed %d exceeds total %d", passed, total)
			}
			return res
		}
		res.Status = GateNotRun
		res.Measured = fmt.Sprintf("0/%d", required)
		return res
	}
	res.Measured = fmt.Sprintf("%d/%d (required %d/%d)", passed, total, required, required)
	if passed < 0 || passed > total {
		res.Status = GateFail
		if res.Detail == "" {
			res.Detail = fmt.Sprintf("invalid count: passed %d out of range [0, %d]", passed, total)
		}
		return res
	}
	if passed < total {
		res.Status = GateFail
		return res
	}
	if passed < required {
		res.Status = GateBlocked
		if res.Detail == "" {
			res.Detail = fmt.Sprintf("partial run %d/%d; full gate requires %d/%d", passed, total, required, required)
		}
		return res
	}
	res.Status = GatePass
	return res
}

func EvaluateLatencyGate(spec GateSpec, samplesMS []int64, limitMS int64, useP95 bool, detail string) GateResult {
	return EvaluateLatencyGateMinSamples(spec, samplesMS, limitMS, 0, useP95, detail)
}

func EvaluateLatencyGateMinSamples(spec GateSpec, samplesMS []int64, limitMS int64, minSamples int, useP95 bool, detail string) GateResult {
	res := GateResult{
		ID:      spec.ID,
		Name:    spec.Name,
		MinTier: spec.MinTier,
		Target:  spec.Target,
		Detail:  detail,
	}
	if limitMS <= 0 {
		res.Status = GateFail
		if res.Detail == "" {
			res.Detail = fmt.Sprintf("invalid latency limit %dms", limitMS)
		}
		return res
	}
	if len(samplesMS) == 0 {
		res.Status = GateNotRun
		return res
	}
	for _, s := range samplesMS {
		if s < 0 {
			res.Status = GateFail
			res.Measured = fmt.Sprintf("invalid sample %dms (n=%d)", s, len(samplesMS))
			if res.Detail == "" {
				res.Detail = fmt.Sprintf("negative latency sample %dms", s)
			}
			return res
		}
	}
	summary := ComputeTimingSummary(samplesMS)
	res.Timings = &summary
	metric := summary.MaxMS
	label := "max"
	if useP95 {
		metric = summary.P95MS
		label = "p95"
	}
	if minSamples > 0 {
		res.Measured = fmt.Sprintf("%s=%dms (n=%d/%d, limit<%dms)", label, metric, summary.Count, minSamples, limitMS)
	} else {
		res.Measured = fmt.Sprintf("%s=%dms (n=%d, limit<%dms)", label, metric, summary.Count, limitMS)
	}
	if metric >= limitMS {
		res.Status = GateFail
		return res
	}
	if minSamples > 0 && summary.Count < minSamples {
		res.Status = GateBlocked
		if res.Detail == "" {
			res.Detail = fmt.Sprintf("partial latency sample %d/%d; full gate requires >= %d samples", summary.Count, minSamples, minSamples)
		}
		return res
	}
	res.Status = GatePass
	return res
}

func EvaluateGuestTestSummary(spec GateSpec, summary GuestTestSummary, requiredSuites []string) GateResult {
	res := GateResult{
		ID:      spec.ID,
		Name:    spec.Name,
		MinTier: spec.MinTier,
		Target:  spec.Target,
	}
	if len(requiredSuites) == 0 {
		requiredSuites = []string{"vz-agent", "cove-screen", "cove-audio"}
	}
	if len(summary.Suites) == 0 {
		res.Status = GateFail
		res.Detail = "guest test summary contains no suites"
		return res
	}

	byName := make(map[string]GuestSuiteResult, len(summary.Suites))
	var failedSuites []string
	passed := 0
	for _, s := range summary.Suites {
		name := strings.TrimSpace(s.Suite)
		if name == "" {
			res.Status = GateFail
			res.Detail = "guest test summary contains unnamed suite"
			return res
		}
		if _, dup := byName[name]; dup {
			res.Status = GateFail
			res.Detail = fmt.Sprintf("duplicate guest test suite %q", name)
			return res
		}
		byName[name] = s
		if strings.EqualFold(strings.TrimSpace(s.Status), string(GatePass)) && s.ExitCode == 0 {
			passed++
		} else {
			failedSuites = append(failedSuites, fmt.Sprintf("%s(%s,exit=%d)", name, s.Status, s.ExitCode))
		}
	}

	var missing []string
	for _, req := range requiredSuites {
		if _, ok := byName[req]; !ok {
			missing = append(missing, req)
		}
	}

	res.Passed = passed
	res.Total = len(summary.Suites)
	res.Measured = fmt.Sprintf("%d/%d suites passed", passed, len(summary.Suites))
	if summary.Arch != "" || summary.OSVersion != "" {
		res.Measured += fmt.Sprintf(" (%s %s)", strings.TrimSpace(summary.OSVersion), strings.TrimSpace(summary.Arch))
		res.Measured = strings.TrimSpace(res.Measured)
	}

	if summary.Failed != 0 || len(failedSuites) > 0 {
		res.Status = GateFail
		if len(failedSuites) > 0 {
			res.Detail = fmt.Sprintf("guest suites failed: %s", strings.Join(failedSuites, ", "))
		} else {
			res.Detail = fmt.Sprintf("guest test summary reported failed=%d", summary.Failed)
		}
		return res
	}
	if len(missing) > 0 {
		res.Status = GateFail
		res.Detail = fmt.Sprintf("missing required guest suites: %s", strings.Join(missing, ", "))
		return res
	}
	if strings.TrimSpace(summary.OSVersion) == "" || strings.TrimSpace(summary.Arch) == "" {
		res.Status = GateFail
		res.Detail = "guest test summary missing os_version or arch metadata"
		return res
	}
	res.Status = GatePass
	res.Detail = "all required native Windows ARM64 guest test suites passed"
	return res
}

func Summarize(r Report) Summary {
	var s Summary
	for _, g := range r.Gates {
		switch g.Status {
		case GatePass:
			s.Pass++
		case GateFail:
			s.Fail++
		case GateBlocked:
			s.Blocked++
		default:
			s.NotRun++
		}
	}
	return s
}

func TierSatisfied(r Report, tier ReleaseTier) bool {
	if tierRank(tier) == 0 || len(r.Gates) == 0 {
		return false
	}
	byID := make(map[GateID]GateResult, len(r.Gates))
	for _, g := range r.Gates {
		if prev, dup := byID[g.ID]; dup {
			if prev.Status != GatePass || g.Status != GatePass {
				return false
			}
		}
		byID[g.ID] = g
	}
	for _, spec := range StandardGates() {
		if !tierIncludes(tier, spec.MinTier) {
			continue
		}
		g, ok := byID[spec.ID]
		if !ok || g.Status != GatePass {
			return false
		}
	}
	matched := 0
	for _, g := range r.Gates {
		if tierIncludes(tier, g.MinTier) {
			matched++
			if g.Status != GatePass {
				return false
			}
		}
	}
	return matched > 0
}

func tierRank(t ReleaseTier) int {
	switch t {
	case TierPreview:
		return 1
	case TierBeta:
		return 2
	case TierProduction:
		return 3
	default:
		return 0
	}
}

func tierIncludes(target, minTier ReleaseTier) bool {
	tr := tierRank(target)
	mr := tierRank(minTier)
	if tr == 0 || mr == 0 {
		return false
	}
	return mr <= tr
}

func FormatMarkdown(r Report) string {
	var b strings.Builder
	s := Summarize(r)
	fmt.Fprintf(&b, "# Windows Qualification Report\n\n")
	fmt.Fprintf(&b, "- Session: `%s`\n", r.SessionID)
	fmt.Fprintf(&b, "- Generated: `%s`\n", r.GeneratedAt.UTC().Format(time.RFC3339))
	if r.Host.OS != "" || r.Host.Arch != "" {
		fmt.Fprintf(&b, "- Host: `%s/%s`", r.Host.OS, r.Host.Arch)
		if r.Host.MacOSVersion != "" {
			fmt.Fprintf(&b, " macOS `%s`", r.Host.MacOSVersion)
			if r.Host.MacOSBuild != "" {
				fmt.Fprintf(&b, " (`%s`)", r.Host.MacOSBuild)
			}
		}
		if r.Host.Hardware != "" {
			fmt.Fprintf(&b, " [%s]", r.Host.Hardware)
		}
		b.WriteByte('\n')
	}
	if r.Host.SIPStatus != "" {
		fmt.Fprintf(&b, "- SIP: `%s`\n", r.Host.SIPStatus)
	}
	if r.Host.GitCommit != "" {
		fmt.Fprintf(&b, "- Commit: `%s`\n", r.Host.GitCommit)
	}
	fmt.Fprintf(&b, "- Summary: `%d PASS`, `%d FAIL`, `%d BLOCKED`, `%d NOT_RUN`\n", s.Pass, s.Fail, s.Blocked, s.NotRun)
	fmt.Fprintf(&b, "- Tier readiness: Preview=`%v`, Beta=`%v`, Production=`%v`\n\n",
		TierSatisfied(r, TierPreview),
		TierSatisfied(r, TierBeta),
		TierSatisfied(r, TierProduction),
	)

	b.WriteString("| Gate | Tier | Status | Target | Measured | Detail |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	for _, g := range r.Gates {
		fmt.Fprintf(&b, "| `%s` | %s | **%s** | %s | %s | %s |\n",
			g.ID,
			g.MinTier,
			g.Status,
			escapePipe(g.Target),
			escapePipe(g.Measured),
			escapePipe(g.Detail),
		)
	}
	return b.String()
}

func escapePipe(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return strings.ReplaceAll(strings.TrimSpace(s), "|", "\\|")
}
