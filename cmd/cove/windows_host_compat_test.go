package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/tmc/apple/objc"
	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/cove/internal/vmrun"
)

func TestParseMacOSVersion(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    macOSVersion
		wantErr bool
	}{
		{name: "three components", input: "27.2.1", want: macOSVersion{Major: 27, Minor: 2, Patch: 1, Raw: "27.2.1"}},
		{name: "two components", input: "15.4", want: macOSVersion{Major: 15, Minor: 4, Patch: 0, Raw: "15.4"}},
		{name: "single component", input: "26", want: macOSVersion{Major: 26, Minor: 0, Patch: 0, Raw: "26"}},
		{name: "trimmed", input: " 15.0.1\n", want: macOSVersion{Major: 15, Minor: 0, Patch: 1, Raw: "15.0.1"}},
		{name: "empty", input: "", wantErr: true},
		{name: "non-numeric", input: "27.x.1", wantErr: true},
		{name: "too many parts", input: "27.2.1.0", wantErr: true},
		{name: "negative", input: "-1.0", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseMacOSVersion(tt.input)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("parseMacOSVersion(%q) error = nil", tt.input)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMacOSVersion(%q): %v", tt.input, err)
			}
			if got != tt.want {
				t.Fatalf("parseMacOSVersion(%q) = %+v, want %+v", tt.input, got, tt.want)
			}
		})
	}
}

func TestWindowsVZDoctorMacOSRegression(t *testing.T) {
	tests := []struct {
		name       string
		version    string
		build      string
		err        error
		wantStatus string
		wantSub    string
	}{
		{name: "sonoma unsupported", version: "14.7.1", build: "23H222", wantStatus: "fail", wantSub: "below minimum macOS 15"},
		{name: "ventura unsupported", version: "13.6", build: "22G120", wantStatus: "fail", wantSub: "QEMU/HVF"},
		{name: "sequoia minimum", version: "15.0", build: "24A335", wantStatus: "pass", wantSub: "15.0 (24A335)"},
		{name: "tested baseline", version: "27.2.1", build: "26B131", wantStatus: "pass", wantSub: "27.2.1 (26B131)"},
		{name: "future release", version: "28.0", build: "27A100", wantStatus: "pass", wantSub: "tested baseline 27.2.1"},
		{name: "malformed", version: "beta", wantStatus: "warn", wantSub: "invalid macOS version"},
		{name: "sysctl error", err: errors.New("boom"), wantStatus: "warn", wantSub: "could not read macOS version"},
	}

	old := windowsVZMacOSVersionProbe
	t.Cleanup(func() { windowsVZMacOSVersionProbe = old })

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			windowsVZMacOSVersionProbe = func() (string, string, error) {
				return tt.version, tt.build, tt.err
			}
			got := windowsVZDoctorMacOSCheck()
			if got.Status != tt.wantStatus {
				t.Fatalf("status = %q, want %q (msg: %s)", got.Status, tt.wantStatus, got.Message)
			}
			if !strings.Contains(got.Message, tt.wantSub) {
				t.Fatalf("message = %q, want substring %q", got.Message, tt.wantSub)
			}
		})
	}
}

func TestParseSIPStatusAndDoctorCheck(t *testing.T) {
	tests := []struct {
		name       string
		output     string
		err        error
		wantState  string
		wantStatus string
	}{
		{
			name:       "stock enabled",
			output:     "System Integrity Protection status: enabled.\n",
			wantState:  "enabled",
			wantStatus: "pass",
		},
		{
			name:       "custom configuration",
			output:     "System Integrity Protection status: unknown (Custom Configuration).\n\nConfiguration:\n\tDebugging Restrictions: disabled\n",
			wantState:  "custom",
			wantStatus: "warn",
		},
		{
			name:       "disabled",
			output:     "System Integrity Protection status: disabled.\n",
			wantState:  "disabled",
			wantStatus: "warn",
		},
		{
			name:       "unavailable",
			err:        errors.New("exec failed"),
			wantState:  "unknown",
			wantStatus: "info",
		},
	}

	old := windowsVZSIPProbe
	t.Cleanup(func() { windowsVZSIPProbe = old })

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.err == nil {
				if got := parseSIPStatus(tt.output); got.State != tt.wantState {
					t.Fatalf("parseSIPStatus state = %q, want %q", got.State, tt.wantState)
				}
			}
			windowsVZSIPProbe = func() (string, error) { return tt.output, tt.err }
			check := windowsVZDoctorSIPCheck()
			if check.Status != tt.wantStatus {
				t.Fatalf("SIP check status = %q, want %q (msg: %s)", check.Status, tt.wantStatus, check.Message)
			}
		})
	}
}

func TestParseCodeSignOutput(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantKind  string
		wantAuth  string
	}{
		{
			name:     "developer id",
			input:    "Executable=/usr/local/bin/cove\nAuthority=Developer ID Application: Example LLC (TEAMID1234)\nAuthority=Developer ID Certification Authority\n",
			wantKind: "developer-id",
			wantAuth: "Developer ID Application: Example LLC (TEAMID1234)",
		},
		{
			name:     "adhoc",
			input:    "Executable=./cove\nSignature=adhoc\n",
			wantKind: "adhoc",
		},
		{
			name:     "apple development",
			input:    "Executable=./cove\nAuthority=Apple Development: Dev Name (TEAMID)\n",
			wantKind: "signed",
			wantAuth: "Apple Development: Dev Name (TEAMID)",
		},
		{
			name:     "unsigned",
			input:    "./cove: code object is not signed at all\n",
			wantKind: "unsigned",
		},
		{
			name:     "empty",
			input:    "",
			wantKind: "unknown",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseCodeSignOutput(tt.input)
			if got.Kind != tt.wantKind || got.Authority != tt.wantAuth {
				t.Fatalf("parseCodeSignOutput = %+v, want kind=%q auth=%q", got, tt.wantKind, tt.wantAuth)
			}
		})
	}
}

func TestPMUValidationFailurePreflightAndDoctor(t *testing.T) {
	oldSel := windowsVZPMUSelectorProbe
	oldVal := windowsVZPMUValidateProbe
	oldEnt := windowsVZEntitlementProbe
	t.Cleanup(func() {
		windowsVZPMUSelectorProbe = oldSel
		windowsVZPMUValidateProbe = oldVal
		windowsVZEntitlementProbe = oldEnt
	})
	windowsVZPMUSelectorProbe = func(objc.ID) bool { return true }
	windowsVZPMUValidateProbe = func(objc.ID) error { return errors.New("PMU emulation setting was not retained") }
	windowsVZEntitlementProbe = func(key string) (bool, error) {
		return key == "com.apple.security.virtualization", nil
	}

	cap := probeWindowsVZPMUCapability(vz.NewVZGenericPlatformConfiguration())
	if !cap.SelectorAvailable || cap.PMUValidated || cap.PMUValidateErr == nil {
		t.Fatalf("unexpected capability: %+v", cap)
	}
	check := windowsVZDoctorPMUSelectorCheck(cap)
	if check.Status != "fail" || !strings.Contains(check.Message, "validation failed") {
		t.Fatalf("doctor PMU check = %+v, want fail with validation error", check)
	}

	err := enableWindowsVZPMUEmulation(vz.NewVZGenericPlatformConfiguration(), "run", vmrun.RunConfig{}, vmrun.HostConfig{VMName: "win11"})
	if err == nil {
		t.Fatal("enableWindowsVZPMUEmulation succeeded despite PMU validation failure")
	}
	for _, want := range []string{"PMU emulation setting was not retained", "pmu-validated=false", "cove run -windows -windows-backend qemu -vm win11"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want substring %q", err.Error(), want)
		}
	}
}
