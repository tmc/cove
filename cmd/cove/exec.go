package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/tmc/cove/internal/metrics"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

type execOptions struct {
	interactive bool
	tty         bool
	env         secretEnvFlag
	secretEnv   secretEnvFlag
	workDir     string
	user        string
	vm          string
	daemon      bool
}

func execCommand(args []string) error {
	opts, vm, argv, err := parseExecArgsWithDefault(args, vmName)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if dir, err := requireExistingVMForControl(vm); err == nil {
		if windowsQEMUCTLVM(dir) {
			if opts.interactive || opts.tty || len(opts.env) != 0 || len(opts.secretEnv) != 0 || opts.workDir != "" || opts.user != "" {
				return fmt.Errorf("qemu windows exec currently supports non-interactive commands without -t, -i, -e, --secret-env, -w, or -u")
			}
			if opts.daemon {
				return ctlWindowsQEMUAgentExec(dir, argv, 0, 30*time.Second, false)
			}
			return ctlWindowsQEMUUserAgentExec(dir, argv, 0, 30*time.Second, false)
		}
		if windowsVZCTLVM(dir) {
			if opts.user != "" {
				return fmt.Errorf("windows exec does not support -u/--user; use --daemon for the SYSTEM service or omit it for the interactive user session")
			}
			if !opts.interactive && !opts.tty {
				return execWindowsVZControl(vm, opts, argv)
			}
		} else if opts.daemon {
			return fmt.Errorf("exec --daemon is only supported for Windows VMs")
		}
	} else if opts.daemon {
		return fmt.Errorf("exec --daemon is only supported for Windows VMs")
	}

	sock, err := resolveShellSocket(vm)
	if err != nil {
		return err
	}
	token := resolveControlTokenForSocket(sock)

	masker := metrics.NewMasker()
	env, err := resolveShellEnv(opts.env, opts.secretEnv, masker, os.Stderr)
	if err != nil {
		return err
	}

	stdin := os.Stdin
	var devnull *os.File
	if !opts.interactive {
		devnull, err = os.Open(os.DevNull)
		if err != nil {
			return fmt.Errorf("open stdin: %w", err)
		}
		defer devnull.Close()
		stdin = devnull
	}

	exitCode, err := runShellSession(context.Background(), sock, token, vm, argv, env, masker, shellSessionOptions{
		TTY:         opts.tty,
		Interactive: opts.interactive,
		User:        opts.user,
		WorkingDir:  opts.workDir,
	}, stdin, os.Stdout, os.Stderr)
	if err != nil {
		return err
	}
	if exitCode != 0 {
		os.Exit(int(exitCode))
	}
	return nil
}

func execWindowsVZControl(vm string, opts execOptions, argv []string) error {
	sock, err := resolveShellSocket(vm)
	if err != nil {
		return err
	}
	masker := metrics.NewMasker()
	env, err := resolveShellEnv(opts.env, opts.secretEnv, masker, os.Stderr)
	if err != nil {
		return err
	}
	reqType := "agent-user-exec"
	if opts.daemon {
		reqType = "agent-exec"
	}
	client := NewControlClient(sock)
	client.SetTimeout(5 * time.Minute)
	resp, err := client.SendRequest(&controlpb.ControlRequest{
		Type: reqType,
		Command: &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args:       argv,
				Env:        env,
				WorkingDir: opts.workDir,
			},
		},
	})
	if err != nil {
		return err
	}
	if !resp.Success && resp.GetAgentExecResult() == nil {
		return fmt.Errorf("%s", resp.Error)
	}
	res := resp.GetAgentExecResult()
	if res == nil {
		if resp.Data != "" {
			fmt.Print(masker.ApplyString(resp.Data))
		}
		return nil
	}
	if res.Stdout != "" {
		fmt.Print(masker.ApplyString(res.Stdout))
	}
	if res.Stderr != "" {
		fmt.Fprint(os.Stderr, masker.ApplyString(res.Stderr))
	}
	if res.ExitCode != 0 {
		os.Exit(int(res.ExitCode))
	}
	return nil
}

func parseExecArgs(args []string) (execOptions, string, []string, error) {
	return parseExecArgsWithDefault(args, "")
}

func parseExecArgsWithDefault(args []string, defaultVM string) (execOptions, string, []string, error) {
	activeCommand := hasCommandSeparator(args)
	args = normalizeExecShortFlags(args)

	fs := flag.NewFlagSet("exec", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { printExecUsage(os.Stderr) }

	var opts execOptions
	fs.BoolVar(&opts.interactive, "i", false, "keep stdin open")
	fs.BoolVar(&opts.interactive, "interactive", false, "keep stdin open")
	fs.BoolVar(&opts.tty, "t", false, "allocate a guest TTY")
	fs.BoolVar(&opts.tty, "tty", false, "allocate a guest TTY")
	fs.Var(&opts.env, "e", "guest env NAME=value (repeatable)")
	fs.Var(&opts.env, "env", "guest env NAME=value (repeatable)")
	fs.Var(&opts.secretEnv, "secret-env", "guest env NAME=value|env://VAR|file:///path (repeatable; redacted in run logs)")
	fs.StringVar(&opts.workDir, "w", "", "working directory in the guest")
	fs.StringVar(&opts.workDir, "workdir", "", "working directory in the guest")
	fs.StringVar(&opts.user, "u", "", "user to run as in the guest")
	fs.StringVar(&opts.user, "user", "", "user to run as in the guest")
	fs.StringVar(&opts.vm, "vm", "", "VM name")
	fs.BoolVar(&opts.daemon, "daemon", false, "run through the daemon agent")

	if err := fs.Parse(args); err != nil {
		return execOptions{}, "", nil, err
	}
	tail := fs.Args()
	vm := opts.vm
	if vm == "" {
		vm = defaultVM
	}
	if vm == "" {
		vm = vmName
	}

	var argv []string
	if vm != "" {
		argv = append([]string{}, tail...)
		if len(argv) > 0 && argv[0] == "--" {
			argv = argv[1:]
		}
		if len(argv) == 0 {
			fs.Usage()
			return execOptions{}, "", nil, fmt.Errorf("exec requires a command")
		}
	} else {
		if len(tail) == 0 {
			fs.Usage()
			return execOptions{}, "", nil, fmt.Errorf("usage: cove exec [options] <vm> <cmd> [args...]")
		}
		if !activeCommand {
			vm = tail[0]
			argv = append([]string{}, tail[1:]...)
		} else {
			resolvedName, _, err := resolveTargetVM(VMResolveOptions{Command: "exec"})
			if err != nil {
				return execOptions{}, "", nil, err
			}
			vm = resolvedName
			argv = append([]string{}, tail...)
		}
		if len(argv) > 0 && argv[0] == "--" {
			argv = argv[1:]
		}
		if len(argv) == 0 {
			return execOptions{}, "", nil, fmt.Errorf("exec requires a command")
		}
	}
	opts.vm = vm
	return opts, vm, argv, nil
}

func normalizeExecShortFlags(args []string) []string {
	out := make([]string, 0, len(args)+2)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			out = append(out, args[i:]...)
			break
		}
		switch arg {
		case "-it", "-ti":
			out = append(out, "-i", "-t")
		case "-e", "--env", "-secret-env", "--secret-env", "-w", "--workdir", "-u", "--user", "-vm", "--vm":
			out = append(out, arg)
			if i+1 < len(args) {
				i++
				out = append(out, args[i])
			}
		default:
			out = append(out, arg)
		}
	}
	return out
}

func printExecUsage(w io.Writer) {
	fmt.Fprint(w, `Usage: cove exec [options] <vm> <cmd> [args...]
       cove -vm <vm> exec [options] <cmd> [args...]
       cove exec [options] -- <cmd> [args...]

Run a command in a running VM through the guest agent.

Options:
`)
	fmt.Fprint(w, `  -i, --interactive        keep stdin open
  -t, --tty                allocate a guest TTY
  -e, --env NAME=value     set guest environment variable (repeatable)
      --secret-env SPEC    set redacted guest environment variable
  -w, --workdir DIR        run in guest working directory
  -u, --user USER          run as guest user
      --vm VM              VM name
      --daemon             run through the daemon agent (QEMU Windows)

Examples:
  cove exec ubuntu uname -a
  cove exec -vm windows-qemu whoami
  cove -vm windows-qemu exec whoami
  cove exec -it ubuntu bash
  cove exec -e CI=1 -w /work ubuntu go test ./...
  cove exec ubuntu -- sh -lc 'echo "$0"'
`)
}

func runExecCommand(env commandEnv, _ string, args []string) int {
	err := execCommand(args)
	if err != nil && (strings.HasPrefix(err.Error(), "usage: cove exec ") || strings.Contains(err.Error(), "requires a command")) {
		return commandUsageError(env, err)
	}
	return commandError(env, err)
}

func hasCommandSeparator(args []string) bool {
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--":
			return true
		case "-e", "--env", "-env", "-secret-env", "--secret-env", "-w", "--workdir", "-workdir", "-u", "--user", "-user", "-vm", "--vm":
			i++
		default:
			if !strings.HasPrefix(args[i], "-") || args[i] == "-" {
				return false
			}
		}
	}
	return false
}
