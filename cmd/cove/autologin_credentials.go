package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/apple/x/plist"
	"github.com/tmc/cove/internal/password"
	"github.com/tmc/cove/internal/vmrun"
)

type loginScreenCredentials struct {
	Username string
	Password string
}

const loginScreenCredentialsFile = "autologin.json"

func (c loginScreenCredentials) Valid() bool {
	return c.Username != "" && c.Password != ""
}

var bootLoginScreenCredentials loginScreenCredentials

func loginScreenCredentialsPath(vmDir string) string {
	return filepath.Join(vmDir, loginScreenCredentialsFile)
}

func readLoginScreenCredentialsCache(vmDir string) (loginScreenCredentials, error) {
	data, err := os.ReadFile(loginScreenCredentialsPath(vmDir))
	if err != nil {
		if os.IsNotExist(err) {
			return loginScreenCredentials{}, nil
		}
		return loginScreenCredentials{}, fmt.Errorf("read login credential cache: %w", err)
	}
	var creds loginScreenCredentials
	if err := json.Unmarshal(data, &creds); err != nil {
		return loginScreenCredentials{}, fmt.Errorf("parse login credential cache: %w", err)
	}
	if !creds.Valid() {
		return loginScreenCredentials{}, nil
	}
	return creds, nil
}

func writeLoginScreenCredentialsCache(vmDir string, creds loginScreenCredentials) error {
	if !creds.Valid() {
		return nil
	}
	data, err := json.Marshal(creds)
	if err != nil {
		return fmt.Errorf("marshal login credential cache: %w", err)
	}
	path := loginScreenCredentialsPath(vmDir)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0600); err != nil {
		return fmt.Errorf("write login credential cache: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename login credential cache: %w", err)
	}
	return nil
}

func readLoginScreenCredentials(root string) (loginScreenCredentials, error) {
	kcData, err := os.ReadFile(filepath.Join(root, "private", "etc", "kcpassword"))
	if err != nil {
		if os.IsNotExist(err) {
			return loginScreenCredentials{}, nil
		}
		return loginScreenCredentials{}, fmt.Errorf("read kcpassword: %w", err)
	}

	loginWindowData, err := os.ReadFile(filepath.Join(root, "Library", "Preferences", "com.apple.loginwindow.plist"))
	if err != nil {
		if os.IsNotExist(err) {
			return loginScreenCredentials{}, nil
		}
		return loginScreenCredentials{}, fmt.Errorf("read loginwindow plist: %w", err)
	}

	var prefs password.LoginWindowPlist
	if _, err := plist.Unmarshal(loginWindowData, &prefs); err != nil {
		return loginScreenCredentials{}, fmt.Errorf("parse loginwindow plist: %w", err)
	}

	creds := loginScreenCredentials{
		Username: strings.TrimSpace(prefs.AutoLoginUser),
		Password: password.DecodeKC(kcData),
	}
	if !creds.Valid() {
		return loginScreenCredentials{}, nil
	}
	return creds, nil
}

func loadBootLoginScreenCredentials(vmDir, diskPath string) (loginScreenCredentials, error) {
	// Do not mount diskPath here. This runs on the VM boot path, just before
	// Virtualization.framework opens the disk, so the watchdog must rely on
	// the host-side cache written during provisioning.
	creds, err := readLoginScreenCredentialsCache(vmDir)
	if err != nil {
		return loginScreenCredentials{}, err
	}
	if creds.Valid() {
		return creds, nil
	}
	return loginScreenCredentials{}, nil
}

func resolveLoginScreenWatchdogCredentialsForRun(rc vmrun.RunConfig, target vmSelection) loginScreenCredentials {
	if rc.ProvisionUser != "" && rc.ProvisionPassword != "" && didInjectSucceedForVM(target) {
		return loginScreenCredentials{
			Username: rc.ProvisionUser,
			Password: rc.ProvisionPassword,
		}
	}
	return bootLoginScreenCredentials
}

// loginScreenWatchdogWanted reports whether arming the login-screen watchdog
// makes sense for this run.
//
// A run that resumes a saved suspend state continues a guest that was already
// running, typically at a logged-in desktop; no login screen can appear, so the
// watchdog is pure risk — screen detection is heuristic and a misclassified
// desktop would put the cached plaintext password on the keyboard of a live
// session. Mirrors the resume decision in startConfiguredVM; if that decision
// later falls back to a cold boot the watchdog stays disarmed, which only
// forgoes an auto-login rescue that is rarely needed.
func loginScreenWatchdogWanted(rc vmrun.RunConfig, vmDir string, saveRestore bool) bool {
	if saveRestore && !rc.SkipResume && !runRequiresColdBootForRun(rc) && hasSuspendStateForVM(vmDir) {
		return false
	}
	return true
}

// bootLoginCredentialsForRun returns the cached credentials the login
// watchdog may type for this run, or the zero value.
func bootLoginCredentialsForRun(rc vmrun.RunConfig, hc vmrun.HostConfig, diskExists bool, vmDir, diskPath string) loginScreenCredentials {
	if !bootLoginCredentialsEnabled(rc, hc, diskExists) {
		return loginScreenCredentials{}
	}
	creds, err := loadBootLoginScreenCredentials(vmDir, diskPath)
	if err != nil {
		if hc.Verbose {
			fmt.Printf("[login-watchdog] cached credentials unavailable: %v\n", err)
		}
		return loginScreenCredentials{}
	}
	if !creds.Valid() {
		return loginScreenCredentials{}
	}
	if hc.Verbose {
		fmt.Printf("[login-watchdog] cached credentials loaded for %s\n", creds.Username)
	}
	return creds
}
