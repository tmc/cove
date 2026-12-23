//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"

	"golang.org/x/sys/windows"
)

const windowsPlannedShutdownReason = windows.SHTDN_REASON_MAJOR_APPLICATION |
	windows.SHTDN_REASON_MINOR_MAINTENANCE |
	windows.SHTDN_REASON_FLAG_PLANNED

func init() {
	systemShutdownFunc = windowsSystemShutdown
}

func windowsSystemShutdown(reboot, _ bool) error {
	return executeWindowsShutdown(windowsShutdownOps{
		enablePrivilege: enableWindowsShutdownPrivilege,
		initiateAPI:     initiateWindowsSystemShutdown,
		runFallback: func(path string, args []string) ([]byte, error) {
			return exec.Command(path, args...).CombinedOutput()
		},
		isAlreadyActive: isWindowsShutdownAlreadyActive,
		systemRoot:      os.Getenv("SystemRoot"),
	}, reboot)
}

func isWindowsShutdownAlreadyActive(err error) bool {
	return errors.Is(err, windows.ERROR_SHUTDOWN_IN_PROGRESS) ||
		errors.Is(err, windows.ERROR_SHUTDOWN_IS_SCHEDULED)
}

func enableWindowsShutdownPrivilege() error {
	var token windows.Token
	err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY,
		&token,
	)
	if err != nil {
		return fmt.Errorf("open process token: %w", err)
	}
	defer token.Close()

	privName, err := windows.UTF16PtrFromString("SeShutdownPrivilege")
	if err != nil {
		return err
	}
	var luid windows.LUID
	if err := windows.LookupPrivilegeValue(nil, privName, &luid); err != nil {
		return fmt.Errorf("lookup SeShutdownPrivilege: %w", err)
	}
	tp := windows.Tokenprivileges{
		PrivilegeCount: 1,
		Privileges: [1]windows.LUIDAndAttributes{
			{
				Luid:       luid,
				Attributes: windows.SE_PRIVILEGE_ENABLED,
			},
		},
	}
	// Keep AdjustTokenPrivileges and GetLastError on the same OS thread so
	// ERROR_NOT_ALL_ASSIGNED is observed if SeShutdownPrivilege is absent.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.AdjustTokenPrivileges(token, false, &tp, 0, nil, nil); err != nil {
		return fmt.Errorf("adjust token privileges: %w", err)
	}
	if lastErr := windows.GetLastError(); lastErr == windows.ERROR_NOT_ALL_ASSIGNED {
		return fmt.Errorf("adjust token privileges: %w", lastErr)
	}
	return nil
}

func initiateWindowsSystemShutdown(reboot, forceAppsClosed bool) error {
	return windows.InitiateSystemShutdownEx(
		nil,
		nil,
		0,
		forceAppsClosed,
		reboot,
		windowsPlannedShutdownReason,
	)
}
