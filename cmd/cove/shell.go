// shell.go - Slice 2 of design 023: standalone `cove shell <vm>` client.
//
// `cove shell <vm> [-- cmd args...]` opens a Docker-shaped exec session
// against a running VM by speaking the JSON-line control-socket protocol
// to ~/.vz/vms/<vm>/control.sock. The VM-owning cove process brokers each
// frame to the in-process guest agent (Slice 1, agent_control_attach.go);
// this client owns the host TTY, signal forwarding, and stream pumping.

package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/tmc/cove/internal/metrics"
	"github.com/tmc/cove/internal/termfilter"
	"github.com/tmc/cove/internal/vmconfig"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

// shellDefaultCommand is the guest-side command invoked when the user
// passes no `-- cmd args...` tail. Mirrors linuxShellCommand in
// linux_shell.go so `cove shell <vm>` and `cove run -linux -shell` agree.
var shellDefaultCommand = []string{"/bin/bash", "-l"}

type shellSessionOptions struct {
	TTY         bool
	Interactive bool
	User        string
	WorkingDir  string
	Output      guestOutput
	Hardened    bool // the VM directory carries the hardened marker
}

// shellCommand is the entry point for the `cove shell` subcommand.
//
// Usage: cove shell [-interactive] <vm> [-- cmd args...]
//
// Returns the guest exit code on a clean exit (0 propagated as nil) so
// main.go can os.Exit(N) for non-zero results.
func shellCommand(args []string) error {
	activeCommand := hasCommandSeparator(args)
	fs := flag.NewFlagSet("shell", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { printShellUsage(os.Stderr) }
	var vmFlag string
	fs.StringVar(&vmFlag, "vm", "", "VM name")
	var envFlag, secretEnvFlagVar secretEnvFlag
	interactive := fs.Bool("interactive", false, "attach an explicit Windows QEMU command to the daemon agent ConPTY terminal")
	fs.Var(&envFlag, "env", "guest env NAME=value (repeatable; not redacted)")
	fs.Var(&secretEnvFlagVar, "secret-env", "guest env NAME=value|env://VAR|file:///path (repeatable; redacted in run logs)")
	var outFlags guestOutputFlags
	outFlags.register(fs)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	output, err := outFlags.mode()
	if err != nil {
		return err
	}
	tail := fs.Args()
	vmArg := vmFlag
	if vmArg == "" {
		vmArg = vmName
	}
	var cmd []string
	if vmArg != "" {
		cmd = append([]string{}, tail...)
	} else if len(tail) > 0 && !activeCommand {
		vmArg = tail[0]
		cmd = append([]string{}, tail[1:]...)
	} else {
		resolved, _, err := resolveTargetVM(VMResolveOptions{
			Command:        "shell",
			RequireRunning: true,
		})
		if err != nil {
			fs.Usage()
			return fmt.Errorf("%w: vm name required", err)
		}
		vmArg = resolved
		cmd = append([]string{}, tail...)
	}
	if len(cmd) > 0 && cmd[0] == "--" {
		cmd = cmd[1:]
	}
	if dir, err := requireExistingVMForControl(vmArg); err == nil {
		if windowsQEMUCTLVM(dir) {
			if len(cmd) != 0 && !*interactive {
				if len(envFlag) != 0 || len(secretEnvFlagVar) != 0 {
					return fmt.Errorf("qemu windows shell one-shot commands do not support --env or --secret-env; pass -interactive before the VM name for a daemon ConPTY terminal")
				}
				return ctlWindowsQEMUUserAgentExec(dir, cmd, 0, 30*time.Second, false)
			}
			if len(cmd) == 0 {
				cmd = []string{"cmd.exe"}
			}
		} else if windowsVZCTLVM(dir) {
			if len(cmd) != 0 && !*interactive {
				return execWindowsVZControl(vmArg, execOptions{
					env:       envFlag,
					secretEnv: secretEnvFlagVar,
					vm:        vmArg,
				}, cmd, output.filter(vmDirMarkedHardened(dir)))
			}
			if len(cmd) == 0 {
				cmd = []string{"cmd.exe"}
			}
		}
	}
	if len(cmd) == 0 {
		cmd = append([]string{}, shellDefaultCommand...)
	}

	sock, err := resolveShellSocket(vmArg)
	if err != nil {
		return err
	}
	token := resolveControlTokenForSocket(sock)

	masker := metrics.NewMasker()
	env, err := resolveShellEnv(envFlag, secretEnvFlagVar, masker, os.Stderr)
	if err != nil {
		return err
	}

	exitCode, err := runShellSession(context.Background(), sock, token, vmArg, cmd, env, masker, shellSessionOptions{TTY: true, Interactive: true, Output: output, Hardened: vmMarkedHardened(vmArg)}, os.Stdin, os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	if exitCode != 0 {
		// Mirror /bin/sh: surface the exit code to the calling shell.
		os.Exit(int(exitCode))
	}
	return nil
}

// resolveShellSocket maps a VM name to its control.sock path. Returns a
// "no running VM at <name>" error if the directory does not exist —
// keeps the failure-to-dial error friendly even before we hit the socket.
func resolveShellSocket(vmName string) (string, error) {
	dir, ok := vmconfig.ExistingPath(vmName)
	if !ok {
		return "", fmt.Errorf("no running VM at %q (no such VM directory under %s)", vmName, vmconfig.BaseDir())
	}
	sock := GetControlSocketPathForVM(dir)
	if _, err := os.Stat(sock); err != nil {
		if os.IsNotExist(err) {
			return "", formatControlSocketDialError(sock, err)
		}
		return "", fmt.Errorf("stat control socket %s: %w", sock, err)
	}
	return sock, nil
}

// runShellSession is the testable session loop: dial, send attach, pump
// frames, install signal forwarders, restore TTY on exit. Returns the
// guest exit code (0 on clean exit) and an error (nil on a clean session
// even if exit code is non-zero — the exit code carries that signal).
func runShellSession(ctx context.Context, sock, token, vmName string, argv []string, env map[string]string, masker *metrics.Masker, opts shellSessionOptions, stdin, stdout, stderr *os.File) (int32, error) {
	conn, err := net.DialTimeout("unix", sock, 10*time.Second)
	if err != nil {
		return 0, formatControlSocketDialError(sock, err)
	}
	// Long-lived connection: clear any default deadline.
	_ = conn.SetDeadline(time.Time{})
	defer conn.Close()

	attach := map[string]any{
		"type":       "agent-exec-attach",
		"args":       argv,
		"auth_token": token,
		"tty":        opts.TTY,
	}
	if len(env) > 0 {
		attach["env"] = env
	}
	if opts.User != "" {
		attach["user"] = opts.User
	}
	if opts.WorkingDir != "" {
		attach["working_dir"] = opts.WorkingDir
	}
	payload, err := json.Marshal(attach)
	if err != nil {
		return 0, fmt.Errorf("marshal attach: %w", err)
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		return 0, fmt.Errorf("send attach: %w", err)
	}
	attachWriter := &shellAttachWriter{w: conn}

	reader := bufio.NewReaderSize(conn, 64*1024)
	first, err := reader.ReadString('\n')
	if err != nil {
		return 0, fmt.Errorf("read attach response: %w", err)
	}
	startResp := &controlpb.ControlResponse{}
	if err := protojsonUnmarshaler.Unmarshal([]byte(first), startResp); err != nil {
		return 0, fmt.Errorf("decode attach response: %w", err)
	}
	if startResp.GetError() != "" {
		return 0, mapAttachError(vmName, startResp.GetError())
	}
	var attached struct {
		Attached bool   `json:"attached"`
		ExecID   string `json:"exec_id"`
		Stdin    bool   `json:"stdin"`
		Warning  string `json:"warning"`
		// Sandboxed reports that the VM runs under a sandbox
		// policy, so its output is filtered by default.
		Sandboxed bool `json:"sandboxed"`
	}
	if err := json.Unmarshal([]byte(startResp.GetData()), &attached); err != nil || !attached.Attached || attached.ExecID == "" {
		return 0, fmt.Errorf("unexpected attach handshake: %s", termfilter.Text(startResp.GetData()))
	}
	execID := attached.ExecID
	if attached.Warning != "" {
		fmt.Fprintf(stderr, "cove shell: %s\n", termfilter.Text(attached.Warning))
	}
	sandboxed := attached.Sandboxed || opts.Hardened
	var out, errOut io.Writer = stdout, stderr
	if opts.Output.filter(sandboxed) {
		out, errOut = termfilter.NewWriter(stdout), termfilter.NewWriter(stderr)
		if term.IsTerminal(int(stdout.Fd())) {
			// Do not let the guest leave attributes such as
			// concealed text, or the line-drawing character set,
			// in effect on the host terminal.
			defer io.WriteString(stdout, "\x1b[0m\x1b(B")
		}
	} else if sandboxed {
		fmt.Fprintln(stderr, "cove: -raw: passing output of a sandboxed VM to the terminal unfiltered")
	}

	// Optionally enter raw mode + install signal forwarders if stdin is a
	// real terminal. When stdin is a pipe (e.g. `cove shell vm -- ls`),
	// skip raw mode and just pump output.
	stdinFD := int(stdin.Fd())
	isTTY := term.IsTerminal(stdinFD)
	var restoreTTY func()
	var restoreSignals func()
	if opts.TTY && isTTY {
		prev, rawErr := term.MakeRaw(stdinFD)
		if rawErr != nil {
			return 0, fmt.Errorf("raw mode: %w", rawErr)
		}
		restoreTTY = func() { _ = term.Restore(stdinFD, prev) }
		// Send the initial winsize so the guest pty matches the host.
		if cols, rows, sizeErr := term.GetSize(stdinFD); sizeErr == nil {
			if attached.Stdin {
				_ = attachWriter.SendResize(execID, uint32(rows), uint32(cols))
			} else {
				_ = sendShellResize(sock, token, execID, uint32(cols), uint32(rows))
			}
		}
		if attached.Stdin {
			restoreSignals = installShellInlineSignalForwarders(ctx, attachWriter, execID, stdinFD, stderr)
		} else {
			restoreSignals = installShellSignalForwarders(ctx, sock, token, execID, stdinFD, stderr)
		}
	}
	stdinCtx, cancelStdin := context.WithCancel(ctx)
	if opts.Interactive && attached.Stdin {
		go pumpShellStdin(stdinCtx, attachWriter, execID, stdin, stderr)
	}
	defer func() {
		cancelStdin()
		if restoreSignals != nil {
			restoreSignals()
		}
		if restoreTTY != nil {
			restoreTTY()
		}
	}()

	exitCode, err := pumpShellFrames(reader, out, errOut, masker)
	if err != nil {
		return exitCode, err
	}
	return exitCode, nil
}

func pumpShellStdin(ctx context.Context, w *shellAttachWriter, execID string, stdin io.Reader, stderr io.Writer) {
	if err := writeShellStdinFrames(ctx, w, execID, stdin); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "cove shell: stdin: %v\n", err)
	}
	_ = w.SendCloseStdin(execID)
}

func writeShellStdinFrames(ctx context.Context, w *shellAttachWriter, execID string, stdin io.Reader) error {
	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := stdin.Read(buf)
		if n > 0 {
			if writeErr := w.SendStdin(execID, buf[:n]); writeErr != nil {
				return fmt.Errorf("send stdin frame: %w", writeErr)
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read stdin: %w", err)
		}
	}
}

type shellAttachWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (w *shellAttachWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.w.Write(p)
}

func (w *shellAttachWriter) SendStdin(execID string, data []byte) error {
	return w.send(agentExecStdinFrame{
		Type:   "stdin",
		ExecID: execID,
		Data:   base64.StdEncoding.EncodeToString(data),
	})
}

func (w *shellAttachWriter) SendResize(execID string, rows, cols uint32) error {
	return w.send(agentExecStdinFrame{
		Type:   "resize",
		ExecID: execID,
		Rows:   rows,
		Cols:   cols,
	})
}

func (w *shellAttachWriter) SendSignal(execID string, signal int32) error {
	return w.send(agentExecStdinFrame{
		Type:   "signal",
		ExecID: execID,
		Signal: signal,
	})
}

func (w *shellAttachWriter) SendCloseStdin(execID string) error {
	return w.send(agentExecStdinFrame{
		Type:   "close_stdin",
		ExecID: execID,
	})
}

func (w *shellAttachWriter) send(frame agentExecStdinFrame) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return fmt.Errorf("marshal attach frame: %w", err)
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

// pumpShellFrames decodes JSON-line ControlResponse frames from r,
// writing stream chunks to stdout/stderr, and returns the guest exit code
// when a `done` frame arrives. Returns io.EOF mapped to a clean error
// only if the agent disconnected before sending `done`.
func pumpShellFrames(r *bufio.Reader, stdout, stderr io.Writer, masker *metrics.Masker) (int32, error) {
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, fmt.Errorf("agent disconnected before exit")
			}
			return 0, fmt.Errorf("read frame: %w", err)
		}
		resp := &controlpb.ControlResponse{}
		if err := protojsonUnmarshaler.Unmarshal([]byte(line), resp); err != nil {
			return 0, fmt.Errorf("decode frame: %w", err)
		}
		if resp.GetError() != "" {
			return 0, fmt.Errorf("guest agent: %s", termfilter.Text(resp.GetError()))
		}
		var frame struct {
			Stream   string `json:"stream"`
			Data     string `json:"data"`
			Done     bool   `json:"done"`
			ExitCode int32  `json:"exitCode"`
		}
		if err := json.Unmarshal([]byte(resp.GetData()), &frame); err != nil {
			// Unrecognized payloads are ignored rather than fatal so future
			// server-side additions don't break older clients.
			continue
		}
		if frame.Data != "" {
			chunk, decErr := base64.StdEncoding.DecodeString(frame.Data)
			if decErr == nil {
				dst := stdout
				if frame.Stream == "stderr" {
					dst = stderr
				}
				// Note: a TTY guest pty (the default) will not contain
				// secret values verbatim — values are typed by the user
				// or read by the guest. Apply still scrubs paste-back
				// echoes and any host-side log capture downstream.
				if _, wErr := dst.Write(masker.Apply(chunk)); wErr != nil {
					return 0, fmt.Errorf("write stream: %w", wErr)
				}
			}
		}
		if frame.Done {
			return frame.ExitCode, nil
		}
	}
}

// installShellSignalForwarders sets up SIGWINCH and SIGINT handlers that
// translate to control-socket sidecar commands. Returns a teardown
// closure callers must invoke (via defer) to stop forwarding and reclaim
// SIGINT for the main shutdown handler.
func installShellSignalForwarders(ctx context.Context, sock, token, execID string, stdinFD int, stderr io.Writer) func() {
	winchCh := make(chan os.Signal, 1)
	intCh := make(chan os.Signal, 1)
	signal.Notify(winchCh, syscall.SIGWINCH)
	// Detach the main shutdown SIGINT subscription (if any) so the user's
	// first Ctrl-C reaches only the guest. Per fb7bce2.
	signal.Reset(syscall.SIGINT)
	signal.Notify(intCh, syscall.SIGINT)

	cancelCtx, cancel := context.WithCancel(ctx)
	go forwardWinch(cancelCtx, sock, token, execID, stdinFD, winchCh, stderr)
	go forwardSignal(cancelCtx, sock, token, execID, intCh, stderr)

	return func() {
		cancel()
		signal.Stop(winchCh)
		signal.Stop(intCh)
		// Re-attach SIGINT to the main shutdown handler so post-shell
		// Ctrl-C still cleanly stops the host process / VM.
		reclaimMainSignals(syscall.SIGINT)
	}
}

func installShellInlineSignalForwarders(ctx context.Context, w *shellAttachWriter, execID string, stdinFD int, stderr io.Writer) func() {
	winchCh := make(chan os.Signal, 1)
	intCh := make(chan os.Signal, 1)
	signal.Notify(winchCh, syscall.SIGWINCH)
	signal.Reset(syscall.SIGINT)
	signal.Notify(intCh, syscall.SIGINT)

	cancelCtx, cancel := context.WithCancel(ctx)
	go forwardInlineWinch(cancelCtx, w, execID, stdinFD, winchCh, stderr)
	go forwardInlineSignal(cancelCtx, w, execID, intCh, stderr)

	return func() {
		cancel()
		signal.Stop(winchCh)
		signal.Stop(intCh)
		reclaimMainSignals(syscall.SIGINT)
	}
}

func forwardInlineWinch(ctx context.Context, w *shellAttachWriter, execID string, stdinFD int, ch <-chan os.Signal, stderr io.Writer) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
		}
		cols, rows, err := term.GetSize(stdinFD)
		if err != nil {
			continue
		}
		if err := w.SendResize(execID, uint32(rows), uint32(cols)); err != nil {
			fmt.Fprintf(stderr, "cove shell: resize: %v\r\n", err)
		}
	}
}

func forwardInlineSignal(ctx context.Context, w *shellAttachWriter, execID string, ch <-chan os.Signal, stderr io.Writer) {
	for {
		select {
		case <-ctx.Done():
			return
		case sig, ok := <-ch:
			if !ok {
				return
			}
			guestSig := hostSignalToExecSignal(sig)
			if guestSig == 0 {
				continue
			}
			if err := w.SendSignal(execID, guestSig); err != nil {
				fmt.Fprintf(stderr, "cove shell: signal: %v\r\n", err)
			}
		}
	}
}

func forwardWinch(ctx context.Context, sock, token, execID string, stdinFD int, ch <-chan os.Signal, stderr io.Writer) {
	for {
		select {
		case <-ctx.Done():
			return
		case _, ok := <-ch:
			if !ok {
				return
			}
		}
		cols, rows, err := term.GetSize(stdinFD)
		if err != nil {
			continue
		}
		if err := sendShellResize(sock, token, execID, uint32(cols), uint32(rows)); err != nil {
			fmt.Fprintf(stderr, "cove shell: resize: %v\r\n", err)
		}
	}
}

func forwardSignal(ctx context.Context, sock, token, execID string, ch <-chan os.Signal, stderr io.Writer) {
	for {
		select {
		case <-ctx.Done():
			return
		case sig, ok := <-ch:
			if !ok {
				return
			}
			guestSig := hostSignalToExecSignal(sig)
			if guestSig == 0 {
				continue
			}
			if err := sendShellSignal(sock, token, execID, guestSig); err != nil {
				fmt.Fprintf(stderr, "cove shell: signal: %v\r\n", err)
			}
		}
	}
}

// sendShellResize and sendShellSignal each open a short-lived control-socket
// connection to the same socket the attach session uses and dispatch a single
// JSON-line. A fresh connection is used because the server reads one request
// per non-attach connection (see control_socket.go dispatch loop).
func sendShellResize(sock, token, execID string, cols, rows uint32) error {
	return sendShellSidecar(sock, map[string]any{
		"type": "agent-exec-resize", "auth_token": token, "exec_id": execID, "cols": cols, "rows": rows,
	})
}

func sendShellSignal(sock, token, execID string, sig int32) error {
	return sendShellSidecar(sock, map[string]any{
		"type": "agent-exec-signal", "auth_token": token, "exec_id": execID, "signal": sig,
	})
}

func sendShellSidecar(sock string, payload map[string]any) error {
	conn, err := net.DialTimeout("unix", sock, 5*time.Second)
	if err != nil {
		return formatControlSocketDialError(sock, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal sidecar: %w", err)
	}
	if _, err := conn.Write(append(body, '\n')); err != nil {
		return fmt.Errorf("send sidecar: %w", err)
	}
	// Drain the single-line response so the server's writeResponse does
	// not see EPIPE on close.
	_, _ = bufio.NewReader(conn).ReadString('\n')
	return nil
}

// mapAttachError rewrites server-side error strings into friendly,
// VM-named diagnostics for the user. The server-side strings are stable
// (see agent_control_attach.go).
func mapAttachError(vmName, raw string) error {
	raw = termfilter.Text(raw)
	low := strings.ToLower(raw)
	switch {
	case raw == "unauthorized":
		return fmt.Errorf("control token mismatch (delete %s and retry, or pass the right -token)", filepath.Join(vmconfig.BaseDir(), vmName, controlTokenFileName))
	case strings.Contains(low, "agent not ready"), strings.Contains(low, "agent unavailable"), strings.Contains(low, "no agent"):
		return fmt.Errorf("guest agent not responding (still booting?): %s", raw)
	case strings.Contains(low, "unimplemented"), strings.Contains(low, "execattach"):
		return fmt.Errorf("guest agent does not support interactive ExecAttach; install an updated agent with 'cove agent-upgrade -vm %s': %s", vmName, raw)
	default:
		return fmt.Errorf("attach: %s", raw)
	}
}

func printShellUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: cove shell [-interactive] [-env K=V] [-secret-env K=V] <vm> [-- cmd args...]
       cove -vm <vm> shell -- cmd args...

Open a Docker-shaped exec session against a running VM through its
control socket. The VM-owning cove process brokers the session to the
in-guest agent.

Windows QEMU routing:
  - No command: starts cmd.exe in the daemon agent's ConPTY terminal.
  - Explicit command without -interactive: runs one-shot via the
    user-session agent (-env and -secret-env are unsupported).
  - Explicit command with -interactive (placed before <vm>): attaches
    to the daemon agent's ConPTY terminal (supports -env/-secret-env).
  - Interactive terminals run as the daemon identity; user switching
    is unsupported. ConPTY requires Windows 10 version 1809 or later.

Examples:
  cove shell my-vm                       # bash -l interactive (default)
  cove shell my-vm -- ls /tmp            # one-shot command, prints output
  cove shell windows-qemu                # interactive cmd.exe (daemon ConPTY)
  cove shell -interactive windows-qemu -- powershell.exe -NoLogo
  cove -vm windows-qemu shell -- whoami  # user-session one-shot
  cove shell my-vm -- /bin/sh -c 'echo'

Options:
  -raw        pass guest output to the terminal unfiltered
  -sanitize   filter guest output even if the VM is not sandboxed

Output of a VM run under -hardened or a -sandbox-level is filtered by
default. Text, BEL, BS, TAB, CR, LF, SGR colour, cursor movement, erase,
insert and delete, and scroll regions pass; OSC strings (clipboard,
title, hyperlinks, iTerm2), DCS, APC, PM and SOS strings, terminal
queries and mode changes, including the alternate screen, are removed.
Full-screen programs work but draw on the main screen.

The VM must be running with vz-agent reachable on its control socket.
If the guest agent predates ExecAttach, cove falls back to the v0.2
read-only stdin path and prints a warning. Install an updated agent with:
  cove agent-upgrade -vm <vm>`)
}
