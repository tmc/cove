package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type sessionAgentProcess struct {
	process   windows.Handle
	job       windows.Handle
	stopEvent windows.Handle
}

func startSessionAgent(sessionID uint32, executable, dir string) (captureChild, error) {
	var token windows.Token
	if err := windows.WTSQueryUserToken(sessionID, &token); err != nil {
		return nil, fmt.Errorf("query session user token: %w", err)
	}
	defer token.Close()
	return launchSessionAgent(token, executable, dir)
}

func launchSessionAgent(token windows.Token, executable, dir string) (_ *sessionAgentProcess, err error) {
	user, err := token.GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("query capture user: %w", err)
	}
	owner, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, fmt.Errorf("query supervisor user: %w", err)
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;" + owner.User.Sid.String() + ")(A;;0x00100000;;;" + user.User.Sid.String() + ")")
	if err != nil {
		return nil, fmt.Errorf("create stop event permissions: %w", err)
	}
	name := `Global\CoveScreenStop-` + rand.Text()
	encoded, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	event, err := windows.CreateEvent(&sa, 1, 0, encoded)
	runtime.KeepAlive(sd)
	if err != nil {
		return nil, fmt.Errorf("create stop event: %w", err)
	}
	p := &sessionAgentProcess{stopEvent: event}
	defer func() {
		if err != nil {
			p.close()
		}
	}()
	p.job, err = windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create capture job: %w", err)
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	// User applications started through the agent must outlive the capture process.
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
	if _, err = windows.SetInformationJobObject(p.job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return nil, fmt.Errorf("configure capture job: %w", err)
	}
	app, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return nil, fmt.Errorf("encode capture executable: %w", err)
	}
	command, err := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{executable, "--stop-event", name, dir}))
	if err != nil {
		return nil, fmt.Errorf("encode capture command: %w", err)
	}
	directory, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return nil, fmt.Errorf("encode capture directory: %w", err)
	}
	desktop, err := windows.UTF16PtrFromString(`winsta0\default`)
	if err != nil {
		return nil, err
	}
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, token, false); err != nil {
		return nil, fmt.Errorf("create user environment: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env)
	startup := windows.StartupInfo{Cb: uint32(unsafe.Sizeof(windows.StartupInfo{})), Desktop: desktop}
	var info windows.ProcessInformation
	flags := uint32(windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED)
	if err := windows.CreateProcessAsUser(token, app, command, nil, nil, false, flags, env, directory, &startup, &info); err != nil {
		return nil, fmt.Errorf("launch session capture: %w", err)
	}
	p.process = info.Process
	defer windows.CloseHandle(info.Thread)
	if err := windows.AssignProcessToJobObject(p.job, p.process); err != nil {
		windows.TerminateProcess(p.process, 1)
		return nil, fmt.Errorf("assign capture job: %w", err)
	}
	if _, err := windows.ResumeThread(info.Thread); err != nil {
		return nil, fmt.Errorf("resume capture process: %w", err)
	}
	return p, nil
}

func (p *sessionAgentProcess) running() (bool, error) {
	state, err := windows.WaitForSingleObject(p.process, 0)
	if err != nil {
		return false, fmt.Errorf("query capture process: %w", err)
	}
	switch state {
	case uint32(windows.WAIT_TIMEOUT):
		return true, nil
	case windows.WAIT_OBJECT_0:
		return false, nil
	default:
		return false, fmt.Errorf("unexpected capture process state %d", state)
	}
}

const (
	gracefulStopTimeoutMS = 10000
	forcedStopTimeoutMS   = 5000
)

func (p *sessionAgentProcess) stop() error {
	if p.process == 0 {
		return p.close()
	}
	state, err := windows.WaitForSingleObject(p.process, 0)
	if err != nil {
		return errors.Join(fmt.Errorf("query capture before stop: %w", err), p.close())
	}
	if state == windows.WAIT_OBJECT_0 {
		return p.close()
	}
	if state == uint32(windows.WAIT_TIMEOUT) {
		if err := windows.SetEvent(p.stopEvent); err == nil {
			state, err = windows.WaitForSingleObject(p.process, gracefulStopTimeoutMS)
			if err == nil && state == windows.WAIT_OBJECT_0 {
				return p.close()
			}
		}
	}
	var errs []error
	if p.job != 0 {
		if err := windows.TerminateJobObject(p.job, 1); err != nil {
			errs = append(errs, fmt.Errorf("terminate capture job: %w", err))
			if err := windows.TerminateProcess(p.process, 1); err != nil {
				errs = append(errs, fmt.Errorf("terminate capture process: %w", err))
			}
		}
	} else if err := windows.TerminateProcess(p.process, 1); err != nil {
		errs = append(errs, fmt.Errorf("terminate capture process: %w", err))
	}
	state, waitErr := windows.WaitForSingleObject(p.process, forcedStopTimeoutMS)
	if waitErr != nil {
		errs = append(errs, fmt.Errorf("wait for terminated capture: %w", waitErr))
	} else if state != windows.WAIT_OBJECT_0 {
		errs = append(errs, fmt.Errorf("capture did not exit after job termination (state %d)", state))
	}
	if closeErr := p.close(); closeErr != nil {
		errs = append(errs, fmt.Errorf("close capture handles: %w", closeErr))
	}
	return errors.Join(errs...)
}

func (p *sessionAgentProcess) close() error {
	var errs []error
	for _, h := range []*windows.Handle{&p.job, &p.process, &p.stopEvent} {
		if *h != 0 {
			errs = append(errs, windows.CloseHandle(*h))
			*h = 0
		}
	}
	return errors.Join(errs...)
}
