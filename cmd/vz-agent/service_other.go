//go:build !windows

package main

import (
	"context"
	"errors"
)

func isWindowsServiceProcess() (bool, error) {
	return false, nil
}

func runAsWindowsService(_ string, _ *lifecycleTracker, _ func(ctx context.Context) error) error {
	return errors.New("windows service mode is only supported on windows")
}

func installWindowsService(_ ServiceInstallConfig) error {
	return errors.New("windows service installation is only supported on windows")
}

func uninstallWindowsService(_, _ string, _ bool) error {
	return errors.New("windows service uninstallation is only supported on windows")
}
