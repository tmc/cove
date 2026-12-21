//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const (
	wtsConsoleConnect    = 0x1
	wtsConsoleDisconnect = 0x2
	wtsRemoteConnect     = 0x3
	wtsRemoteDisconnect  = 0x4
	wtsSessionLogon      = 0x5
	wtsSessionLogoff     = 0x6
	wtsSessionLock       = 0x7
	wtsSessionUnlock     = 0x8

	pbtAPMSuspend        = 0x4
	pbtAPMResumeSuspend  = 0x7
	pbtAPMResumeAuto     = 0x12
)

type windowsAgentService struct {
	tracker *lifecycleTracker
	run     func(ctx context.Context) error
}

func (s *windowsAgentService) Execute(_ []string, r <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	const accepted = svc.AcceptStop | svc.AcceptShutdown | svc.AcceptSessionChange | svc.AcceptPowerEvent
	status <- svc.Status{State: svc.StartPending}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- s.run(ctx)
	}()

	s.tracker.MarkRunning()
	status <- svc.Status{State: svc.Running, Accepts: accepted}

	for {
		select {
		case err := <-done:
			s.tracker.MarkStopped()
			status <- svc.Status{State: svc.Stopped}
			if err != nil {
				slog.Error("windows service exited with error", slog.Any("err", err))
				return false, 1
			}
			return false, 0

		case req := <-r:
			switch req.Cmd {
			case svc.Interrogate:
				status <- req.CurrentStatus

			case svc.Stop, svc.Shutdown:
				reason := "service-stop"
				if req.Cmd == svc.Shutdown {
					reason = "windows-shutdown"
				}
				slog.Info("windows service shutdown requested", slog.String("reason", reason))
				status <- svc.Status{State: svc.StopPending}
				s.tracker.HandleShutdown(reason)
				cancel()
				select {
				case <-done:
				case <-time.After(15 * time.Second):
					slog.Warn("windows service drain timed out")
				}
				s.tracker.MarkStopped()
				status <- svc.Status{State: svc.Stopped}
				return false, 0

			case svc.SessionChange:
				sessionID := windows.WTSGetActiveConsoleSessionId()
				if sessionID == 0xffffffff {
					sessionID = 0
				}
				if kind, ok := mapWTSSessionEvent(req.EventType); ok {
					slog.Info("windows session event",
						slog.String("event", kind.String()),
						slog.Uint64("session", uint64(sessionID)),
					)
					s.tracker.HandleSessionEvent(kind, sessionID)
				}

			case svc.PowerEvent:
				if kind, ok := mapWindowsPowerEvent(req.EventType); ok {
					slog.Info("windows power event", slog.String("event", kind.String()))
					s.tracker.HandlePowerEvent(kind)
				}
			}
		}
	}
}

func mapWTSSessionEvent(eventType uint32) (SessionEventKind, bool) {
	switch eventType {
	case wtsConsoleConnect:
		return SessionConsoleConnect, true
	case wtsConsoleDisconnect:
		return SessionConsoleDisconnect, true
	case wtsRemoteConnect:
		return SessionRemoteConnect, true
	case wtsRemoteDisconnect:
		return SessionRemoteDisconnect, true
	case wtsSessionLogon:
		return SessionLogon, true
	case wtsSessionLogoff:
		return SessionLogoff, true
	case wtsSessionLock:
		return SessionLock, true
	case wtsSessionUnlock:
		return SessionUnlock, true
	default:
		return 0, false
	}
}

func mapWindowsPowerEvent(eventType uint32) (PowerEventKind, bool) {
	switch eventType {
	case pbtAPMSuspend:
		return PowerSuspend, true
	case pbtAPMResumeSuspend, pbtAPMResumeAuto:
		return PowerResume, true
	default:
		return 0, false
	}
}

func isWindowsServiceProcess() (bool, error) {
	return svc.IsWindowsService()
}

func runAsWindowsService(name string, tracker *lifecycleTracker, run func(ctx context.Context) error) error {
	if name == "" {
		name = defaultWindowsServiceName
	}
	return svc.Run(name, &windowsAgentService{
		tracker: tracker,
		run:     run,
	})
}

func installWindowsService(cfg ServiceInstallConfig) error {
	if err := validateServiceInstallConfig(cfg); err != nil {
		return err
	}
	absBin, err := filepath.Abs(cfg.BinaryPath)
	if err != nil {
		return fmt.Errorf("resolve binary path: %w", err)
	}
	info, err := os.Stat(absBin)
	if err != nil {
		return fmt.Errorf("stat binary %s: %w", absBin, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("binary %s is not a regular file", absBin)
	}
	if _, err := loadAuthTokenFile(cfg.TokenFile); err != nil {
		return fmt.Errorf("verify daemon auth token: %w", err)
	}
	tcpAddr := cfg.TCPListen
	if tcpAddr == "" {
		tcpAddr = fmt.Sprintf(":%d", daemonPort)
	}
	if _, err := resolveAgentTLSConfig(tcpAddr, cfg.TLSCertFile, cfg.TLSKeyFile); err != nil {
		return fmt.Errorf("verify daemon tls keypair: %w", err)
	}

	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service control manager: %w", err)
	}
	defer m.Disconnect()

	if existing, err := m.OpenService(cfg.ServiceName); err == nil {
		existing.Close()
		return fmt.Errorf("service %q already exists; uninstall it first", cfg.ServiceName)
	}

	args := buildServiceArgs(cfg)
	s, err := m.CreateService(cfg.ServiceName, absBin, mgr.Config{
		DisplayName:      "Cove Windows Guest Agent",
		Description:      "Cove SYSTEM guest agent for Windows VMs (separated from interactive user tasks).",
		StartType:        mgr.StartAutomatic,
		ServiceStartName: "LocalSystem",
		ErrorControl:     mgr.ErrorNormal,
	}, args...)
	if err != nil {
		return fmt.Errorf("create service %q: %w", cfg.ServiceName, err)
	}
	defer s.Close()

	recovery := []mgr.RecoveryAction{
		{Type: mgr.ServiceRestart, Delay: 5 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 15 * time.Second},
		{Type: mgr.ServiceRestart, Delay: 30 * time.Second},
	}
	if err := s.SetRecoveryActions(recovery, 86400); err != nil {
		_ = s.Delete()
		return fmt.Errorf("configure recovery actions for %q: %w", cfg.ServiceName, err)
	}
	return nil
}

func uninstallWindowsService(name, dataDir string, purgeProtected bool) error {
	if name == "" {
		name = defaultWindowsServiceName
	}
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect service control manager: %w", err)
	}
	defer m.Disconnect()

	s, err := m.OpenService(name)
	if err != nil {
		if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
			return cleanupServiceFiles(dataDir, purgeProtected)
		}
		return fmt.Errorf("open service %q: %w", name, err)
	}
	defer s.Close()

	status, err := s.Query()
	if err == nil && status.State != svc.Stopped {
		if _, err := s.Control(svc.Stop); err != nil {
			slog.Warn("stop service before uninstall", slog.String("service", name), slog.Any("err", err))
		}
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			st, qerr := s.Query()
			if qerr != nil || st.State == svc.Stopped {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
	}

	if err := s.Delete(); err != nil {
		return fmt.Errorf("delete service %q: %w", name, err)
	}
	return cleanupServiceFiles(dataDir, purgeProtected)
}

func cleanupServiceFiles(dataDir string, purgeProtected bool) error {
	var firstErr error
	for _, p := range serviceCleanupPaths(dataDir, purgeProtected) {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) && firstErr == nil {
			firstErr = fmt.Errorf("remove %s: %w", p, err)
		}
	}
	return firstErr
}
