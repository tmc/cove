package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/wintransport"
)

type supportBundleOptions struct {
	VM                string
	Out               string
	IncludeScreenshot bool
}

type supportBundleManifest struct {
	CreatedAt         string `json:"created_at"`
	Version           string `json:"version"`
	GOOS              string `json:"goos"`
	GOARCH            string `json:"goarch"`
	VM                string `json:"vm,omitempty"`
	Redacted          bool   `json:"redacted"`
	IncludeScreenshot bool   `json:"include_screenshot,omitempty"`
}

type supportCommandResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Err      error
}

var supportRunCommand = runSupportCommand
var supportCaptureWindowsQEMUImage = captureWindowsQEMUImage

func runSupportCommand(ctx context.Context, args ...string) supportCommandResult {
	exe, err := os.Executable()
	if err != nil {
		return supportCommandResult{ExitCode: -1, Err: err}
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Env = os.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	code := 0
	if err != nil {
		code = -1
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		}
	}
	return supportCommandResult{Stdout: stdout.String(), Stderr: stderr.String(), ExitCode: code, Err: err}
}

func handleSupportCommand(env commandEnv, args []string) error {
	if len(args) == 0 || isHelpArg(args[0]) {
		printSupportUsage(env.Stdout)
		if len(args) == 0 {
			return fmt.Errorf("support: command required")
		}
		return nil
	}
	switch args[0] {
	case "bundle":
		return runSupportBundle(env, args[1:])
	default:
		return fmt.Errorf("unknown support command: %s", args[0])
	}
}

func printSupportUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: cove support <command>

Commands:
  bundle [-vm NAME] [-out PATH]   Create a redacted diagnostics bundle`)
}

func runSupportBundle(env commandEnv, args []string) error {
	return runSupportBundleWithUsage(env, args, "cove support bundle")
}

func runSupportBundleWithUsage(env commandEnv, args []string, usageCommand string) error {
	fs := flag.NewFlagSet("support bundle", flag.ContinueOnError)
	fs.SetOutput(env.Stderr)
	fs.Usage = func() { printSupportBundleUsage(fs.Output(), usageCommand) }
	vm := fs.String("vm", "", "VM name to include VM-specific diagnostics")
	out := fs.String("out", "", "output .tar.gz path")
	includeScreenshot := fs.Bool("include-screenshot", false, "include an unredacted VM screenshot when available")
	if err := parseFlagsOrHelp(fs, args); err != nil {
		if errors.Is(err, errFlagHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: cove support bundle [-vm NAME] [-out PATH]")
	}
	opts := supportBundleOptions{VM: *vm, Out: *out, IncludeScreenshot: *includeScreenshot}
	path, err := createSupportBundle(opts)
	if err != nil {
		return err
	}
	fmt.Fprintf(env.Stdout, "Support bundle written to %s\n", path)
	if opts.IncludeScreenshot {
		fmt.Fprintln(env.Stdout, "Diagnostics are redacted except for the explicitly requested VM screenshot.")
	} else {
		fmt.Fprintln(env.Stdout, "Redacted diagnostics include host readiness, command inventory, trace/log discovery, and recent run metadata.")
	}
	return nil
}

func printSupportBundleUsage(w io.Writer, command string) {
	fmt.Fprintf(w, `Usage: %s [-vm NAME] [-out PATH]

Create a redacted diagnostics archive for support.

The bundle includes host readiness, version/signing data, helper and daemon
status, storage census, recent run and recording metadata, and optional
VM-specific doctor/control diagnostics when -vm is set.

Screenshots are not included by default because they cannot be redacted.

Flags:
  -vm NAME              include diagnostics for a VM
  -out PATH             output .tar.gz path
  -include-screenshot   include an unredacted VM screenshot when available
`, command)
}

func createSupportBundle(opts supportBundleOptions) (string, error) {
	out := opts.Out
	if out == "" {
		out = filepath.Join(os.TempDir(), "cove-support-"+time.Now().UTC().Format("20060102-150405")+".tar.gz")
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return "", fmt.Errorf("support bundle: create output directory: %w", err)
	}
	tmp := out + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return "", fmt.Errorf("support bundle: create: %w", err)
	}
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmp)
		}
	}()
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := writeSupportBundle(tw, opts); err != nil {
		_ = tw.Close()
		_ = gz.Close()
		_ = f.Close()
		return "", err
	}
	if err := tw.Close(); err != nil {
		_ = gz.Close()
		_ = f.Close()
		return "", fmt.Errorf("support bundle: close tar: %w", err)
	}
	if err := gz.Close(); err != nil {
		_ = f.Close()
		return "", fmt.Errorf("support bundle: close gzip: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("support bundle: close file: %w", err)
	}
	if err := os.Rename(tmp, out); err != nil {
		return "", fmt.Errorf("support bundle: rename: %w", err)
	}
	removeTmp = false
	return out, nil
}

func writeSupportBundle(tw *tar.Writer, opts supportBundleOptions) error {
	manifest := supportBundleManifest{
		CreatedAt:         time.Now().UTC().Format(time.RFC3339),
		Version:           versionInfo(),
		GOOS:              runtime.GOOS,
		GOARCH:            runtime.GOARCH,
		VM:                opts.VM,
		Redacted:          !opts.IncludeScreenshot,
		IncludeScreenshot: opts.IncludeScreenshot,
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := supportWriteFile(tw, "manifest.json", append(manifestJSON, '\n')); err != nil {
		return err
	}
	if err := supportWriteFile(tw, "doctor-host.json", supportHostDoctorJSON()); err != nil {
		return err
	}
	if err := supportWriteFile(tw, "version.txt", []byte(versionInfo()+"\n")); err != nil {
		return err
	}
	if err := supportWriteFile(tw, "host.txt", []byte(supportHostSummary())); err != nil {
		return err
	}
	vmDir := ""
	vmMissing := false
	if opts.VM != "" {
		if dir, ok := vmconfig.ExistingPath(opts.VM); ok {
			vmDir = dir
		} else {
			vmMissing = true
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, spec := range supportCommandSpecs(opts.VM, !vmMissing) {
		res := supportRunCommand(ctx, spec.args...)
		body := supportCommandBody(spec.args, res)
		if err := supportWriteFile(tw, spec.path, []byte(redactSupportText(body))); err != nil {
			return err
		}
	}
	if vmMissing {
		body := fmt.Sprintf("no VM named %q under %s\n  list VMs: cove list\n  create a VM: cove up -user <name>\n", opts.VM, vmconfig.BaseDir())
		if err := supportWriteFile(tw, "vm/not-found.txt", []byte(redactSupportText(body))); err != nil {
			return err
		}
	}
	if vmDir != "" && windowsQEMUCTLVM(vmDir) {
		if err := supportWriteQEMUWindowsBundle(tw, vmDir, opts.IncludeScreenshot); err != nil {
			return err
		}
	}
	if vmDir != "" && vmconfig.DetectOSType(vmDir) == "Windows" {
		if err := supportWriteWindowsVZSecuritySummary(tw, vmDir); err != nil {
			return err
		}
	}
	return nil
}

func supportWriteWindowsVZSecuritySummary(tw *tar.Writer, vmDir string) error {
	summary := map[string]any{
		"os": "Windows",
	}
	if ep, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(vmDir)); err == nil {
		summary["hasDisplayEndpoint"] = true
		summary["displayGeneration"] = ep.Generation
		summary["displayTLS"] = strings.HasPrefix(ep.URL, "https://")
	} else {
		summary["hasDisplayEndpoint"] = false
	}
	_, daemonPinErr := wintransport.ReadAgentPin(vmDir, wintransport.AgentRoleDaemon)
	_, userPinErr := wintransport.ReadAgentPin(vmDir, wintransport.AgentRoleUser)
	summary["hasAgentDaemonTLS"] = daemonPinErr == nil
	summary["hasAgentUserTLS"] = userPinErr == nil
	if rot, err := wintransport.ReadRotationRequired(vmDir); err == nil && rot != nil {
		summary["rotationRequired"] = true
		summary["parentVM"] = rot.ParentVM
	} else {
		summary["rotationRequired"] = false
	}
	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return fmt.Errorf("support bundle: marshal windows security summary: %w", err)
	}
	data = append(data, '\n')
	return supportWriteFile(tw, "vm/windows-vz-security.json", []byte(redactSupportText(string(data))))
}

type supportCommandSpec struct {
	path string
	args []string
}

func supportCommandSpecs(vm string, includeVM bool) []supportCommandSpec {
	specs := []supportCommandSpec{
		{"commands/commands.json", []string{"commands", "--json"}},
		{"commands/helper-status.txt", []string{"helper", "status"}},
		{"commands/daemon-status.txt", []string{"daemon", "status"}},
		{"commands/daemon-metrics.txt", []string{"daemon", "metrics", "--json"}},
		{"commands/storage-census.txt", []string{"storage", "census", "-human"}},
		{"commands/runs-list.json", []string{"runs", "list", "--json", "--limit", "20"}},
		{"commands/recording-list.json", []string{"recording", "list", "--json", "--limit", "20"}},
		{"commands/trace-capabilities.json", []string{"trace", "capabilities", "--json"}},
		{"commands/logs-help.txt", []string{"logs", "-h"}},
	}
	if vm != "" && includeVM {
		specs = append(specs,
			supportCommandSpec{"vm/doctor.txt", []string{"doctor", "-vm", vm, "-v"}},
			supportCommandSpec{"vm/ctl-capabilities.txt", []string{"ctl", "-vm", vm, "capabilities"}},
			supportCommandSpec{"vm/ctl-gui-status.txt", []string{"ctl", "-vm", vm, "gui", "status"}},
			supportCommandSpec{"vm/ctl-vnc-status.txt", []string{"ctl", "-vm", vm, "vnc", "status"}},
			supportCommandSpec{"vm/ctl-agent-status.txt", []string{"ctl", "-vm", vm, "agent-status"}},
			supportCommandSpec{"vm/trace-status.txt", []string{"trace", "status", vm}},
		)
	}
	return specs
}

func supportHostDoctorJSON() []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	_ = enc.Encode(collectHostDoctorReport())
	return []byte(redactSupportText(buf.String()))
}

func supportHostSummary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "version: %s\n", versionInfo())
	fmt.Fprintf(&b, "goos: %s\n", runtime.GOOS)
	fmt.Fprintf(&b, "goarch: %s\n", runtime.GOARCH)
	if out, err := hostDoctorRunCommand("sw_vers"); err == nil {
		b.WriteString(redactSupportText(string(out)))
	}
	return b.String()
}

func supportCommandBody(args []string, res supportCommandResult) string {
	var b strings.Builder
	fmt.Fprintf(&b, "$ cove %s\n", strings.Join(args, " "))
	fmt.Fprintf(&b, "exit: %d\n", res.ExitCode)
	if res.Err != nil {
		fmt.Fprintf(&b, "error: %v\n", res.Err)
	}
	if res.Stdout != "" {
		b.WriteString("\nstdout:\n")
		b.WriteString(res.Stdout)
	}
	if res.Stderr != "" {
		b.WriteString("\nstderr:\n")
		b.WriteString(res.Stderr)
	}
	return b.String()
}

func supportWriteFile(tw *tar.Writer, name string, data []byte) error {
	hdr := &tar.Header{
		Name:    name,
		Mode:    0o600,
		Size:    int64(len(data)),
		ModTime: time.Now(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return fmt.Errorf("support bundle: write %s header: %w", name, err)
	}
	if _, err := tw.Write(data); err != nil {
		return fmt.Errorf("support bundle: write %s: %w", name, err)
	}
	return nil
}

func supportWriteQEMUWindowsBundle(tw *tar.Writer, vmDir string, includeScreenshot bool) error {
	qemuDir := filepath.Join(vmDir, "qemu")
	for _, file := range []struct {
		name string
		path string
		json bool
	}{
		{"vm/qemu-metadata.json", filepath.Join(qemuDir, "metadata.json"), true},
		{"vm/qemu-process.json", filepath.Join(qemuDir, "process.json"), true},
		{"vm/qemu-readme.txt", filepath.Join(qemuDir, "README"), false},
	} {
		data, ok, err := supportReadRedactedArtifact(file.path, file.json)
		if err != nil {
			return err
		}
		if ok {
			if err := supportWriteFile(tw, file.name, data); err != nil {
				return err
			}
		}
	}
	if data := supportQEMUWindowsSerialListing(vmDir); len(data) > 0 {
		if err := supportWriteFile(tw, "vm/qemu-serial-files.txt", data); err != nil {
			return err
		}
	}
	if logPath := windowsQEMULogPath(vmDir); logPath != "" {
		var buf bytes.Buffer
		if err := writeLastLogLines(&buf, logPath, defaultLogLines); err != nil && !os.IsNotExist(err) {
			return err
		}
		if buf.Len() > 0 {
			if err := supportWriteFile(tw, "vm/qemu-serial-tail.txt", []byte(redactSupportText(buf.String()))); err != nil {
				return err
			}
		}
	}
	if err := supportWriteQEMUWindowsStatus(tw, vmDir); err != nil {
		return err
	}
	if err := supportWriteQEMUWindowsScreenshot(tw, vmDir, includeScreenshot); err != nil {
		return err
	}
	return nil
}

func supportWriteQEMUWindowsStatus(tw *tar.Writer, vmDir string) error {
	status := readWindowsQEMUCTLStatus(vmDir)
	raw, err := json.Marshal(status)
	if err != nil {
		return fmt.Errorf("support bundle: marshal qemu status: %w", err)
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return fmt.Errorf("support bundle: decode qemu status: %w", err)
	}
	v = redactSupportJSONValue(v)
	if m, ok := v.(map[string]any); ok && status.VNCAuth != "" {
		m["vncAuth"] = status.VNCAuth
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("support bundle: marshal qemu status: %w", err)
	}
	data = append(data, '\n')
	return supportWriteFile(tw, "vm/qemu-status.json", []byte(redactSupportText(string(data))))
}

func supportWriteQEMUWindowsScreenshot(tw *tar.Writer, vmDir string, include bool) error {
	if !include {
		msg := "qemu screenshot not included because screenshots cannot be redacted; rerun support bundle with -include-screenshot to include one\n"
		return supportWriteFile(tw, "vm/qemu-screenshot.txt", []byte(msg))
	}
	img, err := supportCaptureWindowsQEMUImage(vmDir)
	if err != nil {
		msg := fmt.Sprintf("qemu screenshot unavailable: %v\n", err)
		return supportWriteFile(tw, "vm/qemu-screenshot-error.txt", []byte(redactSupportText(msg)))
	}
	data, err := encodeWindowsQEMUImage(img, "png")
	if err != nil {
		return fmt.Errorf("support bundle: encode qemu screenshot: %w", err)
	}
	return supportWriteFile(tw, "vm/qemu-screenshot.png", data)
}

func supportReadRedactedArtifact(path string, jsonFile bool) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("support bundle: read %s: %w", path, err)
	}
	if !jsonFile {
		return []byte(redactSupportText(string(data))), true, nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return []byte(redactSupportText(string(data))), true, nil
	}
	v = redactSupportJSONValue(v)
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, false, fmt.Errorf("support bundle: marshal redacted %s: %w", path, err)
	}
	out = append(out, '\n')
	return []byte(redactSupportText(string(out))), true, nil
}

func redactSupportJSONValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			if supportSecretKey(k) {
				x[k] = "REDACTED"
				continue
			}
			x[k] = redactSupportJSONValue(v)
		}
		return x
	case []any:
		for i, v := range x {
			x[i] = redactSupportJSONValue(v)
		}
		return x
	case string:
		return redactSupportText(x)
	default:
		return x
	}
}

func supportSecretKey(key string) bool {
	key = strings.ToLower(key)
	return strings.Contains(key, "password") ||
		strings.Contains(key, "token") ||
		strings.Contains(key, "secret") ||
		strings.Contains(key, "auth") ||
		strings.Contains(key, "private") ||
		strings.Contains(key, "push_url")
}

func supportQEMUWindowsSerialListing(vmDir string) []byte {
	qemuDir := filepath.Join(vmDir, "qemu")
	seen := map[string]bool{}
	var paths []string
	if path := windowsQEMULogPath(vmDir); path != "" {
		paths = append(paths, path)
	}
	if matches, err := filepath.Glob(filepath.Join(qemuDir, "serial*.log")); err == nil {
		paths = append(paths, matches...)
	}
	sort.Strings(paths)

	var b strings.Builder
	for _, path := range paths {
		if seen[path] {
			continue
		}
		seen[path] = true
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			continue
		}
		name := filepath.Base(path)
		if filepath.Dir(path) != qemuDir {
			name = redactSupportText(path)
		}
		fmt.Fprintf(&b, "%s\t%d\t%s\n", name, info.Size(), info.ModTime().UTC().Format(time.RFC3339))
	}
	return []byte(b.String())
}

var supportRedactors = []*regexp.Regexp{
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/=-]+`),
	regexp.MustCompile(`(?i)\b(pass|password|token|secret|auth_token)(["'=:\s]+)([^\s,"']+)`),
	regexp.MustCompile(`/Users/[^/\s"']+(?:/[^\s"']*)?`),
}

func redactSupportText(s string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		s = strings.ReplaceAll(s, home, "$HOME")
	}
	if user := os.Getenv("USER"); user != "" {
		s = strings.ReplaceAll(s, user, "$USER")
	}
	s = wintransport.RedactText(s)
	s = supportRedactors[2].ReplaceAllString(s, "$HOME")
	return s
}
