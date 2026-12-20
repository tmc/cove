package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"time"

	agentstate "github.com/tmc/cove/internal/agent"
	"github.com/tmc/cove/internal/vmconfig"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

type cpDirection int

const (
	cpHostToGuest cpDirection = iota
	cpGuestToHost
)

type cpSpec struct {
	Direction cpDirection
	VM        string
	HostPath  string
	GuestPath string
}

type cpAgent interface {
	CopyToGuest(ctx context.Context, hostPath, guestPath string, overwrite bool) error
	CopyFromGuest(ctx context.Context, guestPath, hostPath string, overwrite bool) error
}

type controlCpAgent struct {
	client *ControlClient
	vm     string
}

type qemuWindowsCpAgent struct {
	address string
	vm      string
}

func handleCpCommand(args []string) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return runCp(ctx, args, newControlCpAgent)
}

func runCp(ctx context.Context, args []string, newAgent func(string) cpAgent) error {
	fs := flag.NewFlagSet("cp", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	vmFlag := fs.String("vm", "", "VM name; must match vm:/path endpoint if both are provided")
	var force bool
	fs.BoolVar(&force, "f", false, "Overwrite existing destination")
	fs.BoolVar(&force, "force", false, "Overwrite existing destination")
	fs.Usage = func() { printCpUsage(os.Stdout) }
	if err := parseFlagsOrHelp(fs, moveCpFlagsFirst(args)); err != nil {
		if errors.Is(err, errFlagHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: cove cp [-vm name] [-f] <host-path> <vm:/guest/path> | <vm:/guest/path> <host-path>")
	}
	selectedVM := *vmFlag
	if selectedVM == "" && flagWasSet("vm") {
		selectedVM = vmName
	}
	spec, err := parseCpSpecForVM(fs.Arg(0), fs.Arg(1), selectedVM)
	if err != nil {
		return err
	}
	agent := newAgent(spec.VM)
	var progressMu sync.Mutex
	var lastProgress time.Time
	ctx = agentstate.WithCopyProgress(ctx, func(bytes, total int64) {
		progressMu.Lock()
		defer progressMu.Unlock()
		now := time.Now()
		if now.Sub(lastProgress) < time.Second && (total == 0 || bytes < total) {
			return
		}
		lastProgress = now
		if total > 0 {
			fmt.Fprintf(os.Stderr, "Copying… %d of %d bytes transferred\n", bytes, total)
		} else {
			fmt.Fprintf(os.Stderr, "Copying… %d bytes transferred\n", bytes)
		}
	})
	switch spec.Direction {
	case cpHostToGuest:
		return agent.CopyToGuest(ctx, spec.HostPath, spec.GuestPath, force)
	case cpGuestToHost:
		return agent.CopyFromGuest(ctx, spec.GuestPath, spec.HostPath, force)
	default:
		return errors.New("cp: invalid direction")
	}
}

func printCpUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: cove cp [-f] [-vm name] <host-path> <vm:/guest/path>
       cove cp [-f] [-vm name] <vm:/guest/path> <host-path>

Copy files between the host and a running guest through the VM control socket.
The VM selected by -vm must match the vm:/path endpoint when both are present.
The -vm and -f flags may appear before or after the copy operands.
For Windows QEMU VMs, use vm:/C:/path or vm:/c/path for guest paths.
Copies show progress; press Ctrl-C to cancel the transfer.

Examples:
  cove cp ./app.log work-vm:/tmp/app.log
  cove cp -f ./dir work-vm:/tmp/dir
  cove cp ./app.log windows-qemu:/C:/Users/cove/Desktop/app.log
  cove cp -vm work-vm work-vm:/tmp/app.log ./app.log
  cove cp work-vm:/tmp/app.log ./app.log -vm work-vm`)
}

func moveCpFlagsFirst(args []string) []string {
	var flags, rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "-vm", "--vm":
			flags = append(flags, arg)
			if i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		case "-f", "--f", "-force", "--force":
			flags = append(flags, arg)
		default:
			if strings.HasPrefix(arg, "-vm=") || strings.HasPrefix(arg, "--vm=") ||
				strings.HasPrefix(arg, "-f=") || strings.HasPrefix(arg, "--f=") ||
				strings.HasPrefix(arg, "-force=") || strings.HasPrefix(arg, "--force=") {
				flags = append(flags, arg)
			} else {
				rest = append(rest, arg)
			}
		}
	}
	return append(flags, rest...)
}

func parseCpSpec(src, dst string) (cpSpec, error) {
	return parseCpSpecForVM(src, dst, "")
}

func parseCpSpecForVM(src, dst, vmFlag string) (cpSpec, error) {
	srcRemote, srcVM, srcPath, err := parseCpOperand(src)
	if err != nil {
		return cpSpec{}, err
	}
	dstRemote, dstVM, dstPath, err := parseCpOperand(dst)
	if err != nil {
		return cpSpec{}, err
	}
	if srcRemote == dstRemote {
		return cpSpec{}, errors.New("cp: exactly one path must be remote in the form vm:/absolute/guest/path")
	}
	if srcRemote {
		if err := validateCpVMFlag(vmFlag, srcVM); err != nil {
			return cpSpec{}, err
		}
		hostPath, err := cleanHostPath(dstPath)
		if err != nil {
			return cpSpec{}, err
		}
		if strings.HasSuffix(dstPath, "/") && !strings.HasSuffix(hostPath, "/") {
			hostPath += "/"
		}
		return cpSpec{
			Direction: cpGuestToHost,
			VM:        srcVM,
			GuestPath: srcPath,
			HostPath:  hostPath,
		}, nil
	}
	hostPath, err := cleanHostPath(srcPath)
	if err != nil {
		return cpSpec{}, err
	}
	if err := validateCpVMFlag(vmFlag, dstVM); err != nil {
		return cpSpec{}, err
	}
	guestPath := dstPath
	if strings.HasSuffix(guestPath, "/") {
		guestPath = guestPath + filepath.Base(hostPath)
	} else if guestPath == "~" {
		guestPath = "~/" + filepath.Base(hostPath)
	}
	return cpSpec{
		Direction: cpHostToGuest,
		VM:        dstVM,
		HostPath:  hostPath,
		GuestPath: guestPath,
	}, nil
}

func validateCpVMFlag(flagVM, endpointVM string) error {
	flagVM = strings.TrimSpace(flagVM)
	if flagVM == "" {
		return nil
	}
	if strings.Contains(flagVM, "/") {
		return fmt.Errorf("cp: invalid VM name %q", flagVM)
	}
	if flagVM != endpointVM {
		return fmt.Errorf("cp: -vm %q does not match remote endpoint VM %q", flagVM, endpointVM)
	}
	return nil
}

func parseCpOperand(s string) (remote bool, vm, path string, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return false, "", "", errors.New("cp: empty path")
	}
	i := strings.IndexByte(s, ':')
	if i < 0 {
		return false, "", s, nil
	}
	vm, path = s[:i], s[i+1:]
	if vm == "" || path == "" {
		return false, "", "", fmt.Errorf("cp: invalid remote path %q; want vm:/absolute/guest/path", s)
	}
	if strings.Contains(vm, "/") {
		return false, "", "", fmt.Errorf("cp: invalid VM name %q in remote path", vm)
	}
	if !strings.HasPrefix(path, "/") && path != "~" && !strings.HasPrefix(path, "~/") {
		return false, "", "", fmt.Errorf("cp: guest path must be absolute in %q", s)
	}
	return true, vm, path, nil
}

func cleanHostPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", errors.New("cp: empty host path")
	}
	if strings.Contains(path, ":") {
		return "", fmt.Errorf("cp: host path %q contains ':'; exactly one operand must be vm:/absolute/guest/path", path)
	}
	if filepath.IsAbs(path) {
		return filepath.Clean(path), nil
	}
	wd, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("cp: resolve host path: %w", err)
	}
	return filepath.Join(wd, path), nil
}

func newControlCpAgent(vm string) cpAgent {
	if dir, err := requireExistingVMForControl(vm); err == nil && windowsQEMUCTLVM(dir) {
		return qemuWindowsCpAgent{address: qemuAgentAddressForVMDir(dir), vm: vm}
	}
	socketPath := filepath.Join(vmconfig.BaseDir(), vm, "control.sock")
	client := NewControlClient(socketPath)
	client.SetTimeout(30 * time.Minute)
	return controlCpAgent{client: client, vm: vm}
}

func (a qemuWindowsCpAgent) CopyToGuest(ctx context.Context, hostPath, guestPath string, overwrite bool) error {
	if strings.TrimSpace(a.address) == "" {
		return fmt.Errorf("cp: qemu windows agent endpoint is unavailable for %q", a.vm)
	}
	path, err := normalizeWindowsQEMUCopyPath(guestPath)
	if err != nil {
		return err
	}
	client, err := qemuAgentClient(a.address)
	if err != nil {
		return err
	}
	defer client.Close()
	stage := path + fmt.Sprintf(".cove-copy-%d", time.Now().UnixNano())
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		client.Exec(cleanup, []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "Remove-Item -LiteralPath '" + psSingleQuote(stage) + "' -Force -ErrorAction SilentlyContinue"}, nil, "")
	}()
	if err := client.CopyToGuest(ctx, hostPath, stage, 0644); err != nil {
		return err
	}
	script := windowsCopyPublishScript(stage, path, overwrite)
	result, err := client.Exec(ctx, []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script}, nil, "")
	if err != nil {
		return fmt.Errorf("cp publish: %w", err)
	}
	if err := windowsCopyPublishError(guestPath, overwrite, int(result.ExitCode), result.Stderr); err != nil {
		return err
	}
	return nil
}

func (a qemuWindowsCpAgent) CopyFromGuest(ctx context.Context, guestPath, hostPath string, overwrite bool) error {
	hostPath = resolveCopyHostPath(hostPath, guestPath)
	if err := checkCopyDestination(hostPath, overwrite); err != nil {
		return err
	}
	if strings.TrimSpace(a.address) == "" {
		return fmt.Errorf("cp: qemu windows agent endpoint is unavailable for %q", a.vm)
	}
	path, err := normalizeWindowsQEMUCopyPath(guestPath)
	if err != nil {
		return err
	}
	client, err := qemuAgentClient(a.address)
	if err != nil {
		return err
	}
	defer client.Close()
	return copyFileToHost(ctx, hostPath, overwrite, func(dest string) error { return client.CopyFromGuest(ctx, path, dest) })
}

func normalizeWindowsQEMUCopyPath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if len(path) >= 4 && path[0] == '/' && path[2] == ':' && path[3] == '/' && isASCIILetter(path[1]) {
		return strings.ToUpper(path[1:2]) + `:\` + strings.ReplaceAll(path[4:], "/", `\`), nil
	}
	if len(path) >= 4 && path[0] == '/' && path[2] == '/' && isASCIILetter(path[1]) {
		return strings.ToUpper(path[1:2]) + `:\` + strings.ReplaceAll(path[3:], "/", `\`), nil
	}
	return "", fmt.Errorf("cp: qemu windows guest path %q must use vm:/C:/path or vm:/c/path", path)
}

func isASCIILetter(b byte) bool {
	return ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

func (a controlCpAgent) CopyToGuest(ctx context.Context, hostPath, guestPath string, overwrite bool) error {
	ctx, cancel := context.WithTimeout(ctx, a.client.Timeout())
	defer cancel()
	if _, err := requireExistingVMForControl(a.vm); err != nil {
		return err
	}
	req := &controlpb.ControlRequest{
		Type: "agent-cp-stream",
		Command: &controlpb.ControlRequest_AgentCp{AgentCp: &controlpb.AgentCopyCommand{
			HostPath:  hostPath,
			GuestPath: guestPath,
			ToGuest:   true,
			Overwrite: overwrite,
		}},
	}
	resp, err := a.client.SendRequestProgressCtx(ctx, req, func(status string) { fmt.Fprintln(os.Stderr, status) })
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("cp: %s", resp.Error)
	}
	msg := resp.Data
	if msg == "" && resp.GetAgentFile() != nil {
		msg = resp.GetAgentFile().Message
	}
	if msg != "" {
		fmt.Println(msg)
	}
	return nil
}

func (a controlCpAgent) CopyFromGuest(ctx context.Context, guestPath, hostPath string, overwrite bool) error {
	ctx, cancel := context.WithTimeout(ctx, a.client.Timeout())
	defer cancel()
	if _, err := requireExistingVMForControl(a.vm); err != nil {
		return err
	}
	req := &controlpb.ControlRequest{
		Type: "agent-cp-stream",
		Command: &controlpb.ControlRequest_AgentCp{AgentCp: &controlpb.AgentCopyCommand{
			HostPath:  hostPath,
			GuestPath: guestPath,
			ToGuest:   false,
			Overwrite: overwrite,
		}},
	}
	resp, err := a.client.SendRequestProgressCtx(ctx, req, func(status string) { fmt.Fprintln(os.Stderr, status) })
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("cp: %s", resp.Error)
	}
	msg := resp.Data
	if msg == "" && resp.GetAgentFile() != nil {
		msg = resp.GetAgentFile().Message
	}
	if msg != "" {
		fmt.Println(msg)
	}
	return nil
}

func resolveCopyHostPath(hostPath, guestPath string) string {
	if strings.HasSuffix(hostPath, "/") {
		return filepath.Join(hostPath, filepath.Base(guestPath))
	}
	if info, err := os.Stat(hostPath); err == nil && info.IsDir() {
		return filepath.Join(hostPath, filepath.Base(guestPath))
	}
	return hostPath
}

func checkCopyDestination(path string, overwrite bool) error {
	if overwrite {
		return nil
	}
	_, err := os.Lstat(path)
	if err == nil {
		return fmt.Errorf("destination %q already exists (use -f to overwrite)", path)
	}
	if !os.IsNotExist(err) {
		return fmt.Errorf("check destination %s: %w", path, err)
	}
	return nil
}
