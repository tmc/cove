package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/tmc/cove/internal/vmconfig"
	winsetup "github.com/tmc/cove/internal/windows"
)

var errDoctorWindowsFailed = errors.New("windows readiness failed")

const (
	windowsRecommendedFreeBytes = 72 * 1024 * 1024 * 1024
	windowsMinimumFreeBytes     = 40 * 1024 * 1024 * 1024
)

type windowsDoctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

type windowsDoctorReport struct {
	OK                 bool                 `json:"ok"`
	Status             string               `json:"status"`
	RequestedBackend   string               `json:"requested_backend"`
	RecommendedBackend string               `json:"recommended_backend"`
	Checks             []windowsDoctorCheck `json:"checks"`
}

func handleDoctorWindows(args []string, w io.Writer) error {
	fs := flag.NewFlagSet("doctor windows", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { printDoctorWindowsUsage(fs.Output()) }
	asJSON := fs.Bool("json", false, "emit machine-readable JSON")
	backend := fs.String("backend", "auto", "backend to validate: auto, qemu, or vz")
	vm := fs.String("vm", "", "optional VM name to inspect disk space and setup state")
	media := fs.String("iso", "", "optional Windows ARM64 ISO/ESD/DMG path to verify")
	if err := parseFlagsOrHelp(fs, args); err != nil {
		if errors.Is(err, errFlagHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: cove doctor windows [-backend auto|qemu|vz] [-vm name] [-iso path] [-json]")
	}
	mode := strings.ToLower(strings.TrimSpace(*backend))
	if mode != "auto" && mode != "qemu" && mode != "vz" {
		return fmt.Errorf("invalid -backend %q (must be auto, qemu, or vz)", *backend)
	}

	report := collectWindowsDoctorReport(mode, strings.TrimSpace(*vm), strings.TrimSpace(*media))
	if *asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else if err := writeWindowsDoctorReport(w, report); err != nil {
		return err
	}
	if !report.OK {
		return errDoctorWindowsFailed
	}
	return nil
}

func printDoctorWindowsUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: cove doctor windows [-backend auto|qemu|vz] [-vm name] [-iso path] [-json]

Check host, backend, disk space, media, and prebuilt Windows ARM64 guest tools
readiness for Windows 11 VMs.

Backends:
  qemu    QEMU/HVF (default, Beta, recommended)
  vz      Apple Virtualization.framework (opt-in, experimental)
  auto    Inspect both backends; require QEMU/HVF readiness and report VZ status

Flags:
  -backend   backend to validate (default "auto")
  -vm        optional VM name to inspect disk space and resumable setup state
  -iso       optional local Windows ARM64 ISO/ESD/DMG path to verify
  -json      emit machine-readable JSON`)
}

func collectWindowsDoctorReport(backendMode, vmNameArg, mediaPath string) windowsDoctorReport {
	var checks []windowsDoctorCheck

	hostCheck := windowsVZDoctorHostCheck()
	checks = append(checks, windowsDoctorCheck{Name: hostCheck.Name, Status: hostCheck.Status, Message: hostCheck.Message})
	macOSCheck := windowsVZDoctorMacOSCheck()
	checks = append(checks, windowsDoctorCheck{Name: macOSCheck.Name, Status: macOSCheck.Status, Message: macOSCheck.Message})
	sipCheck := windowsVZDoctorSIPCheck()
	checks = append(checks, windowsDoctorCheck{Name: sipCheck.Name, Status: sipCheck.Status, Message: sipCheck.Message})

	checks = append(checks, windowsDoctorCheck{
		Name:    "backend-policy",
		Status:  "info",
		Message: "QEMU/HVF (-windows-backend qemu) is the default recommended backend; Apple VZ (-windows-backend vz) is opt-in until qualified",
	})

	if backendMode == "auto" || backendMode == "qemu" {
		qReport := collectQEMUDoctorReport()
		status := "pass"
		msg := "QEMU/HVF prerequisites satisfied"
		if !qReport.OK {
			status = "fail"
			msg = summarizeQEMUDoctorFailures(qReport)
		} else if qReport.Status == "warn" {
			status = "warn"
			msg = "QEMU/HVF ready with warnings (run 'cove doctor qemu' for details)"
		}
		checks = append(checks, windowsDoctorCheck{Name: "qemu-backend", Status: status, Message: msg})
	}

	if backendMode == "auto" || backendMode == "vz" {
		vzReport := collectWindowsVZDoctorReport()
		status := "pass"
		msg := "Apple VZ prerequisites satisfied (opt-in experimental)"
		if !vzReport.OK {
			if backendMode == "vz" {
				status = "fail"
			} else {
				status = "info"
			}
			msg = summarizeVZDoctorFailures(vzReport)
		} else if vzReport.Status == "warn" {
			if backendMode == "vz" {
				status = "warn"
			} else {
				status = "info"
			}
			msg = "Apple VZ available with warnings (run 'cove doctor windows-vz' for details)"
		}
		checks = append(checks, windowsDoctorCheck{Name: "vz-backend", Status: status, Message: msg})
	}

	probeDir := vmconfig.BaseDir()
	if vmNameArg != "" {
		probeDir = vmconfig.Path(vmNameArg)
	}
	checks = append(checks, windowsDoctorDiskSpaceCheck(probeDir))
	checks = append(checks, windowsDoctorGuestToolsCheck(backendMode))
	checks = append(checks, windowsDoctorMediaCheck(backendMode, mediaPath))
	checks = append(checks, windowsDoctorCheck{
		Name:    "redistribution",
		Status:  "info",
		Message: "Windows 11 media and VB-CABLE are not bundled; supply licensed media or fetch from Microsoft and accept Microsoft license terms",
	})

	if vmNameArg != "" {
		if st, err := winsetup.LoadSetupState(probeDir); err == nil {
			next, pending := st.NextPendingPhase()
			if pending {
				checks = append(checks, windowsDoctorCheck{
					Name:    "setup-state",
					Status:  "warn",
					Message: fmt.Sprintf("resumable setup in progress (backend=%s, next phase=%s); rerun 'cove up -windows -vm %s' to resume", st.Backend, next, vmNameArg),
				})
			} else {
				checks = append(checks, windowsDoctorCheck{
					Name:    "setup-state",
					Status:  "pass",
					Message: fmt.Sprintf("setup complete (backend=%s)", st.Backend),
				})
			}
		}
	}

	status := "pass"
	ok := true
	for _, c := range checks {
		switch c.Status {
		case "fail":
			status = "fail"
			ok = false
		case "warn":
			if status == "pass" {
				status = "warn"
			}
		}
	}

	return windowsDoctorReport{
		OK:                 ok,
		Status:             status,
		RequestedBackend:   backendMode,
		RecommendedBackend: "qemu",
		Checks:             checks,
	}
}

func summarizeQEMUDoctorFailures(r qemuDoctorReport) string {
	var failed []string
	for _, c := range r.Checks {
		if c.Status == "fail" {
			failed = append(failed, c.Name+": "+c.Message)
		}
	}
	if len(failed) == 0 {
		return "QEMU/HVF check failed (run 'cove doctor qemu')"
	}
	return strings.Join(failed, "; ")
}

func summarizeVZDoctorFailures(r windowsVZDoctorReport) string {
	var failed []string
	for _, c := range r.Checks {
		if c.Status == "fail" {
			failed = append(failed, c.Name+": "+c.Message)
		}
	}
	if len(failed) == 0 {
		return "Apple VZ check failed (run 'cove doctor windows-vz')"
	}
	return strings.Join(failed, "; ")
}

func windowsDoctorDiskSpaceCheck(dir string) windowsDoctorCheck {
	check, err := winsetup.CheckDiskSpace(dir, windowsRecommendedFreeBytes)
	availGiB := float64(check.AvailableBytes) / (1024 * 1024 * 1024)
	if err == nil {
		return windowsDoctorCheck{
			Name:    "disk-space",
			Status:  "pass",
			Message: fmt.Sprintf("%.1f GiB free on %s (>= 72 GiB recommended)", availGiB, check.Path),
		}
	}
	if check.AvailableBytes >= windowsMinimumFreeBytes {
		return windowsDoctorCheck{
			Name:    "disk-space",
			Status:  "warn",
			Message: fmt.Sprintf("%.1f GiB free on %s (72 GiB recommended for install and staging)", availGiB, check.Path),
		}
	}
	if check.AvailableBytes == 0 {
		return windowsDoctorCheck{
			Name:    "disk-space",
			Status:  "warn",
			Message: fmt.Sprintf("could not check disk space on %s: %v", dir, err),
		}
	}
	return windowsDoctorCheck{
		Name:    "disk-space",
		Status:  "fail",
		Message: fmt.Sprintf("%.1f GiB free on %s (minimum 40 GiB required)", availGiB, check.Path),
	}
}

func windowsDoctorGuestToolsCheck(backendMode string) windowsDoctorCheck {
	exe, _ := os.Executable()
	resolved, err := winsetup.ResolveTools(winsetup.ToolResolveOptions{
		ExecutablePath: exe,
		CacheDir:       vmconfig.CacheDir(),
		StateDir:       vmconfig.StateDir(),
	})
	if err != nil {
		return windowsDoctorCheck{
			Name:    "guest-tools",
			Status:  "fail",
			Message: fmt.Sprintf("windows guest tools verification failed: %v", err),
		}
	}
	var present []string
	var missing []string
	checkItem := func(name, path string) {
		if path != "" {
			present = append(present, name)
		} else {
			missing = append(missing, name)
		}
	}
	checkItem("vz-agent.exe", resolved.Agent)
	checkItem("cove-screen.exe", resolved.Screen)
	checkItem("cove-audio.exe", resolved.Audio)
	if backendMode == "vz" || backendMode == "auto" {
		checkItem("INSTALLED.EFI", resolved.Shim)
	}
	if len(missing) == 0 {
		ver := "unversioned"
		if resolved.Manifest != nil {
			ver = resolved.Manifest.Version
		}
		return windowsDoctorCheck{
			Name:    "guest-tools",
			Status:  "pass",
			Message: fmt.Sprintf("prebuilt ARM64 tools ready (%s, %s): %s", ver, resolved.SourceDir, strings.Join(present, ", ")),
		}
	}
	if len(present) > 0 {
		return windowsDoctorCheck{
			Name:    "guest-tools",
			Status:  "warn",
			Message: fmt.Sprintf("prebuilt tools partial (present: %s; missing: %s); set COVE_WINDOWS_TOOLS_DIR or install release tools bundle", strings.Join(present, ", "), strings.Join(missing, ", ")),
		}
	}
	return windowsDoctorCheck{
		Name:    "guest-tools",
		Status:  "warn",
		Message: fmt.Sprintf("no prebuilt Windows ARM64 guest tools found (missing: %s); install tools bundle or set COVE_WINDOWS_TOOLS_DIR", strings.Join(missing, ", ")),
	}
}

func windowsDoctorMediaCheck(backendMode, mediaPath string) windowsDoctorCheck {
	if mediaPath != "" {
		v, err := winsetup.VerifyMedia(mediaPath, winsetup.MediaVerifyOptions{})
		if err != nil {
			return windowsDoctorCheck{
				Name:    "windows-media",
				Status:  "fail",
				Message: err.Error(),
			}
		}
		return windowsDoctorCheck{
			Name:    "windows-media",
			Status:  "pass",
			Message: fmt.Sprintf("verified %s (%s, %.2f GiB)", v.Path, v.Kind, float64(v.Size)/(1024*1024*1024)),
		}
	}
	_, wimErr := exec.LookPath("wimlib-imagex")
	if backendMode == "vz" && wimErr != nil {
		return windowsDoctorCheck{
			Name:    "windows-media",
			Status:  "warn",
			Message: "wimlib-imagex not found in PATH (required for VZ direct ESD/ISO preparation; brew install wimlib)",
		}
	}
	if wimErr == nil {
		return windowsDoctorCheck{
			Name:    "windows-media",
			Status:  "pass",
			Message: "wimlib-imagex available for Windows media preparation",
		}
	}
	return windowsDoctorCheck{
		Name:    "windows-media",
		Status:  "info",
		Message: "pass -iso <path> to verify local Windows 11 ARM64 media, or let 'cove up -windows' fetch official Microsoft ESD",
	}
}

func writeWindowsDoctorReport(w io.Writer, report windowsDoctorReport) error {
	fmt.Fprintf(w, "Windows readiness (backend=%s, recommended=%s): %s\n", report.RequestedBackend, report.RecommendedBackend, report.Status)
	for _, c := range report.Checks {
		fmt.Fprintf(w, "  %-4s  %s: %s\n", strings.ToUpper(c.Status), c.Name, c.Message)
	}
	if !report.OK {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "For single-command setup after fixing failures, run:")
		fmt.Fprintln(w, "  cove up -windows -vm win11")
	}
	return nil
}
