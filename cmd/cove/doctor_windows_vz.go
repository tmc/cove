package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/cove/internal/vmrun"
)

var errDoctorWindowsVZFailed = errors.New("windows-vz readiness failed")

type windowsVZDoctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type windowsVZDoctorReport struct {
	OK            bool                   `json:"ok"`
	Status        string                 `json:"status"`
	QEMURerunHint string                 `json:"qemu_rerun_hint"`
	Checks        []windowsVZDoctorCheck `json:"checks"`
}

func handleDoctorWindowsVZ(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("doctor windows-vz", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { printDoctorWindowsVZUsage(fs.Output()) }
	asJSON := fs.Bool("json", false, "emit machine-readable JSON")
	if err := parseFlagsOrHelp(fs, args); err != nil {
		if errors.Is(err, errFlagHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: cove doctor windows-vz [-json]")
	}
	report := collectWindowsVZDoctorReport()
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else if err := writeWindowsVZDoctorReport(w, report); err != nil {
		return err
	}
	if !report.OK {
		return errDoctorWindowsVZFailed
	}
	return nil
}

func printDoctorWindowsVZUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: cove doctor windows-vz [-json]

Check whether this Mac meets the experimental Apple Virtualization.framework
Windows ARM64 backend prerequisites.

Checks:
  host                               macOS on Apple Silicon
  sip                                host System Integrity Protection status
  macos-version                      macOS version and build
  virtualization-entitlement         com.apple.security.virtualization entitlement
  private-virtualization-entitlement diagnostic com.apple.private.virtualization status
  code-signature                     binary signing authority (Developer ID vs ad-hoc)
  pmu-emulation-selector             private PMU emulation selector availability and validation
  fgt-emulation-selector             optional fine-grained traps selector availability
  tpm-secure-boot                    virtual TPM 2.0 and UEFI Secure Boot support gap
  gop-shim                           Windows GOP EFI shim availability
  esd2iso                            optional ESD-to-ISO conversion toolchain
  aqua-session                       console session for the Cove display window

Flags:
  -json                              emit machine-readable JSON`)
}

func collectWindowsVZDoctorReport() windowsVZDoctorReport {
	cap := probeWindowsVZPMUCapability(vz.NewVZGenericPlatformConfiguration())
	esdCheck := qemuDoctorESD2ISOCheck()
	aquaCheck := qemuDoctorAquaSessionCheck()
	if aquaCheck.Status != "pass" {
		aquaCheck.Message = "Aqua session unavailable or unknown. Run cove vz-display -vm <name> from the logged-in macOS desktop."
	}

	checks := []windowsVZDoctorCheck{
		windowsVZDoctorHostCheck(),
		windowsVZDoctorSIPCheck(),
		windowsVZDoctorMacOSCheck(),
		windowsVZDoctorEntitlementCheck(cap),
		windowsVZDoctorPrivateEntitlementCheck(cap),
		windowsVZDoctorCodeSignCheck(),
		windowsVZDoctorPMUSelectorCheck(cap),
		windowsVZDoctorFGTSelectorCheck(cap),
		windowsVZDoctorTPMSecureBootCheck(),
		windowsVZDoctorGOPShimCheck(),
		{Name: esdCheck.Name, Status: esdCheck.Status, Message: esdCheck.Message},
		{Name: aquaCheck.Name, Status: aquaCheck.Status, Message: aquaCheck.Message},
	}

	status := "pass"
	ok := true
	for _, check := range checks {
		switch check.Status {
		case "fail":
			status = "fail"
			ok = false
		case "warn":
			if status == "pass" {
				status = "warn"
			}
		}
	}
	return windowsVZDoctorReport{
		OK:            ok,
		Status:        status,
		QEMURerunHint: windowsQEMURerunHint("up", vmrun.RunConfig{}, vmrun.HostConfig{}),
		Checks:        checks,
	}
}

func writeWindowsVZDoctorReport(w io.Writer, report windowsVZDoctorReport) error {
	fmt.Fprintf(w, "Windows VZ readiness (experimental): %s\n", report.Status)
	for _, check := range report.Checks {
		fmt.Fprintf(w, "  %s  %s: %s\n", strings.ToUpper(check.Status), check.Name, check.Message)
	}
	if !report.OK {
		fmt.Fprintln(w)
		fmt.Fprintf(w, "Native Windows VZ does not fall back to qemu. For the supported QEMU/HVF backend, run: %s -iso <path> -user <name>\n", report.QEMURerunHint)
	}
	return nil
}

func windowsVZDoctorSIPCheck() windowsVZDoctorCheck {
	out, err := windowsVZSIPProbe()
	if err != nil {
		return windowsVZDoctorCheck{"sip", "info", "System Integrity Protection status unavailable"}
	}
	status := parseSIPStatus(out)
	switch status.State {
	case "enabled":
		return windowsVZDoctorCheck{"sip", "pass", "System Integrity Protection enabled (stock SIP)"}
	case "custom":
		return windowsVZDoctorCheck{"sip", "warn", status.Summary + " (stock SIP qualification requires enabled SIP; do not weaken host security)"}
	case "disabled":
		return windowsVZDoctorCheck{"sip", "warn", status.Summary + " (stock SIP qualification requires enabled SIP)"}
	default:
		return windowsVZDoctorCheck{"sip", "info", status.Summary}
	}
}

func windowsVZDoctorHostCheck() windowsVZDoctorCheck {
	if runtime.GOOS != "darwin" {
		return windowsVZDoctorCheck{"host", "fail", "Windows VZ backend requires macOS"}
	}
	if runtime.GOARCH != "arm64" {
		return windowsVZDoctorCheck{"host", "fail", "Windows VZ backend requires Apple Silicon"}
	}
	return windowsVZDoctorCheck{"host", "pass", "running on darwin/arm64"}
}

func windowsVZDoctorMacOSCheck() windowsVZDoctorCheck {
	raw, build, err := windowsVZMacOSVersionProbe()
	if err != nil {
		return windowsVZDoctorCheck{"macos-version", "warn", "could not read macOS version: " + err.Error()}
	}
	ver, err := parseMacOSVersion(raw)
	if err != nil {
		return windowsVZDoctorCheck{"macos-version", "warn", err.Error()}
	}
	ver.Build = build
	if ver.Major < windowsVZMinMacOSMajor {
		return windowsVZDoctorCheck{
			"macos-version",
			"fail",
			fmt.Sprintf("macOS %s is below minimum macOS %d for Apple VZ Windows ARM64; use QEMU/HVF backend", ver.String(), windowsVZMinMacOSMajor),
		}
	}
	return windowsVZDoctorCheck{
		"macos-version",
		"pass",
		fmt.Sprintf("%s (tested baseline %s (%s))", ver.String(), windowsVZTestedMacOS, windowsVZTestedMacOSBuild),
	}
}

func windowsVZDoctorCodeSignCheck() windowsVZDoctorCheck {
	info, err := windowsVZCodeSignProbe()
	if err != nil && info.Kind == "unknown" {
		return windowsVZDoctorCheck{"code-signature", "info", fmt.Sprintf("could not inspect binary signature: %v", err)}
	}
	switch info.Kind {
	case "developer-id":
		return windowsVZDoctorCheck{"code-signature", "pass", info.Authority}
	case "adhoc":
		return windowsVZDoctorCheck{"code-signature", "info", "ad-hoc signed (local development only; release qualification requires Developer ID signing and notarization)"}
	case "signed":
		return windowsVZDoctorCheck{"code-signature", "info", info.Authority}
	case "unsigned":
		return windowsVZDoctorCheck{"code-signature", "warn", "binary is unsigned; codesign -s - -f --entitlements cmd/cove/vz.entitlements ./cove"}
	default:
		return windowsVZDoctorCheck{"code-signature", "info", "signature authority unavailable"}
	}
}

func windowsVZDoctorEntitlementCheck(cap windowsVZPMUCapability) windowsVZDoctorCheck {
	if cap.EntitlementProbeErr != nil {
		return windowsVZDoctorCheck{"virtualization-entitlement", "warn", fmt.Sprintf("could not inspect process entitlements: %v", cap.EntitlementProbeErr)}
	}
	if !cap.VirtualizationEntitlement {
		return windowsVZDoctorCheck{"virtualization-entitlement", "fail", "missing com.apple.security.virtualization; codesign -s - -f --entitlements cmd/cove/vz.entitlements ./cove"}
	}
	return windowsVZDoctorCheck{"virtualization-entitlement", "pass", "com.apple.security.virtualization present"}
}

func windowsVZDoctorPrivateEntitlementCheck(cap windowsVZPMUCapability) windowsVZDoctorCheck {
	if cap.EntitlementProbeErr != nil {
		return windowsVZDoctorCheck{"private-virtualization-entitlement", "info", fmt.Sprintf("could not inspect process entitlements: %v", cap.EntitlementProbeErr)}
	}
	if cap.PrivateVirtualization {
		return windowsVZDoctorCheck{"private-virtualization-entitlement", "pass", "com.apple.private.virtualization present"}
	}
	return windowsVZDoctorCheck{"private-virtualization-entitlement", "info", "com.apple.private.virtualization absent (Apple-restricted; VirtIO graphics and serial remain default)"}
}

func windowsVZDoctorPMUSelectorCheck(cap windowsVZPMUCapability) windowsVZDoctorCheck {
	if !cap.SelectorAvailable {
		return windowsVZDoctorCheck{"pmu-emulation-selector", "fail", "private PMU emulation selector unavailable on this macOS build"}
	}
	if cap.PMUValidateErr != nil {
		return windowsVZDoctorCheck{"pmu-emulation-selector", "fail", fmt.Sprintf("private PMU emulation selector validation failed: %v", cap.PMUValidateErr)}
	}
	return windowsVZDoctorCheck{"pmu-emulation-selector", "pass", "private PMU emulation selector available and validated"}
}

func windowsVZDoctorFGTSelectorCheck(cap windowsVZPMUCapability) windowsVZDoctorCheck {
	if cap.FGTSelectorAvailable {
		return windowsVZDoctorCheck{"fgt-emulation-selector", "pass", "fine-grained traps emulation selector available"}
	}
	return windowsVZDoctorCheck{"fgt-emulation-selector", "info", "fine-grained traps emulation selector unavailable (optional)"}
}

func windowsVZDoctorTPMSecureBootCheck() windowsVZDoctorCheck {
	return windowsVZDoctorCheck{
		"tpm-secure-boot",
		"info",
		"Apple Virtualization.framework exposes no virtual TPM 2.0 or UEFI Secure Boot; Windows 11 requires installer bypass and is not Microsoft-supported under this configuration",
	}
}

func windowsVZDoctorGOPShimCheck() windowsVZDoctorCheck {
	if explicit := strings.TrimSpace(os.Getenv("COVE_WINDOWS_GOP_SHIM")); explicit != "" {
		if info, err := os.Stat(explicit); err != nil || info.IsDir() || info.Size() == 0 {
			return windowsVZDoctorCheck{"gop-shim", "fail", fmt.Sprintf("COVE_WINDOWS_GOP_SHIM=%q is missing or empty", explicit)}
		}
		return windowsVZDoctorCheck{"gop-shim", "pass", explicit}
	}
	if shim := defaultWindowsGOPShimPath(); shim != "" {
		return windowsVZDoctorCheck{"gop-shim", "pass", shim}
	}
	return windowsVZDoctorCheck{"gop-shim", "warn", "no Windows GOP shim found (set COVE_WINDOWS_GOP_SHIM or place INSTALLED.EFI in cove cache)"}
}
