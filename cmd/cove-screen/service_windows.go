package main

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/eventlog"
)

type captureChild interface {
	running() (bool, error)
	stop() error
}

type captureService struct {
	activeSession func() (uint32, error)
	start         func(uint32) (captureChild, error)
	report        func(string)
	ticks         <-chan time.Time
}

func (s *captureService) Execute(_ []string, requests <-chan svc.ChangeRequest, changes chan<- svc.Status) (bool, uint32) {
	changes <- svc.Status{State: svc.StartPending}
	changes <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	var child captureChild
	var session uint32
	lastReport := ""
	report := func(message string) {
		if message != lastReport {
			s.report(message)
			lastReport = message
		}
	}
	stop := func() bool {
		if child != nil {
			if err := child.stop(); err != nil {
				report(err.Error())
				return false
			}
			child = nil
		}
		return true
	}
	finish := func() (bool, uint32) {
		changes <- svc.Status{State: svc.StopPending, WaitHint: 20000}
		if !stop() {
			return true, 1
		}
		return false, 0
	}
	for {
		select {
		case request, ok := <-requests:
			if !ok {
				return finish()
			}
			switch request.Cmd {
			case svc.Stop, svc.Shutdown:
				return finish()
			case svc.Interrogate:
				changes <- request.CurrentStatus
			}
		case <-s.ticks:
			id, err := s.activeSession()
			if err != nil {
				stop()
				report(err.Error())
				continue
			}
			if child != nil {
				alive, err := child.running()
				if err != nil {
					report(err.Error())
				}
				if !alive || err != nil || id != session {
					if !stop() {
						continue
					}
				}
			}
			if id == 0 {
				report("waiting for a logged-on console user; login desktop capture is not available")
				continue
			}
			if child == nil {
				child, err = s.start(id)
				if err != nil {
					report(err.Error())
					continue
				}
				session = id
				report(fmt.Sprintf("capture process started in session %d; secure desktop capture remains unqualified", id))
			}
		}
	}
}

func activeConsoleUser() (uint32, error) {
	id := windows.WTSGetActiveConsoleSessionId()
	if id == 0 || id == 0xffffffff {
		return 0, nil
	}
	var token windows.Token
	if err := windows.WTSQueryUserToken(id, &token); err != nil {
		if err == windows.ERROR_NO_TOKEN {
			return 0, nil
		}
		return 0, fmt.Errorf("query console user: %w", err)
	}
	token.Close()
	return id, nil
}

func runCaptureService(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: cove-screen --service directory")
		return 2
	}
	isService, err := svc.IsWindowsService()
	if err != nil || !isService {
		fmt.Fprintln(os.Stderr, "capture supervisor must be started by the Windows service manager")
		return 1
	}
	dir, err := filepath.Abs(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	log, err := eventlog.Open("CoveScreen")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer log.Close()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	s := &captureService{
		activeSession: activeConsoleUser,
		start:         func(id uint32) (captureChild, error) { return startSessionAgent(id, executable, dir) },
		report:        func(message string) { log.Info(1, message) },
		ticks:         ticker.C,
	}
	if err := svc.Run("CoveScreen", s); err != nil {
		log.Error(2, err.Error())
		return 1
	}
	return 0
}
