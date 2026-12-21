package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmc/apple/objc"
)

func TestDoctorWindowsVZJSON(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "INSTALLED.EFI")
	if err := os.WriteFile(shim, []byte("efi"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVE_WINDOWS_GOP_SHIM", shim)
	t.Setenv("HOME", dir)

	oldSel := windowsVZPMUSelectorProbe
	oldVal := windowsVZPMUValidateProbe
	oldEnt := windowsVZEntitlementProbe
	oldSIP := windowsVZSIPProbe
	oldOS := windowsVZMacOSVersionProbe
	oldCS := windowsVZCodeSignProbe
	oldESD := doctorFindESD2ISO
	t.Cleanup(func() {
		windowsVZPMUSelectorProbe = oldSel
		windowsVZPMUValidateProbe = oldVal
		windowsVZEntitlementProbe = oldEnt
		windowsVZSIPProbe = oldSIP
		windowsVZMacOSVersionProbe = oldOS
		windowsVZCodeSignProbe = oldCS
		doctorFindESD2ISO = oldESD
	})
	windowsVZPMUSelectorProbe = func(objc.ID) bool { return true }
	windowsVZPMUValidateProbe = func(objc.ID) error { return nil }
	windowsVZEntitlementProbe = func(key string) (bool, error) {
		return key == "com.apple.security.virtualization", nil
	}
	windowsVZSIPProbe = func() (string, error) { return "System Integrity Protection status: enabled.\n", nil }
	windowsVZMacOSVersionProbe = func() (string, string, error) { return "27.2.1", "26B131", nil }
	windowsVZCodeSignProbe = func() (codeSignInfo, error) { return codeSignInfo{Kind: "adhoc"}, nil }
	doctorFindESD2ISO = func() (string, error) { return "/usr/local/bin/esd2iso.sh", nil }

	var buf bytes.Buffer
	if err := handleDoctorWindowsVZ([]string{"-json"}, &buf); err != nil {
		t.Fatalf("handleDoctorWindowsVZ(-json): %v", err)
	}
	var got windowsVZDoctorReport
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal report: %v\n%s", err, buf.String())
	}
	if !got.OK || got.Status != "pass" {
		t.Fatalf("report OK=%v status=%q, want pass", got.OK, got.Status)
	}
	for _, want := range []string{
		"host",
		"sip",
		"macos-version",
		"virtualization-entitlement",
		"private-virtualization-entitlement",
		"code-signature",
		"pmu-emulation-selector",
		"fgt-emulation-selector",
		"tpm-secure-boot",
		"gop-shim",
		"esd2iso",
		"aqua-session",
	} {
		if !windowsVZDoctorHasCheck(got, want) {
			t.Fatalf("windows-vz doctor JSON missing check %q: %#v", want, got.Checks)
		}
	}
}

func TestDoctorWindowsVZFailuresIncludeQEMURerunHint(t *testing.T) {
	tests := []struct {
		name      string
		selector  bool
		vzEnt     bool
		shimEnv   string
		wantCheck string
	}{
		{
			name:      "missing pmu selector",
			selector:  false,
			vzEnt:     true,
			wantCheck: "FAIL  pmu-emulation-selector",
		},
		{
			name:      "missing virtualization entitlement",
			selector:  true,
			vzEnt:     false,
			wantCheck: "FAIL  virtualization-entitlement",
		},
		{
			name:      "missing explicit gop shim",
			selector:  true,
			vzEnt:     true,
			shimEnv:   "/nonexistent/shim.efi",
			wantCheck: "FAIL  gop-shim",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("COVE_WINDOWS_GOP_SHIM", tt.shimEnv)

			oldSel := windowsVZPMUSelectorProbe
			oldVal := windowsVZPMUValidateProbe
			oldEnt := windowsVZEntitlementProbe
			oldSIP := windowsVZSIPProbe
			oldOS := windowsVZMacOSVersionProbe
			oldCS := windowsVZCodeSignProbe
			t.Cleanup(func() {
				windowsVZPMUSelectorProbe = oldSel
				windowsVZPMUValidateProbe = oldVal
				windowsVZEntitlementProbe = oldEnt
				windowsVZSIPProbe = oldSIP
				windowsVZMacOSVersionProbe = oldOS
				windowsVZCodeSignProbe = oldCS
			})
			windowsVZPMUSelectorProbe = func(objc.ID) bool { return tt.selector }
			windowsVZPMUValidateProbe = func(objc.ID) error { return nil }
			windowsVZEntitlementProbe = func(key string) (bool, error) {
				return key == "com.apple.security.virtualization" && tt.vzEnt, nil
			}
			windowsVZSIPProbe = func() (string, error) { return "System Integrity Protection status: enabled.\n", nil }
			windowsVZMacOSVersionProbe = func() (string, string, error) { return "27.2.1", "26B131", nil }
			windowsVZCodeSignProbe = func() (codeSignInfo, error) { return codeSignInfo{Kind: "adhoc"}, nil }

			var buf bytes.Buffer
			err := handleDoctorWindowsVZ(nil, &buf)
			if !errors.Is(err, errDoctorWindowsVZFailed) {
				t.Fatalf("handleDoctorWindowsVZ err = %v, want %v", err, errDoctorWindowsVZFailed)
			}
			out := buf.String()
			if !strings.Contains(out, tt.wantCheck) {
				t.Errorf("output missing %q:\n%s", tt.wantCheck, out)
			}
			if !strings.Contains(out, "cove up -windows -windows-backend qemu") {
				t.Errorf("output missing explicit QEMU rerun hint:\n%s", out)
			}
		})
	}
}

func TestDoctorQEMUESD2ISOAdvisory(t *testing.T) {
	oldESD := doctorFindESD2ISO
	t.Cleanup(func() { doctorFindESD2ISO = oldESD })

	t.Run("missing toolchain is informational", func(t *testing.T) {
		doctorFindESD2ISO = func() (string, error) { return "", errors.New("esd2iso.sh not found") }
		got := qemuDoctorESD2ISOCheck()
		if got.Name != "esd2iso" || got.Status != "info" {
			t.Fatalf("check = %+v, want name=esd2iso status=info", got)
		}
		if !strings.Contains(got.Message, "CrystalFetch") {
			t.Fatalf("message = %q, want advisory hint", got.Message)
		}
	})

	t.Run("available toolchain passes", func(t *testing.T) {
		doctorFindESD2ISO = func() (string, error) { return "/Applications/CrystalFetch.app/Contents/Resources/esd2iso.sh", nil }
		got := qemuDoctorESD2ISOCheck()
		if got.Name != "esd2iso" || got.Status != "pass" {
			t.Fatalf("check = %+v, want name=esd2iso status=pass", got)
		}
	})
}

func TestDoctorSubcommandDispatchesWindowsVZ(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "INSTALLED.EFI")
	if err := os.WriteFile(shim, []byte("efi"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("COVE_WINDOWS_GOP_SHIM", shim)
	t.Setenv("HOME", dir)

	oldSel := windowsVZPMUSelectorProbe
	oldVal := windowsVZPMUValidateProbe
	oldEnt := windowsVZEntitlementProbe
	oldSIP := windowsVZSIPProbe
	oldOS := windowsVZMacOSVersionProbe
	oldCS := windowsVZCodeSignProbe
	t.Cleanup(func() {
		windowsVZPMUSelectorProbe = oldSel
		windowsVZPMUValidateProbe = oldVal
		windowsVZEntitlementProbe = oldEnt
		windowsVZSIPProbe = oldSIP
		windowsVZMacOSVersionProbe = oldOS
		windowsVZCodeSignProbe = oldCS
	})
	windowsVZPMUSelectorProbe = func(objc.ID) bool { return true }
	windowsVZPMUValidateProbe = func(objc.ID) error { return nil }
	windowsVZEntitlementProbe = func(key string) (bool, error) {
		return key == "com.apple.security.virtualization", nil
	}
	windowsVZSIPProbe = func() (string, error) { return "System Integrity Protection status: enabled.\n", nil }
	windowsVZMacOSVersionProbe = func() (string, string, error) { return "27.2.1", "26B131", nil }
	windowsVZCodeSignProbe = func() (codeSignInfo, error) { return codeSignInfo{Kind: "adhoc"}, nil }

	var buf bytes.Buffer
	if err := handleVerifyWithOutput([]string{"windows-vz", "-json"}, &buf); err != nil {
		t.Fatalf("handleVerifyWithOutput(windows-vz -json): %v", err)
	}
	if !strings.Contains(buf.String(), `"pmu-emulation-selector"`) {
		t.Fatalf("unexpected output:\n%s", buf.String())
	}
}

func windowsVZDoctorHasCheck(report windowsVZDoctorReport, name string) bool {
	for _, check := range report.Checks {
		if check.Name == name {
			return true
		}
	}
	return false
}
