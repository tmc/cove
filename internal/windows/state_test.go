package windows

import (
	"errors"
	"os"
	"testing"
)

func TestSetupStateLifecycleAndResume(t *testing.T) {
	dir := t.TempDir()

	st, err := LoadOrCreateSetupState(dir, "vz")
	if err != nil {
		t.Fatalf("LoadOrCreateSetupState: %v", err)
	}
	if next, ok := st.NextPendingPhase(); !ok || next != PhasePreflight {
		t.Fatalf("initial next phase = (%q, %v), want (%q, true)", next, ok, PhasePreflight)
	}

	if err := st.StartPhase(dir, PhasePreflight, "checking host"); err != nil {
		t.Fatalf("StartPhase: %v", err)
	}
	if err := st.CompletePhase(dir, PhasePreflight, "host ok"); err != nil {
		t.Fatalf("CompletePhase: %v", err)
	}
	if err := st.StartPhase(dir, PhaseMediaPrepared, "building winpe"); err != nil {
		t.Fatalf("StartPhase media: %v", err)
	}
	if err := st.FailPhase(dir, PhaseMediaPrepared, errors.New("hdiutil busy")); err != nil {
		t.Fatalf("FailPhase: %v", err)
	}

	info, err := os.Stat(SetupStatePath(dir))
	if err != nil {
		t.Fatalf("stat state file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("state file mode = %o, want 0600", info.Mode().Perm())
	}

	reloaded, err := LoadSetupState(dir)
	if err != nil {
		t.Fatalf("LoadSetupState: %v", err)
	}
	if !reloaded.PhaseCompleted(PhasePreflight) {
		t.Fatal("expected preflight phase to remain completed after reload")
	}
	if got := reloaded.Phases[PhaseMediaPrepared]; got.Status != PhaseFailed || got.Attempts != 1 || got.LastError != "hdiutil busy" {
		t.Fatalf("unexpected media phase record after reload: %+v", got)
	}
	if next, ok := reloaded.NextPendingPhase(); !ok || next != PhaseLicenseAccepted {
		t.Fatalf("next phase after reload = (%q, %v), want (%q, true)", next, ok, PhaseLicenseAccepted)
	}

	for _, phase := range SetupPhaseOrder {
		if err := reloaded.CompletePhase(dir, phase, "ok"); err != nil {
			t.Fatalf("CompletePhase(%s): %v", phase, err)
		}
	}
	if next, ok := reloaded.NextPendingPhase(); ok {
		t.Fatalf("expected all phases complete, got next=%q", next)
	}

	if err := ResetSetupState(dir); err != nil {
		t.Fatalf("ResetSetupState: %v", err)
	}
	if _, err := LoadSetupState(dir); !os.IsNotExist(err) {
		t.Fatalf("expected not-exist after reset, got %v", err)
	}
}
