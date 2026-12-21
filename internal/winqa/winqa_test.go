package winqa

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestComputeTimingSummary(t *testing.T) {
	tests := []struct {
		name  string
		input []int64
		want  TimingSummary
	}{
		{
			name:  "empty",
			input: nil,
			want:  TimingSummary{},
		},
		{
			name:  "single",
			input: []int64{4200},
			want:  TimingSummary{Count: 1, MinMS: 4200, P50MS: 4200, P95MS: 4200, P99MS: 4200, MaxMS: 4200},
		},
		{
			name:  "unsorted 20 samples",
			input: []int64{20, 1, 19, 2, 18, 3, 17, 4, 16, 5, 15, 6, 14, 7, 13, 8, 12, 9, 11, 10},
			want:  TimingSummary{Count: 20, MinMS: 1, P50MS: 10, P95MS: 19, P99MS: 20, MaxMS: 20},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ComputeTimingSummary(tt.input)
			if got != tt.want {
				t.Fatalf("ComputeTimingSummary = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestEvaluateCountGate(t *testing.T) {
	spec := GateSpec{ID: GateCleanInstall10x, Name: "Clean installs", MinTier: TierProduction, Target: "10/10"}
	tests := []struct {
		name     string
		passed   int
		total    int
		required int
		want     GateStatus
	}{
		{"untested never passes", 0, 0, 10, GateNotRun},
		{"partial run blocked not pass", 3, 3, 10, GateBlocked},
		{"any failure fails", 9, 10, 10, GateFail},
		{"exact target passes", 10, 10, 10, GatePass},
		{"above target passes", 12, 12, 10, GatePass},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EvaluateCountGate(spec, tt.passed, tt.total, tt.required, "")
			if got.Status != tt.want {
				t.Fatalf("status = %s, want %s (measured=%q)", got.Status, tt.want, got.Measured)
			}
		})
	}
}

func TestEvaluateLatencyGate(t *testing.T) {
	spec := GateSpec{ID: GateUsableDesktopP95, Name: "p95 desktop", MinTier: TierProduction, Target: "p95 < 45s"}
	tests := []struct {
		name    string
		samples []int64
		limitMS int64
		useP95  bool
		want    GateStatus
	}{
		{"empty is not run", nil, 45000, true, GateNotRun},
		{"under p95 passes", []int64{25000, 31000, 39000, 44999}, 45000, true, GatePass},
		{"at p95 limit fails", []int64{25000, 45000}, 45000, true, GateFail},
		{"max check under 5s passes", []int64{800, 1200, 4999}, 5000, false, GatePass},
		{"max check at 5s fails", []int64{800, 5000}, 5000, false, GateFail},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := EvaluateLatencyGate(spec, tt.samples, tt.limitMS, tt.useP95, "")
			if got.Status != tt.want {
				t.Fatalf("status = %s, want %s (measured=%q)", got.Status, tt.want, got.Measured)
			}
		})
	}
}

func TestBaselineReportNeverPassesUntestedTiers(t *testing.T) {
	r := NewBaselineReport("test-session", HostInfo{OS: "darwin", Arch: "arm64"})
	s := Summarize(r)
	if s.Pass != 0 || s.Fail != 0 || s.Blocked != 0 || s.NotRun != len(StandardGates()) {
		t.Fatalf("unexpected baseline summary: %+v", s)
	}
	for _, tier := range []ReleaseTier{TierPreview, TierBeta, TierProduction} {
		if TierSatisfied(r, tier) {
			t.Fatalf("baseline report must not satisfy %s tier", tier)
		}
	}
	for _, g := range StandardGates() {
		if g.MinTier == TierPreview {
			r.SetGate(GateResult{ID: g.ID, Status: GatePass})
		}
	}
	if !TierSatisfied(r, TierPreview) {
		t.Fatalf("preview tier should be satisfied once all preview gates pass")
	}
	if TierSatisfied(r, TierBeta) || TierSatisfied(r, TierProduction) {
		t.Fatalf("beta/production tiers must not be satisfied by preview gates alone")
	}
}

func TestSnapshotAndCloneAPFS(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.img")
	if err := os.WriteFile(src, []byte("windows-disk-fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := CloneAPFS(context.Background(), src, src, 0); err == nil {
		t.Fatal("expected self-clone to fail")
	}
	dst := filepath.Join(dir, "clone.img")
	snap, err := CloneAPFS(context.Background(), src, dst, 1)
	if err != nil {
		t.Fatalf("CloneAPFS: %v", err)
	}
	if err := os.WriteFile(dst, []byte("modified-in-clone-only"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyUnchanged(snap); err != nil {
		t.Fatalf("source should remain unchanged after clone write: %v", err)
	}
	if err := os.WriteFile(src, []byte("mutated-source-length"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := VerifyUnchanged(snap); err == nil {
		t.Fatal("expected VerifyUnchanged to detect source mutation")
	}
}

func TestCheckFreeSpace(t *testing.T) {
	dir := t.TempDir()
	if _, err := CheckFreeSpace(dir, 1); err != nil {
		t.Fatalf("expected 1 byte free space to succeed: %v", err)
	}
	if _, err := CheckFreeSpace(dir, ^uint64(0)); err == nil {
		t.Fatal("expected impossible free space threshold to fail")
	}
}

func TestGenerateToken(t *testing.T) {
	a, err := GenerateToken(16)
	if err != nil {
		t.Fatal(err)
	}
	b, err := GenerateToken(16)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 32 || len(b) != 32 || a == b {
		t.Fatalf("invalid tokens: %q vs %q", a, b)
	}
}

func TestSessionArtifactsAndScopedCleanup(t *testing.T) {
	base := t.TempDir()
	unrelated := filepath.Join(base, "keep-me.txt")
	if err := os.WriteFile(unrelated, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	sess, err := NewSession(base, HostInfo{OS: "darwin", Arch: "arm64"})
	if err != nil {
		t.Fatal(err)
	}
	p1, err := sess.AllocatePort()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := sess.AllocatePort()
	if err != nil {
		t.Fatal(err)
	}
	if p1 == p2 || p1 <= 0 || p2 <= 0 {
		t.Fatalf("expected distinct valid ports, got %d and %d", p1, p2)
	}
	disp := filepath.Join(base, "disposable-clone")
	if err := os.MkdirAll(disp, 0700); err != nil {
		t.Fatal(err)
	}
	sess.TrackDisposablePath(disp)

	if err := sess.RecordTiming(TimingSample{
		Scenario:   "cold-boot",
		Phase:      "usable-desktop",
		Cycle:      1,
		DurationMS: 28400,
		OK:         true,
	}); err != nil {
		t.Fatal(err)
	}
	rep := NewBaselineReport(sess.ID, HostInfo{OS: "darwin", Arch: "arm64", SIPStatus: "Custom Configuration"})
	rep.GeneratedAt = time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC)
	if err := sess.SaveReport(rep); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(sess.ArtifactDir, "gates.json"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.SessionID != sess.ID {
		t.Fatalf("decoded session id = %q, want %q", decoded.SessionID, sess.ID)
	}
	md, err := os.ReadFile(filepath.Join(sess.ArtifactDir, "report.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "NOT_RUN") {
		t.Fatalf("expected markdown report to show NOT_RUN gates")
	}

	if err := sess.Cleanup(); err != nil {
		t.Fatalf("Cleanup: %v", err)
	}
	if _, err := os.Stat(disp); !os.IsNotExist(err) {
		t.Fatalf("expected disposable path to be removed, stat err = %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("unrelated file must not be removed: %v", err)
	}
}
