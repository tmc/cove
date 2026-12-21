package main

import (
	"testing"
	"time"
)

func TestLifecycleTrackerSessionPowerAndShutdown(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	tr := newLifecycleTracker(func() time.Time { return now })

	var wakes int
	var shutdownReason string
	tr.onWake = func() { wakes++ }
	tr.onShutdown = func(reason string) { shutdownReason = reason }

	tr.MarkRunning()
	if got := tr.Snapshot().Phase; got != PhaseRunning {
		t.Fatalf("phase = %q, want running", got)
	}

	// Logon -> console connect -> lock -> unlock -> switch session -> logoff.
	tr.HandleSessionEvent(SessionLogon, 1)
	tr.HandleSessionEvent(SessionConsoleConnect, 1)
	tr.HandleSessionEvent(SessionLock, 1)
	if !tr.Snapshot().SessionLocked || !tr.Snapshot().UserLoggedIn || !tr.Snapshot().ConsoleAttached {
		t.Fatalf("unexpected state after logon+lock: %+v", tr.Snapshot())
	}
	tr.HandleSessionEvent(SessionUnlock, 1)
	tr.HandleSessionEvent(SessionConsoleDisconnect, 1)
	tr.HandleSessionEvent(SessionConsoleConnect, 2)
	tr.HandleSessionEvent(SessionLogon, 2)

	snap := tr.Snapshot()
	if snap.ActiveSessionID != 2 || snap.LogonCount != 2 || snap.SessionSwitches != 2 {
		t.Fatalf("unexpected state after session switch: %+v", snap)
	}

	// Host sleep/wake cycle.
	tr.HandlePowerEvent(PowerSuspend)
	if got := tr.Snapshot().Phase; got != PhaseSuspended {
		t.Fatalf("phase after suspend = %q, want suspended", got)
	}
	tr.HandlePowerEvent(PowerResume)
	snap = tr.Snapshot()
	if snap.Phase != PhaseRunning || snap.SleepCount != 1 || snap.WakeCount != 1 || wakes != 1 {
		t.Fatalf("unexpected state after wake: %+v wakes=%d", snap, wakes)
	}

	// Logoff session 2.
	tr.HandleSessionEvent(SessionLogoff, 2)
	if tr.Snapshot().UserLoggedIn {
		t.Fatalf("expected UserLoggedIn=false after logoff: %+v", tr.Snapshot())
	}

	// Windows Update / OS shutdown.
	tr.HandleShutdown("windows-shutdown")
	snap = tr.Snapshot()
	if snap.Phase != PhaseDraining || snap.ShutdownReason != "windows-shutdown" || shutdownReason != "windows-shutdown" {
		t.Fatalf("unexpected state after shutdown: %+v", snap)
	}
	tr.MarkStopped()
	if got := tr.Snapshot().Phase; got != PhaseStopped {
		t.Fatalf("phase = %q, want stopped", got)
	}
}
