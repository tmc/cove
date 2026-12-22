package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strings"
)

const (
	winErrShutdownInProgress  = 1115
	winErrShutdownIsScheduled = 1190
)

type windowsShutdownOps struct {
	enablePrivilege func() error
	initiateAPI     func(reboot, forceAppsClosed bool) error
	runFallback     func(path string, args []string) ([]byte, error)
	isAlreadyActive func(error) bool
	systemRoot      string
}

func windowsShutdownBinaryPath(systemRoot string) string {
	root := strings.TrimSpace(systemRoot)
	if root == "" {
		return "shutdown.exe"
	}
	root = strings.TrimRight(root, `\/`)
	return root + `\System32\shutdown.exe`
}

func windowsShutdownArgs(reboot bool) []string {
	action := "/s"
	if reboot {
		action = "/r"
	}
	return []string{action, "/t", "0", "/f"}
}

func isWindowsShutdownExitAlreadyActive(err error) bool {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return false
	}
	code := exitErr.ExitCode()
	return code == winErrShutdownInProgress || code == winErrShutdownIsScheduled
}

func executeWindowsShutdown(ops windowsShutdownOps, reboot bool) error {
	var apiErr error
	if ops.enablePrivilege != nil {
		if err := ops.enablePrivilege(); err != nil {
			apiErr = fmt.Errorf("enable SeShutdownPrivilege: %w", err)
		}
	}
	if apiErr == nil && ops.initiateAPI != nil {
		err := ops.initiateAPI(reboot, true)
		if err == nil || (ops.isAlreadyActive != nil && ops.isAlreadyActive(err)) {
			return nil
		}
		apiErr = fmt.Errorf("InitiateSystemShutdownEx: %w", err)
	}
	if ops.runFallback == nil {
		return apiErr
	}
	if apiErr != nil {
		slog.Warn("windows native shutdown failed; falling back to shutdown.exe", "err", apiErr)
	}
	bin := windowsShutdownBinaryPath(ops.systemRoot)
	args := windowsShutdownArgs(reboot)
	out, fbErr := ops.runFallback(bin, args)
	if fbErr == nil || isWindowsShutdownExitAlreadyActive(fbErr) {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	if msg != "" {
		fbErr = fmt.Errorf("%w: %s", fbErr, msg)
	}
	if apiErr != nil {
		return fmt.Errorf("%v; fallback %s: %w", apiErr, bin, fbErr)
	}
	return fmt.Errorf("fallback %s: %w", bin, fbErr)
}
