package main

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/tmc/apple/objc"
	pvz "github.com/tmc/apple/private/virtualization"
	vz "github.com/tmc/apple/virtualization"
	"golang.org/x/sys/unix"
)

const (
	windowsVZMinMacOSMajor    = 15
	windowsVZTestedMacOS      = "27.2.1"
	windowsVZTestedMacOSBuild = "26B131"
)

type macOSVersion struct {
	Major int
	Minor int
	Patch int
	Raw   string
	Build string
}

func (v macOSVersion) String() string {
	if v.Build != "" {
		return fmt.Sprintf("%s (%s)", v.Raw, v.Build)
	}
	return v.Raw
}

func parseMacOSVersion(raw string) (macOSVersion, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return macOSVersion{}, fmt.Errorf("empty macOS version")
	}
	parts := strings.Split(raw, ".")
	if len(parts) > 3 {
		return macOSVersion{}, fmt.Errorf("invalid macOS version %q", raw)
	}
	var nums [3]int
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return macOSVersion{}, fmt.Errorf("invalid macOS version %q", raw)
		}
		nums[i] = n
	}
	return macOSVersion{
		Major: nums[0],
		Minor: nums[1],
		Patch: nums[2],
		Raw:   raw,
	}, nil
}

type windowsVZSIPStatus struct {
	State   string // "enabled", "custom", "disabled", "unknown"
	Summary string
}

func parseSIPStatus(output string) windowsVZSIPStatus {
	line, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
	line = strings.TrimSpace(line)
	lower := strings.ToLower(line)
	switch {
	case strings.Contains(lower, "status: enabled."):
		return windowsVZSIPStatus{State: "enabled", Summary: line}
	case strings.Contains(lower, "custom configuration"):
		return windowsVZSIPStatus{State: "custom", Summary: line}
	case strings.Contains(lower, "status: disabled."):
		return windowsVZSIPStatus{State: "disabled", Summary: line}
	case line == "":
		return windowsVZSIPStatus{State: "unknown", Summary: "System Integrity Protection status unavailable"}
	default:
		return windowsVZSIPStatus{State: "unknown", Summary: line}
	}
}

type codeSignInfo struct {
	Kind      string // "developer-id", "adhoc", "signed", "unsigned", "unknown"
	Authority string
}

func parseCodeSignOutput(output string) codeSignInfo {
	var signature, authority string
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Signature=") {
			signature = strings.TrimSpace(strings.TrimPrefix(line, "Signature="))
		} else if strings.HasPrefix(line, "Authority=") && authority == "" {
			authority = strings.TrimSpace(strings.TrimPrefix(line, "Authority="))
		}
	}
	switch {
	case strings.HasPrefix(authority, "Developer ID Application:"):
		return codeSignInfo{Kind: "developer-id", Authority: authority}
	case strings.EqualFold(signature, "adhoc"):
		return codeSignInfo{Kind: "adhoc"}
	case authority != "":
		return codeSignInfo{Kind: "signed", Authority: authority}
	case strings.Contains(strings.ToLower(output), "code object is not signed"):
		return codeSignInfo{Kind: "unsigned"}
	default:
		return codeSignInfo{Kind: "unknown"}
	}
}

var windowsVZMacOSVersionProbe = func() (string, string, error) {
	version, err := unix.Sysctl("kern.osproductversion")
	if err != nil {
		return "", "", err
	}
	build, _ := unix.Sysctl("kern.osversion")
	return strings.TrimSpace(version), strings.TrimSpace(build), nil
}

var windowsVZSIPProbe = func() (string, error) {
	out, err := exec.Command("/usr/bin/csrutil", "status").Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

var windowsVZCodeSignProbe = func() (codeSignInfo, error) {
	exe, err := os.Executable()
	if err != nil {
		return codeSignInfo{Kind: "unknown"}, err
	}
	out, err := exec.Command("/usr/bin/codesign", "-dvv", exe).CombinedOutput()
	info := parseCodeSignOutput(string(out))
	if err != nil && info.Kind == "unknown" {
		return info, err
	}
	return info, nil
}

var windowsVZPMUValidateProbe = func(id objc.ID) error {
	if id == 0 {
		return fmt.Errorf("nil generic platform configuration")
	}
	p := pvz.VZGenericPlatformConfiguration{VZGenericPlatformConfiguration: vz.VZGenericPlatformConfigurationFromID(id)}
	if err := p.SetPerformanceMonitoringUnitEmulationEnabled(true); err != nil {
		return fmt.Errorf("enable PMU emulation: %w", err)
	}
	enabled, err := p.PerformanceMonitoringUnitEmulationEnabled()
	if err != nil {
		return fmt.Errorf("read PMU emulation: %w", err)
	}
	if !enabled {
		return fmt.Errorf("PMU emulation setting was not retained")
	}
	return nil
}

var windowsVZFGTSelectorProbe = func(id objc.ID) bool {
	if id == 0 {
		return false
	}
	p := pvz.VZGenericPlatformConfiguration{VZGenericPlatformConfiguration: vz.VZGenericPlatformConfigurationFromID(id)}
	return p.CanSetFineGrainedTrapsEmulationEnabled() && p.CanFineGrainTrapsEmulationEnabled()
}
