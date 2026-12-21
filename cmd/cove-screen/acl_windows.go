package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	pushURLFileSDDL       = "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;IU)"
	stagedAgentDirSDDL    = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FRFX;;;BU)"
	stagedAgentFileSDDL   = "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FRFX;;;BU)"
	captureServiceObjSDDL = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;CCLCSWLOCRRC;;;AU)"
)

func applyProtectedDACL(path, sddl string) error {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return fmt.Errorf("parse security descriptor: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return fmt.Errorf("extract dacl: %w", err)
	}
	err = windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, dacl, nil,
	)
	runtime.KeepAlive(sd)
	if err != nil {
		return fmt.Errorf("set dacl on %s: %w", filepath.Base(path), err)
	}
	return nil
}

func hardenPushURL(dir string) error {
	for _, name := range []string{"ENDPOINT.JSON", "PUSH.URL"} {
		path := filepath.Join(dir, name)
		if _, err := os.Stat(path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("stat %s: %w", name, err)
		}
		if err := applyProtectedDACL(path, pushURLFileSDDL); err != nil {
			return err
		}
	}
	return nil
}

func hardenStagedAgent(stagedExe string) error {
	if err := applyProtectedDACL(filepath.Dir(stagedExe), stagedAgentDirSDDL); err != nil {
		return fmt.Errorf("harden staged agent directory: %w", err)
	}
	if err := applyProtectedDACL(stagedExe, stagedAgentFileSDDL); err != nil {
		return fmt.Errorf("harden staged agent executable: %w", err)
	}
	return nil
}

func hardenServiceDACL(h windows.Handle) error {
	sd, err := windows.SecurityDescriptorFromString(captureServiceObjSDDL)
	if err != nil {
		return fmt.Errorf("parse service security descriptor: %w", err)
	}
	r1, _, callErr := windows.NewLazySystemDLL("advapi32.dll").NewProc("SetServiceObjectSecurity").Call(
		uintptr(h),
		uintptr(windows.DACL_SECURITY_INFORMATION),
		uintptr(unsafe.Pointer(sd)),
	)
	runtime.KeepAlive(sd)
	if r1 == 0 {
		return fmt.Errorf("set service security: %w", callErr)
	}
	return nil
}
