// ctl_ready.go - "ctl ready" subcommand: pluggable readiness probes.
//
// agent-ping answers whether the guest agent process is alive. Orchestrators
// often need to know whether the *environment* is ready: Xcode CLI tools, Go,
// Homebrew, etc. The ready command runs a set of named checks via the agent
// and reports per-check pass/fail.
//
// Checks are implemented host-side: each check is one agent-exec RPC against
// a small command (typically "which <tool>" or a tool-specific "version"
// invocation). The set of built-in checks is defined in readyChecks below;
// any name not in the map is treated as a generic "which <name>" probe so
// callers can pass arbitrary tool names without code changes.

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmc/cove/internal/termfilter"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

// readyExitOK, readyExitFailed, and readyExitUnreachable are the documented
// exit codes for "ctl ready". They mirror common health-check conventions.
const (
	readyExitOK          = 0
	readyExitFailed      = 1
	readyExitUnreachable = 2
)

// readyCheck describes a single readiness probe.
//
// Args is the command run inside the guest via agent-exec. A check passes
// when the command exits 0. Detail is taken from stdout (preferred) or
// stderr so the caller sees something useful (e.g. "go version go1.22.0").
type readyCheck struct {
	Name string
	Args []string
}

// readyChecks is the registry of built-in checks. Names are stable; new
// checks may be added freely. Custom names not in this map fall back to
// "which <name>" via genericReadyCheck.
var readyChecks = map[string]readyCheck{
	"agent-ping": {Name: "agent-ping", Args: []string{"true"}},
	"can-exec":   {Name: "can-exec", Args: []string{"echo", "hi"}},
	"xcode-cli":  {Name: "xcode-cli", Args: []string{"xcode-select", "-p"}},
	"go":         {Name: "go", Args: []string{"go", "version"}},
	"homebrew":   {Name: "homebrew", Args: []string{"which", "brew"}},
	"node":       {Name: "node", Args: []string{"which", "node"}},
	"docker":     {Name: "docker", Args: []string{"which", "docker"}},
}

const readyCheckSharedFolders = "shared-folders"

// genericReadyCheck returns a "which <name>" probe for an unknown check name.
func genericReadyCheck(name string) readyCheck {
	return readyCheck{Name: name, Args: []string{"which", name}}
}

// readyResult is the outcome of a single check. Detail is the first non-empty
// of stdout, stderr, or an exit-status string, trimmed.
type readyResult struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// readyReport is the machine-readable output of "ctl ready".
type readyReport struct {
	Agent  string        `json:"agent"`
	Mode   string        `json:"mode"`
	Checks []readyResult `json:"checks"`
}

// parseReadyArgs parses "ctl ready" flags. Recognized flags:
//
//	--require name1,name2  comma-separated list of checks; default agent-ping,can-exec
//	--json                 emit machine-readable JSON instead of text
//	--timeout duration     per-check timeout (default 10s)
//	--daemon               run checks via the root daemon agent (default: user session)
func parseReadyArgs(args []string) (names []string, asJSON bool, timeout time.Duration, useDaemon bool, err error) {
	fs := flag.NewFlagSet("ready", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	require := fs.String("require", "", "comma-separated list of checks to run")
	jsonOut := fs.Bool("json", false, "emit JSON output")
	to := fs.Duration("timeout", 10*time.Second, "per-check timeout")
	daemon := fs.Bool("daemon", false, "run checks via the root daemon agent")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			printReadyUsage(os.Stdout)
		}
		return nil, false, 0, false, err
	}
	if fs.NArg() != 0 {
		return nil, false, 0, false, fmt.Errorf("ready: unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	names = parseRequireList(*require)
	if len(names) == 0 {
		names = []string{"agent-ping", "can-exec"}
	}
	return names, *jsonOut, *to, *daemon, nil
}

func printReadyUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: cove ctl ready [--require name1,name2] [--json] [--timeout D] [--daemon]

Run readiness checks through the guest agent. Exit codes are 0 when all checks
pass, 1 when at least one reachable-agent check fails, and 2 when the agent is
unreachable.

Built-in checks: agent-ping, can-exec, xcode-cli, go, homebrew, node, docker,
shared-folders.`)
}

// parseRequireList splits "a,b,,c" into ["a","b","c"], trimming whitespace
// and dropping empty entries. Order is preserved; duplicates are kept so
// callers see what they asked for.
func parseRequireList(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}

// readyExitCode maps an agent-reachable flag and per-check results to a process
// exit code: 0 all pass, 1 some failed, 2 agent unreachable.
func readyExitCode(agentOK bool, results []readyResult) int {
	if !agentOK {
		return readyExitUnreachable
	}
	for _, r := range results {
		if !r.OK {
			return readyExitFailed
		}
	}
	return readyExitOK
}

// resolveReadyCheck returns the check definition for a name, falling back to
// a generic "which <name>" probe if the name is not registered.
func resolveReadyCheck(name string) readyCheck {
	if c, ok := readyChecks[name]; ok {
		return c
	}
	return genericReadyCheck(name)
}

// ctlReady runs the named readiness checks and reports the result. It always
// calls os.Exit with one of readyExitOK, readyExitFailed, readyExitUnreachable.
func ctlReady(sock string, args []string) error {
	names, asJSON, timeout, useDaemon, err := parseReadyArgs(args)
	if err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	// Probe agent-ping once up front so we can distinguish "agent unreachable"
	// (exit 2) from "checks failed" (exit 1). agent-ping is cheap and idempotent.
	agentOK, agentDetail := probeAgentPing(sock, timeout)

	results := make([]readyResult, 0, len(names))
	if !agentOK {
		// Mark every requested check as unreachable so the caller sees what
		// would have run; do not actually dispatch RPCs.
		for _, n := range names {
			results = append(results, readyResult{Name: n, OK: false, Detail: agentDetail})
		}
	} else {
		for _, n := range names {
			if n == "agent-ping" {
				// Short-circuit the redundant exec; we already pinged.
				results = append(results, readyResult{Name: n, OK: true})
				continue
			}
			if n == readyCheckSharedFolders {
				results = append(results, runSharedFoldersReadyCheck(sock, timeout))
				continue
			}
			results = append(results, runReadyCheck(sock, resolveReadyCheck(n), timeout, useDaemon))
		}
	}

	report := readyReport{Agent: agentStatus(agentOK), Mode: readyMode(useDaemon), Checks: results}
	if asJSON {
		printReadyJSON(report)
	} else {
		printReadyText(report)
	}

	os.Exit(readyExitCode(agentOK, results))
	return nil // unreachable
}

func ctlReadyWindowsQEMU(vmDir string, args []string) error {
	names, asJSON, timeout, useDaemon, err := parseReadyArgs(args)
	if err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	agentOK, agentDetail := probeWindowsQEMUReadyAgent(vmDir, timeout, useDaemon)
	results := make([]readyResult, 0, len(names))
	if !agentOK {
		for _, n := range names {
			results = append(results, readyResult{Name: n, OK: false, Detail: agentDetail})
		}
	} else {
		for _, n := range names {
			if n == "agent-ping" {
				results = append(results, readyResult{Name: n, OK: true})
				continue
			}
			results = append(results, runWindowsQEMUReadyCheck(vmDir, resolveWindowsQEMUReadyCheck(n), timeout, useDaemon))
		}
	}

	report := readyReport{Agent: agentStatus(agentOK), Mode: readyMode(useDaemon), Checks: results}
	if asJSON {
		printReadyJSON(report)
	} else {
		printReadyText(report)
	}
	os.Exit(readyExitCode(agentOK, results))
	return nil
}

func probeWindowsQEMUReadyAgent(vmDir string, timeout time.Duration, useDaemon bool) (bool, string) {
	if useDaemon {
		if _, err := qemuAgentPing(qemuAgentAddressForVMDir(vmDir), timeout); err != nil {
			return false, "agent-ping: " + err.Error()
		}
		return true, ""
	}
	stdout, stderr, exitCode, err := qemuUserAgentExec(qemuUserAgentAddressForVMDir(vmDir), []string{"cmd.exe", "/c", "echo ok"}, nil, timeout)
	if err != nil {
		return false, "agent-ping: " + err.Error()
	}
	if exitCode != 0 || strings.TrimSpace(stdout) != "ok" {
		return false, "agent-ping: " + pickReadyDetail(stdout, stderr, int(exitCode))
	}
	return true, ""
}

func resolveWindowsQEMUReadyCheck(name string) readyCheck {
	switch name {
	case "agent-ping":
		return readyCheck{Name: name, Args: nil}
	case "can-exec":
		return readyCheck{Name: name, Args: []string{"cmd.exe", "/c", "echo hi"}}
	case "go":
		return readyCheck{Name: name, Args: []string{"go", "version"}}
	case "node", "docker":
		return readyCheck{Name: name, Args: []string{"cmd.exe", "/c", "where " + name}}
	case "homebrew", "xcode-cli":
		return readyCheck{Name: name, Args: []string{"cmd.exe", "/c", "echo not applicable on Windows && exit /b 1"}}
	default:
		return readyCheck{Name: name, Args: []string{"cmd.exe", "/c", "where " + name}}
	}
}

func runWindowsQEMUReadyCheck(vmDir string, c readyCheck, timeout time.Duration, useDaemon bool) readyResult {
	var stdout, stderr string
	var exitCode int32
	var err error
	if useDaemon {
		stdout, stderr, exitCode, err = qemuAgentExecStream(
			vzscriptConfig{qemuAgentAddress: qemuAgentAddressForVMDir(vmDir)},
			c.Args,
			timeout,
			nil,
			nil,
		)
	} else {
		stdout, stderr, exitCode, err = qemuUserAgentExec(qemuUserAgentAddressForVMDir(vmDir), c.Args, nil, timeout)
	}
	if err != nil {
		return readyResult{Name: c.Name, OK: false, Detail: err.Error()}
	}
	return readyResult{Name: c.Name, OK: exitCode == 0, Detail: pickReadyDetail(stdout, stderr, int(exitCode))}
}

// agentStatus stringifies the agent-reachable flag for the report.
func agentStatus(ok bool) string {
	if ok {
		return "ok"
	}
	return "unreachable"
}

func readyMode(useDaemon bool) string {
	if useDaemon {
		return "daemon-agent"
	}
	return "user-agent"
}

// probeAgentPing sends a single agent-ping. It returns (ok, detail). detail is
// only meaningful when ok is false.
func probeAgentPing(sock string, timeout time.Duration) (bool, string) {
	req := &controlpb.ControlRequest{
		Type:      "agent-ping",
		AuthToken: resolveControlTokenForSocket(sock),
	}
	resp, err := ctlSendRequest(sock, req, timeout, "agent-ping")
	if err != nil {
		return false, fmt.Sprintf("agent-ping: %v", err)
	}
	if !resp.Success {
		return false, fmt.Sprintf("agent-ping: %s", strings.TrimSpace(resp.Error))
	}
	return true, ""
}

// runReadyCheck executes a single check via agent-exec and returns the result.
// useDaemon selects the root daemon agent ("agent-exec") versus the user
// session agent ("agent-user-exec", default).
func runReadyCheck(sock string, c readyCheck, timeout time.Duration, useDaemon bool) readyResult {
	cmdType := "agent-user-exec"
	if useDaemon {
		cmdType = "agent-exec"
	}
	req := &controlpb.ControlRequest{
		Type:      cmdType,
		AuthToken: resolveControlTokenForSocket(sock),
		Command: &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{Args: readyExecArgs(c.Args, useDaemon)},
		},
	}
	resp, err := ctlSendRequest(sock, req, timeout, cmdType)
	if err != nil {
		return readyResult{Name: c.Name, OK: false, Detail: err.Error()}
	}
	if !resp.Success {
		return readyResult{Name: c.Name, OK: false, Detail: strings.TrimSpace(resp.Error)}
	}
	return readyResultFromResp(c.Name, resp)
}

func runSharedFoldersReadyCheck(sock string, timeout time.Duration) readyResult {
	vmDirectory := vmDirFromControlSocket(sock)
	folders := LoadSharedFolders(vmDirectory)
	if len(folders) == 0 {
		return readyResult{Name: readyCheckSharedFolders, OK: true, Detail: "no shared folders configured"}
	}
	client := NewControlClient(sock)
	client.SetTimeout(timeout)
	failures := make([]string, 0)
	for _, f := range folders {
		guestPath := defaultSharedFolderMountPoint(vmDirectory, f.Tag)
		probe := probeSharedFolder(client, guestPath, f.ReadOnly, timeout)
		if sharedFolderProbeOK(f, probe) {
			continue
		}
		detail := sharedFolderProbeFailureDetail(vmDirectory, guestPath, f, probe)
		failures = append(failures, detail)
	}
	if len(failures) > 0 {
		return readyResult{Name: readyCheckSharedFolders, OK: false, Detail: strings.Join(failures, "; ")}
	}
	return readyResult{Name: readyCheckSharedFolders, OK: true, Detail: fmt.Sprintf("%d shared folder(s) readable/writable", len(folders))}
}

func vmDirFromControlSocket(sock string) string {
	if strings.TrimSpace(sock) == "" {
		return sharedFolderCommandVMDirNoCreate()
	}
	if filepath.Base(sock) == "control.sock" {
		return filepath.Dir(sock)
	}
	return sharedFolderCommandVMDirNoCreate()
}

func sharedFolderProbeOK(f SharedFolderEntry, probe sharedFolderProbeResult) bool {
	if !probe.Readable {
		return false
	}
	return f.ReadOnly || probe.Writable
}

func sharedFolderProbeFailureDetail(vmDirectory, guestPath string, f SharedFolderEntry, probe sharedFolderProbeResult) string {
	parts := []string{fmt.Sprintf("%s %s", f.Tag, guestPath)}
	if !probe.Readable {
		parts = append(parts, "not readable")
	} else if !f.ReadOnly && !probe.Writable {
		parts = append(parts, "not writable")
	}
	if probe.Detail != "" {
		parts = append(parts, probe.Detail)
	}
	if hint := sharedFolderProbeHint(vmDirectory, guestPath, probe); hint != "" {
		parts = append(parts, hint)
	}
	return strings.Join(parts, ": ")
}

// readyResultFromResp extracts the per-check verdict from an agent-exec response.
// Pass means exit code 0. Detail is stdout if non-empty, else stderr, else an
// "exit status N" string.
func readyResultFromResp(name string, resp *controlpb.ControlResponse) readyResult {
	exec := resp.GetAgentExecResult()
	if exec == nil {
		// Older agents may only set resp.Data; try to parse it.
		return readyResultFromData(name, resp.Data)
	}
	ok := exec.ExitCode == 0
	detail := pickReadyDetail(exec.Stdout, exec.Stderr, int(exec.ExitCode))
	if !ok {
		detail = readyFailureDetail(name, detail)
	}
	return readyResult{Name: name, OK: ok, Detail: detail}
}

// readyResultFromData parses the legacy JSON Data field used by older agents.
func readyResultFromData(name, data string) readyResult {
	if data == "" {
		return readyResult{Name: name, OK: true}
	}
	var parsed struct {
		ExitCode int    `json:"exitCode"`
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
	}
	if err := json.Unmarshal([]byte(data), &parsed); err != nil {
		return readyResult{Name: name, OK: false, Detail: fmt.Sprintf("parse response: %v", err)}
	}
	ok := parsed.ExitCode == 0
	detail := pickReadyDetail(parsed.Stdout, parsed.Stderr, parsed.ExitCode)
	if !ok {
		detail = readyFailureDetail(name, detail)
	}
	return readyResult{Name: name, OK: ok, Detail: detail}
}

// readyExecArgs prepares a readiness probe command for execution in the guest.
// User-session checks run through a login shell so PATH additions from
// ~/.zprofile are visible. Daemon checks keep direct exec semantics.
func readyExecArgs(args []string, useDaemon bool) []string {
	if useDaemon || len(args) == 0 {
		return append([]string(nil), args...)
	}
	return []string{"/bin/zsh", "-lc", shellQuoteArgs(args)}
}

func shellQuoteArgs(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

// pickReadyDetail returns the most useful single-line detail string for a check.
// First non-empty trimmed line of stdout, then stderr, then "exit status N"
// when the check failed.
func pickReadyDetail(stdout, stderr string, exitCode int) string {
	// The detail is guest output; strip controls before printing it.
	if line := termfilter.Text(firstLine(stdout)); line != "" {
		return line
	}
	if line := termfilter.Text(firstLine(stderr)); line != "" {
		return line
	}
	if exitCode != 0 {
		return fmt.Sprintf("exit status %d", exitCode)
	}
	return ""
}

func readyFailureDetail(name, detail string) string {
	if name != "go" || !looksCommandNotFound(detail, "go") {
		return detail
	}
	return "go command not found; install Go in the guest or provision with vzscripts/golang.vzscript before requiring go"
}

func looksCommandNotFound(detail, command string) bool {
	lower := strings.ToLower(detail)
	if lower == "" {
		return false
	}
	return strings.Contains(lower, command+": command not found") ||
		strings.Contains(lower, "command not found: "+command) ||
		strings.Contains(lower, "executable file not found")
}

// firstLine returns the first non-empty line of s, trimmed.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func printReadyText(r readyReport) {
	fmt.Printf("daemon agent: %s\n", r.Agent)
	if r.Mode == "daemon-agent" {
		fmt.Println("checks: daemon agent")
	} else {
		fmt.Println("checks: user agent (requires a logged-in guest session)")
	}
	if len(r.Checks) == 0 {
		return
	}
	// Stable column width based on longest name.
	w := 0
	for _, c := range r.Checks {
		if n := len(c.Name); n > w {
			w = n
		}
	}
	for _, c := range r.Checks {
		mark := "FAIL"
		if c.OK {
			mark = "OK  "
		}
		if c.Detail != "" {
			fmt.Printf("  %s  %-*s  %s\n", mark, w, c.Name, c.Detail)
		} else {
			fmt.Printf("  %s  %-*s\n", mark, w, c.Name)
		}
	}
}

func printReadyJSON(r readyReport) {
	// Preserve the caller's --require order so consumers can correlate the
	// input list with the output list. Do not sort.
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		fmt.Fprintf(os.Stderr, "ready: encode json: %v\n", err)
	}
}
