package main

import (
	"sync"
	"time"
)

type LifecyclePhase string

const (
	PhaseStarting  LifecyclePhase = "starting"
	PhaseRunning   LifecyclePhase = "running"
	PhaseSuspended LifecyclePhase = "suspended"
	PhaseDraining  LifecyclePhase = "draining"
	PhaseStopped   LifecyclePhase = "stopped"
)

type SessionEventKind int

const (
	SessionConsoleConnect SessionEventKind = iota + 1
	SessionConsoleDisconnect
	SessionRemoteConnect
	SessionRemoteDisconnect
	SessionLogon
	SessionLogoff
	SessionLock
	SessionUnlock
)

func (k SessionEventKind) String() string {
	switch k {
	case SessionConsoleConnect:
		return "console-connect"
	case SessionConsoleDisconnect:
		return "console-disconnect"
	case SessionRemoteConnect:
		return "remote-connect"
	case SessionRemoteDisconnect:
		return "remote-disconnect"
	case SessionLogon:
		return "logon"
	case SessionLogoff:
		return "logoff"
	case SessionLock:
		return "lock"
	case SessionUnlock:
		return "unlock"
	default:
		return "unknown"
	}
}

type PowerEventKind int

const (
	PowerSuspend PowerEventKind = iota + 1
	PowerResume
)

func (k PowerEventKind) String() string {
	switch k {
	case PowerSuspend:
		return "suspend"
	case PowerResume:
		return "resume"
	default:
		return "unknown"
	}
}

type LifecycleSnapshot struct {
	Phase            LifecyclePhase
	ActiveSessionID  uint32
	UserLoggedIn     bool
	SessionLocked    bool
	ConsoleAttached  bool
	LogonCount       int
	LogoffCount      int
	SessionSwitches  int
	SleepCount       int
	WakeCount        int
	ShutdownReason   string
	LastTransitionAt time.Time
}

type lifecycleTracker struct {
	mu               sync.Mutex
	now              func() time.Time
	snap             LifecycleSnapshot
	onWake           func()
	onSessionChange  func(SessionEventKind, uint32)
	onShutdown       func(string)
}

func newLifecycleTracker(now func() time.Time) *lifecycleTracker {
	if now == nil {
		now = time.Now
	}
	return &lifecycleTracker{
		now: now,
		snap: LifecycleSnapshot{
			Phase:            PhaseStarting,
			LastTransitionAt: now(),
		},
	}
}

func (t *lifecycleTracker) MarkRunning() {
	t.mu.Lock()
	t.snap.Phase = PhaseRunning
	t.snap.LastTransitionAt = t.now()
	t.mu.Unlock()
}

func (t *lifecycleTracker) MarkStopped() {
	t.mu.Lock()
	t.snap.Phase = PhaseStopped
	t.snap.LastTransitionAt = t.now()
	t.mu.Unlock()
}

func (t *lifecycleTracker) HandleSessionEvent(kind SessionEventKind, sessionID uint32) {
	t.mu.Lock()
	t.snap.LastTransitionAt = t.now()
	switch kind {
	case SessionLogon:
		t.snap.ActiveSessionID = sessionID
		t.snap.UserLoggedIn = true
		t.snap.SessionLocked = false
		t.snap.LogonCount++
	case SessionLogoff:
		if t.snap.ActiveSessionID == sessionID || t.snap.ActiveSessionID == 0 {
			t.snap.UserLoggedIn = false
			t.snap.SessionLocked = false
			t.snap.ActiveSessionID = 0
		}
		t.snap.LogoffCount++
	case SessionConsoleConnect:
		if t.snap.ActiveSessionID != 0 && t.snap.ActiveSessionID != sessionID {
			t.snap.SessionSwitches++
		}
		t.snap.ActiveSessionID = sessionID
		t.snap.ConsoleAttached = true
	case SessionConsoleDisconnect:
		if t.snap.ActiveSessionID == sessionID {
			t.snap.ConsoleAttached = false
		}
		t.snap.SessionSwitches++
	case SessionRemoteConnect:
		if t.snap.ActiveSessionID != 0 && t.snap.ActiveSessionID != sessionID {
			t.snap.SessionSwitches++
		}
		t.snap.ActiveSessionID = sessionID
	case SessionRemoteDisconnect:
		t.snap.SessionSwitches++
	case SessionLock:
		t.snap.SessionLocked = true
	case SessionUnlock:
		t.snap.SessionLocked = false
	}
	cb := t.onSessionChange
	t.mu.Unlock()
	if cb != nil {
		cb(kind, sessionID)
	}
}

func (t *lifecycleTracker) HandlePowerEvent(kind PowerEventKind) {
	t.mu.Lock()
	t.snap.LastTransitionAt = t.now()
	var wakeCB func()
	switch kind {
	case PowerSuspend:
		t.snap.Phase = PhaseSuspended
		t.snap.SleepCount++
	case PowerResume:
		if t.snap.Phase == PhaseSuspended || t.snap.Phase == PhaseRunning {
			t.snap.Phase = PhaseRunning
		}
		t.snap.WakeCount++
		wakeCB = t.onWake
	}
	t.mu.Unlock()
	if wakeCB != nil {
		wakeCB()
	}
}

func (t *lifecycleTracker) HandleShutdown(reason string) {
	t.mu.Lock()
	t.snap.Phase = PhaseDraining
	t.snap.ShutdownReason = reason
	t.snap.LastTransitionAt = t.now()
	cb := t.onShutdown
	t.mu.Unlock()
	if cb != nil {
		cb(reason)
	}
}

func (t *lifecycleTracker) Snapshot() LifecycleSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.snap
}
