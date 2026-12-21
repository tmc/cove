package main

import (
	"log/slog"
	"sync"
	"time"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/objc"
)

type hostPowerSnapshot struct {
	Sleeping          bool
	SleepCount        int
	WakeCount         int
	LastSleepAt       time.Time
	LastWakeAt        time.Time
	LastSleepDuration time.Duration
}

type hostPowerCoordinator struct {
	mu      sync.Mutex
	now     func() time.Time
	onWake  func()
	snap    hostPowerSnapshot
	ncID    objc.ID
	sleepOb objc.ID
	wakeOb  objc.ID
}

func (c *hostPowerCoordinator) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *hostPowerCoordinator) OnHostSleep() {
	now := c.currentTime()
	c.mu.Lock()
	c.snap.Sleeping = true
	c.snap.SleepCount++
	c.snap.LastSleepAt = now
	c.mu.Unlock()
	slog.Info("host-power: macOS host entering sleep")
}

func (c *hostPowerCoordinator) OnHostWake() {
	now := c.currentTime()
	c.mu.Lock()
	var dur time.Duration
	if !c.snap.LastSleepAt.IsZero() && now.After(c.snap.LastSleepAt) {
		dur = now.Sub(c.snap.LastSleepAt)
	}
	c.snap.Sleeping = false
	c.snap.WakeCount++
	c.snap.LastWakeAt = now
	c.snap.LastSleepDuration = dur
	cb := c.onWake
	c.mu.Unlock()
	slog.Info("host-power: macOS host woke", "sleep_duration", dur.Round(time.Millisecond))
	if cb != nil {
		cb()
	}
}

func (c *hostPowerCoordinator) Snapshot() hostPowerSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap
}

func (c *hostPowerCoordinator) StartMacOSObserver() {
	c.mu.Lock()
	if c.sleepOb != 0 || c.wakeOb != 0 {
		c.mu.Unlock()
		return
	}
	ws := appkit.GetNSWorkspaceClass().SharedWorkspace()
	if ws.ID == 0 {
		c.mu.Unlock()
		return
	}
	nc := ws.NotificationCenter()
	if nc.ID == 0 {
		c.mu.Unlock()
		return
	}
	c.ncID = nc.ID
	c.sleepOb = objc.Send[objc.ID](nc.ID, objc.Sel("addObserverForName:object:queue:usingBlock:"),
		objc.String("NSWorkspaceWillSleepNotification"), objc.ID(0), objc.ID(0),
		objc.NewBlock(func(_ objc.Block, _ objc.ID) {
			c.OnHostSleep()
		}),
	)
	c.wakeOb = objc.Send[objc.ID](nc.ID, objc.Sel("addObserverForName:object:queue:usingBlock:"),
		objc.String("NSWorkspaceDidWakeNotification"), objc.ID(0), objc.ID(0),
		objc.NewBlock(func(_ objc.Block, _ objc.ID) {
			c.OnHostWake()
		}),
	)
	c.mu.Unlock()
}

func (c *hostPowerCoordinator) StopMacOSObserver() {
	c.mu.Lock()
	ncID := c.ncID
	sleepOb := c.sleepOb
	wakeOb := c.wakeOb
	c.ncID = 0
	c.sleepOb = 0
	c.wakeOb = 0
	c.mu.Unlock()
	if ncID == 0 {
		return
	}
	if sleepOb != 0 {
		objc.Send[objc.ID](ncID, objc.Sel("removeObserver:"), sleepOb)
	}
	if wakeOb != 0 {
		objc.Send[objc.ID](ncID, objc.Sel("removeObserver:"), wakeOb)
	}
}

func (s *ControlServer) startHostPowerObserver() {
	if !s.Windows() {
		return
	}
	s.hostPower.mu.Lock()
	s.hostPower.onWake = func() {
		s.windowsResolver.Invalidate()
		if !s.running.Load() {
			return
		}
		go func() {
			if err := s.bridge.ForceReconnect(); err != nil {
				slog.Debug("host-power: post-wake windows agent reconnect deferred", "err", err)
			}
		}()
	}
	s.hostPower.mu.Unlock()
	s.hostPower.StartMacOSObserver()
}

func (s *ControlServer) stopHostPowerObserver() {
	s.hostPower.StopMacOSObserver()
}
