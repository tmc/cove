// ctl.go - CLI for interacting with VM control socket

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	ocrx "github.com/tmc/apple/x/vzkit/ocr"
	agentstate "github.com/tmc/cove/internal/agent"
	"github.com/tmc/cove/internal/bytefmt"
	"github.com/tmc/cove/internal/controlclient"
	pw "github.com/tmc/cove/internal/password"
	"github.com/tmc/cove/internal/termfilter"
	"github.com/tmc/cove/internal/vmconfig"
	"github.com/tmc/cove/internal/vmstate"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	controlpb "github.com/tmc/cove/proto/controlpb"
)

func newCtlFlagSet() (*flag.FlagSet, *string, *time.Duration, *string, *bool, *time.Duration, *string) {
	fs := flag.NewFlagSet("ctl", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	socketPath := fs.String("socket", "", "Control socket path (default: auto-detected from VM dir)")
	vmFlag := fs.String("vm", "", "VM name; resolves -socket from ~/.vz/vms/<name>/control.sock")
	timeout := fs.Duration("timeout", 10*time.Second, "Command timeout (default 20s for request-stop)")
	outputFile := fs.String("o", "", "Output file for screenshot data (default: stdout)")
	raw := fs.Bool("raw", false, "Output raw JSON response")
	wait := fs.Duration("wait", 0, "Wait duration for agent commands (retries until agent is ready)")
	token := fs.String("token", "", "Control socket auth token (default: env or VM control.token file)")
	fs.Usage = func() {
		printCtlUsage(fs.Output(), fs)
	}
	// Resolve -vm to -socket lazily at parse time. Done in ctlCommand because
	// the flag set returns pointers parsed later.
	_ = vmFlag
	// Stash the vm flag pointer in a closure-friendly way: we return it via
	// an env var bridge here to keep the existing return signature.
	ctlVMFlag = vmFlag
	return fs, socketPath, timeout, outputFile, raw, wait, token
}

// ctlVMFlag holds the most recent -vm flag pointer so ctlCommand can resolve
// it after fs.Parse without changing newCtlFlagSet's return signature
// (which is also called from cli_help.go).
var ctlVMFlag *string
var currentCtlTarget vmSelection

func printCtlUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintf(w, `Usage: cove ctl [options] <command> [args...]

Commands:
  ping                  Test connection
  status                Get VM state and capabilities
  server-info           Show the cove process that owns this VM socket
  capabilities          Get machine-readable control protocol capabilities
  display               Report configured display geometry (live metrics unavailable)
  screenshot            Capture VM screen (base64 JPEG)
  screenshot -o file    Save screenshot to file
  pause                 Pause VM
  resume                Resume paused VM
  stop                  Force stop VM
  request-stop [--wait 30s]  Send ACPI power button; optionally wait for stop
  reboot-to-recovery    Stop VM and start macOS Recovery
  network-info          Get VM network info (MAC address, guest IP, mode)
  gui status            Report whether the VM is currently headed or headless
  gui open              Show the live VM window for a headless runtime
  gui close             Return the runtime to headless mode without stopping it
  gui diagnose          Capture and summarize the Windows QEMU GUI screen
  gui backend <mode>    Set automation backend: auto, framebuffer, or window
  gui capture-backend <mode>  Set screenshot backend: auto, framebuffer, or window
  gui input-backend <mode>    Set input backend: auto, direct, or window
  gui terminal [--user <user>] -- <cmd>  Open a visible guest terminal
  vnc status            Report VNC server status
  debug-stub status     Report debug stub status
  disk list             List runtime storage devices
  disk swap <n> <path[:ro|rw]>  Swap a live disk-image backing
  disk resize [--preflight] <n> <size>  Resize live disk backing; macOS disk 0 expands APFS through the guest agent
  usb list              List runtime USB controllers and devices
  usb attach-storage <path[:ro|rw]> [controller]  Attach USB mass storage
  usb attach-host-service <id> [controller]       Attach host USB by service ID
  usb attach-host-location <id> [controller]      Attach host USB by location ID
  usb detach <device> [controller]                Detach runtime USB device
  memory info           Get memory balloon info
  memory set <GB>       Set memory target (for example: memory set 8)
  power status          Show guest macOS sleep/display-sleep settings
  power keep-awake      Disable guest display sleep, system sleep, and screen saver
  power allow-sleep [minutes]  Restore guest sleep timers (default: 10)
  snapshot list         List snapshots
  snapshot save <name>  Save snapshot (sync; blocks until complete)
  snapshot save -async <name>  Save snapshot in background; prints op id
  snapshot restore <name> Restore snapshot
  snapshot delete <name>  Delete snapshot
  operations get <id>   Print state of a long-running operation
  operations list       List all known long-running operations
  operations wait <id>  Block until <id> reaches succeeded or failed
  key <keycode> [down|up]  Send keyboard event
  mouse <x> <y> <action>   Send mouse event (action: move|down|up|click)
  text <string>         Type text string
  detect                Detect current screen state (setup_assistant, login, desktop)
  ocr [-region <spec>]  Run OCR on current screen (spec: menu or x1,y1,x2,y2)
  click-text [options] <text>  Find text via OCR and click its center
                        options: -region <spec> -timeout <duration>
  click-menu [options] <menu> <item>  Click menu title, then menu item
                        options: -timeout <duration>
  shared-folders-apply  Reload shared_folders.json into a running VM
  shared-folders-runtime-status  Report runtime shared-folder support
  boot-script <file>    Execute a vzscript automation file
  step                  Interactive step-through mode for Setup Assistant debugging
  setup-assist <user> <pass>  Run Setup Assistant automation

iTerm2 API proxy (WebSocket-to-vsock):
  iterm2-proxy [--port N]     Start WebSocket proxy to guest iTerm2 (default: 1913)
  iterm2-proxy-stop           Stop the iTerm2 proxy
  iterm2-proxy-status         Check proxy status

Guest agent (gRPC over vsock):
  agent-connect         Connect to guest agent
  agent-ping            Ping guest agent
  agent-info            Get guest system info
  exec [--stream] <cmd> [args...]  Run command in guest (auto-routed by path)
  exec --daemon <cmd>         Run command via root daemon instead
  exec --stream --daemon <cmd> Stream via root daemon instead
  agent-exec <cmd> [args...]  Legacy alias for exec
  agent-exec-stream <cmd> [args...]  Stream command output (auto-routed by path)
  agent-exec-stream --daemon <cmd>   Stream via root daemon instead
  agent-cp <host> <guest>     Copy file host→guest (streaming)
  agent-cp -from-guest <guest> <host>  Copy file guest→host
  agent-read <path>     Read file from guest (base64)
  agent-write <path> <data>   Write data to file in guest
  agent-shutdown [force] [--wait 30s]  Graceful guest shutdown; optionally wait for stop
  agent-reboot                Reboot guest
  agent-sshd <on|off|start|stop|enable|status>  Manage SSH remote login
  agent-mount-volumes         Mount tagged VirtioFS volumes in guest
  agent-status                Agent health status (daemon + user agent)
  clipboard-status            Clipboard transports and text fallback readiness
  ready [--require <names>]   Run readiness checks (xcode-cli, go, homebrew, ...)
                              Exit 0 = all pass, 1 = some failed, 2 = agent unreachable

Port forwarding:
  port-forward start <hostPort:guestPort>  Forward host TCP to guest vsock
  port-forward stop <hostPort>             Stop a port forward
  port-forward list                        List active port forwards

VM management:
  reset-password <user> <pass>  Reset user password (agent if running, disk if stopped)

Options:
`)
	if fs != nil {
		fs.PrintDefaults()
	}

	fmt.Fprintf(w, `
Examples:
  cove ctl ping
  cove ctl status
  cove ctl server-info
  cove ctl gui status
  cove ctl gui open
  cove ctl vnc status
  cove ctl debug-stub status
  cove ctl disk list
  cove ctl disk swap 0 /tmp/other.img:ro
  cove ctl disk resize 0 96G      # running macOS disk 0 also grows the APFS container
  cove ctl disk resize --preflight 0 96G
  cove ctl usb list
  cove ctl usb attach-storage /tmp/installer.iso:ro
  cove ctl screenshot -o screen.jpg
  cove ctl key 36 down    # Press Return
  cove ctl key 36 up      # Release Return
  cove ctl mouse 0.5 0.5 click  # Click center
  cove ctl text "hello"
  cove ctl click-text -region menu Utilities
  cove ctl click-menu Utilities Terminal
  cove ctl step
  cove ctl -wait 60s agent-ping
  cove ctl agent-shutdown --wait 30s
  cove ctl exec ls /tmp
  cove ctl exec --stream tail -f /var/log/system.log
  cove ctl exec --daemon whoami
  cove ctl -vm smoke ping
  cove ctl ready --require xcode-cli,go,homebrew
  cove ctl ready --require go --json
	`)
}

func printCtlSubcommandUsage(w io.Writer, cmd string, args []string) bool {
	switch cmd {
	case "ping":
		fmt.Fprintln(w, `Usage: cove ctl ping

Test the control socket connection.`)
	case "status":
		fmt.Fprintln(w, `Usage: cove ctl status

Get VM state and capabilities from the control socket.`)
	case "server-info":
		fmt.Fprintln(w, `Usage: cove ctl server-info

Show the cove process that owns this VM control socket.`)
	case "capabilities":
		fmt.Fprintln(w, `Usage: cove ctl capabilities

Print machine-readable control protocol capabilities.`)
	case "screenshot":
		fmt.Fprintln(w, `Usage: cove ctl screenshot [-o file] [file]

Capture the VM screen. Without -o or a file operand, screenshot data is written to stdout.

Set COVE_SCREENSHOT_BACKEND=framebuffer on the cove run process to capture
via the private VZ framebuffer (windowless/headless); the default window
capture path is used as a fallback.`)
	case "display":
		fmt.Fprintln(w, `Usage: cove ctl display

Report explicit run-configured display geometry with configuration_source=run_config.
This is configuration, not the guest's current mode. Empty configuration does
not infer default geometry. Live metrics (present counts, mode, cursor) are
unavailable: available=false and live_metrics_available=false.`)
	case "pause":
		fmt.Fprintln(w, `Usage: cove ctl pause

Pause the running VM.`)
	case "resume":
		fmt.Fprintln(w, `Usage: cove ctl resume

Resume a paused VM.`)
	case "stop":
		fmt.Fprintln(w, `Usage: cove ctl stop

Force stop the VM.`)
	case "request-stop":
		fmt.Fprintln(w, `Usage: cove ctl request-stop [--wait [duration]]

Send an ACPI power-button request and optionally wait for the VM to stop.`)
	case "reboot-to-recovery", "boot-recovery":
		fmt.Fprintln(w, `Usage: cove ctl reboot-to-recovery

Stop the VM and start macOS Recovery.`)
	case "network-info":
		fmt.Fprintln(w, `Usage: cove ctl network-info

Get VM network information such as MAC address, guest IP, and mode.`)
	case "key":
		fmt.Fprintln(w, `Usage: cove ctl key <keycode|name> [down|up]

Send a keyboard event. Named keys include return, tab, space, delete, and escape.`)
	case "mouse":
		fmt.Fprintln(w, `Usage: cove ctl mouse <x> <y> <move|down|up|click>

Send a mouse event to the guest.`)
	case "type", "text":
		fmt.Fprintln(w, `Usage: cove ctl type <text>

Type text into the guest.`)
	case "agent-exec", "exec":
		fmt.Fprintln(w, `Usage: cove ctl exec [--stream] [--daemon] [-o file] [--] <cmd> [args...]

Run a command through the guest agent. Cove flags must precede <cmd>;
all arguments after <cmd> are passed to the guest unchanged.`)
	case "agent-exec-stream":
		fmt.Fprintln(w, `Usage: cove ctl agent-exec-stream [--daemon] <cmd> [args...]

Stream command output through the guest agent. Cove flags must precede <cmd>;
all arguments after <cmd> are passed to the guest unchanged.`)
	case "agent-user-exec":
		fmt.Fprintln(w, `Usage: cove ctl agent-user-exec [-o file] [--] <cmd> [args...]

Run a command through the logged-in user agent. Cove flags must precede <cmd>;
all arguments after <cmd> are passed to the guest unchanged.`)
	case "agent-connect":
		fmt.Fprintln(w, `Usage: cove ctl agent-connect

Connect to the guest agent.`)
	case "agent-ping":
		fmt.Fprintln(w, `Usage: cove ctl agent-ping

Ping the guest agent.`)
	case "agent-info":
		fmt.Fprintln(w, `Usage: cove ctl agent-info

Get guest system information from the agent.`)
	case "agent-read":
		fmt.Fprintln(w, `Usage: cove ctl agent-read <guest-path>

Read a file through the guest agent.`)
	case "agent-write":
		fmt.Fprintln(w, `Usage: cove ctl agent-write <guest-path> <data>

Write data to a guest file through the guest agent.`)
	case "agent-shutdown":
		fmt.Fprintln(w, `Usage: cove ctl agent-shutdown [force] [--wait [duration]]

Request a graceful guest shutdown and optionally wait for VM stop.`)
	case "agent-reboot":
		fmt.Fprintln(w, `Usage: cove ctl agent-reboot

Reboot the guest through the guest agent.`)
	case "agent-sshd":
		fmt.Fprintln(w, `Usage: cove ctl agent-sshd <on|off|start|stop|enable|status>

Manage SSH remote login in the guest.`)
	case "agent-cp":
		fmt.Fprintln(w, `Usage: cove ctl agent-cp [-from-guest] <src> <dst>

Copy files through the guest agent.`)
	case "agent-mount-volumes":
		fmt.Fprintln(w, `Usage: cove ctl agent-mount-volumes

Mount tagged VirtioFS volumes in the guest.`)
	case "clipboard-status":
		fmt.Fprintln(w, `Usage: cove ctl clipboard-status

Show clipboard configuration, text fallback readiness, and transfer limits.
Native SPICE transfer remains unverified until tested in both directions.`)
	case "agent-status":
		fmt.Fprintln(w, `Usage: cove ctl agent-status

Show guest-agent health.`)
	case "detect":
		fmt.Fprintln(w, `Usage: cove ctl detect

Detect the current guest screen state.`)
	case "ocr":
		fmt.Fprintln(w, `Usage: cove ctl ocr [-region <spec>]

Run OCR on the current screen. Region can be menu or x1,y1,x2,y2.`)
	case "click-text":
		fmt.Fprintln(w, `Usage: cove ctl click-text [-region <spec>] [-timeout <duration>] <text>

Find text via OCR and click its center.`)
	case "click-menu":
		fmt.Fprintln(w, `Usage: cove ctl click-menu [-timeout <duration>] <menu> <item>

Click a menu title, then a menu item.`)
	case "boot-script":
		fmt.Fprintln(w, `Usage: cove ctl boot-script <file>

Execute a vzscript automation file.`)
	case "step":
		fmt.Fprintln(w, `Usage: cove ctl step

Start interactive step-through mode for Setup Assistant debugging.`)
	case "setup-assist":
		fmt.Fprintln(w, `Usage: cove ctl setup-assist <user> <pass>

Run Setup Assistant automation.`)
	case "iterm2-proxy":
		fmt.Fprintln(w, `Usage: cove ctl iterm2-proxy [--port N]

Start the WebSocket-to-vsock proxy for guest iTerm2.`)
	case "iterm2-proxy-stop":
		fmt.Fprintln(w, `Usage: cove ctl iterm2-proxy-stop

Stop the iTerm2 proxy.`)
	case "iterm2-proxy-status":
		fmt.Fprintln(w, `Usage: cove ctl iterm2-proxy-status

Check iTerm2 proxy status.`)
	case "gui":
		fmt.Fprintln(w, `Usage: cove ctl gui <status|open|close|backend|capture-backend|input-backend|terminal> [args]

Inspect or control the VM GUI runtime. Windows QEMU VMs also support diagnose.`)
	case "vnc":
		fmt.Fprintln(w, `Usage: cove ctl vnc status

Report VNC server status.`)
	case "debug-stub":
		fmt.Fprintln(w, `Usage: cove ctl debug-stub status

Report debug-stub status.`)
	case "disk":
		if len(args) == 1 && isHelpArg(args[0]) {
			fmt.Fprintln(w, `Usage: cove ctl disk <list|swap|resize> [args]

Manage live runtime storage devices.`)
		} else if len(args) > 1 && args[0] == "resize" && isHelpArg(args[1]) {
			fmt.Fprintln(w, `Usage: cove ctl disk resize [--preflight] <index> <size>

Resize a live disk backing. For macOS disk 0, cove also expands the APFS container through the guest agent.`)
		} else {
			return false
		}
	case "usb":
		fmt.Fprintln(w, `Usage: cove ctl usb <list|attach-storage|attach-host-service|attach-host-location|detach> [args]

Manage live runtime USB controllers and devices.`)
	case "memory":
		fmt.Fprintln(w, `Usage: cove ctl memory <info|set> [args]

Show or set the VM memory balloon target.`)
	case "power":
		fmt.Fprintln(w, `Usage: cove ctl power <status|keep-awake|allow-sleep> [args]

Inspect or change guest macOS sleep settings.`)
	case "snapshot":
		fmt.Fprintln(w, `Usage: cove ctl snapshot <list|save|restore|delete> [args]

Manage VM state snapshots through the control socket.`)
	case "operations":
		fmt.Fprintln(w, `Usage: cove ctl operations <list|get|wait> [id]

Inspect or wait for long-running control operations.`)
	case "port-forward":
		fmt.Fprintln(w, `Usage: cove ctl port-forward <start hostPort:guestPort|stop hostPort|list>

Manage host TCP forwards to the guest.`)
	case "shared-folders-apply":
		fmt.Fprintln(w, `Usage: cove ctl shared-folders-apply

Reload shared_folders.json into a running VM.`)
	case "shared-folders-runtime-status":
		fmt.Fprintln(w, `Usage: cove ctl shared-folders-runtime-status

Report runtime shared-folder support.`)
	case "reset-password":
		fmt.Fprintln(w, `Usage: cove ctl reset-password <user> <pass>

Reset a guest user password.`)
	default:
		return false
	}
	return true
}

// extractCtlSubcommandFlags pulls the ctl-level flags ("-o <file>", "--daemon")
// from subArgs and reports whether --daemon was set. Scanning stops at the
// conventional "--" separator (which is consumed) so flag-shaped values that
// follow it are passed through verbatim to the subcommand's payload — for
// example "agent-exec -- ls --color" forwards "ls" "--color" to the guest
// instead of stealing --color or treating "--" itself as the command name.
func extractCtlSubcommandFlags(subArgs []string, outputFile *string) ([]string, bool, bool) {
	useDaemon := false
	stream := false
	out := subArgs[:0]
	stop := false
	for i := 0; i < len(subArgs); i++ {
		if stop {
			out = append(out, subArgs[i])
			continue
		}
		switch {
		case subArgs[i] == "--":
			stop = true
		case subArgs[i] == "-o" && i+1 < len(subArgs):
			*outputFile = subArgs[i+1]
			i++
		case subArgs[i] == "--daemon" || subArgs[i] == "-daemon":
			useDaemon = true
		case subArgs[i] == "--stream" || subArgs[i] == "-stream":
			stream = true
		default:
			out = append(out, subArgs[i])
		}
	}
	return out, useDaemon, stream
}

func extractCtlExecFlags(args []string, outputFile *string) ([]string, bool, bool) {
	end := 0
	for end < len(args) {
		switch args[end] {
		case "--":
			flags, daemon, stream := extractCtlSubcommandFlags(args[:end+1], outputFile)
			return append(flags, args[end+1:]...), daemon, stream
		case "--daemon", "-daemon", "--stream", "-stream":
			end++
		case "-o":
			if end+1 >= len(args) {
				end = len(args)
			} else {
				end += 2
			}
		default:
			flags, daemon, stream := extractCtlSubcommandFlags(args[:end], outputFile)
			return append(flags, args[end:]...), daemon, stream
		}
	}
	return extractCtlSubcommandFlags(args, outputFile)
}

const ctlShutdownDefaultWait = 30 * time.Second

var ctlShutdownPollInterval = 500 * time.Millisecond

func parseCtlShutdownWaitArgs(args []string, allowForce bool) (force bool, wait time.Duration, err error) {
	sawWait := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "force":
			if !allowForce {
				return false, 0, fmt.Errorf("unexpected argument %q", arg)
			}
			force = true
		case arg == "--wait" || arg == "-wait":
			sawWait = true
			wait = ctlShutdownDefaultWait
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && args[i+1] != "force" {
				parsed, parseErr := time.ParseDuration(args[i+1])
				if parseErr != nil {
					return false, 0, fmt.Errorf("invalid --wait duration %q: %w", args[i+1], parseErr)
				}
				wait = parsed
				i++
			}
		case strings.HasPrefix(arg, "--wait="):
			sawWait = true
			parsed, parseErr := time.ParseDuration(strings.TrimPrefix(arg, "--wait="))
			if parseErr != nil {
				return false, 0, fmt.Errorf("invalid --wait duration %q: %w", strings.TrimPrefix(arg, "--wait="), parseErr)
			}
			wait = parsed
		case strings.HasPrefix(arg, "-wait="):
			sawWait = true
			parsed, parseErr := time.ParseDuration(strings.TrimPrefix(arg, "-wait="))
			if parseErr != nil {
				return false, 0, fmt.Errorf("invalid -wait duration %q: %w", strings.TrimPrefix(arg, "-wait="), parseErr)
			}
			wait = parsed
		default:
			return false, 0, fmt.Errorf("unexpected argument %q", arg)
		}
		if sawWait && wait <= 0 {
			return false, 0, fmt.Errorf("wait duration must be positive")
		}
	}
	return force, wait, nil
}

func parseCtlScreenshotArgs(subArgs []string, outputFile *string) (string, error) {
	format := "jpeg"
	var positional []string
	for i := 0; i < len(subArgs); i++ {
		arg := subArgs[i]
		value := ""
		switch {
		case arg == "-format" || arg == "--format":
			if i+1 >= len(subArgs) {
				return "", fmt.Errorf("screenshot -format requires png, jpeg, or jpg")
			}
			value = subArgs[i+1]
			i++
		case strings.HasPrefix(arg, "-format="):
			value = strings.TrimPrefix(arg, "-format=")
		case strings.HasPrefix(arg, "--format="):
			value = strings.TrimPrefix(arg, "--format=")
		default:
			positional = append(positional, arg)
			continue
		}

		switch strings.ToLower(value) {
		case "png":
			format = "png"
		case "jpeg", "jpg":
			format = "jpeg"
		default:
			return "", fmt.Errorf("screenshot -format must be png, jpeg, or jpg")
		}
	}
	if len(positional) > 0 && *outputFile == "" {
		*outputFile = positional[0]
	}
	return format, nil
}

// ctlCommand handles the "ctl" subcommand for control socket interaction
func ctlCommand(args []string) error {
	fs, socketPath, timeout, outputFile, raw, wait, token := newCtlFlagSet()

	if len(args) > 0 && isHelpArg(args[0]) {
		fs.SetOutput(os.Stdout)
		fs.Usage()
		return nil
	}
	if len(args) > 1 && isHelpArg(args[1]) {
		cmdType := args[0]
		if cmdType == "exec" {
			cmdType = "agent-exec"
		}
		if printCtlSubcommandUsage(os.Stdout, cmdType, args[1:]) {
			return nil
		}
	}
	if len(args) > 2 && args[0] == "disk" && isHelpArg(args[2]) {
		if printCtlSubcommandUsage(os.Stdout, "disk", args[1:]) {
			return nil
		}
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}

	if fs.NArg() < 1 {
		fs.Usage()
		return fmt.Errorf("command required")
	}
	if fs.Arg(0) == "help" {
		fs.SetOutput(os.Stdout)
		fs.Usage()
		return nil
	}

	// If a VM was selected and -socket was not, resolve the socket from the VM
	// dir. ctl skips the startup vmDir resolution (see cli_skip_vmdir.go), so
	// the resolved directory is also tracked here for subcommands that touch
	// VM files directly (reset-password offline injection).
	ctlTarget := currentVMSelection()
	targetVMDir := ""
	var targetError error
	if *socketPath == "" {
		switch {
		case ctlVMFlag != nil && *ctlVMFlag != "":
			dir, err := requireExistingVMForControl(*ctlVMFlag)
			if err != nil {
				return err
			}
			targetVMDir = dir
			*socketPath = GetControlSocketPathForVM(dir)
			ctlTarget = vmSelection{Directory: dir, Name: *ctlVMFlag}
		case strings.TrimSpace(vmName) != "":
			dir, err := requireExistingVMForControl(vmName)
			if err != nil {
				return err
			}
			targetVMDir = dir
			*socketPath = GetControlSocketPathForVM(dir)
			ctlTarget = vmSelection{Directory: dir, Name: vmName}
		case strings.TrimSpace(vmDir) != "":
			targetVMDir = vmDir
			*socketPath = GetControlSocketPathForVM(vmDir)
			ctlTarget = vmSelection{Directory: vmDir, Name: vmName}
		default:
			name, dir, err := resolveTargetVM(VMResolveOptions{Command: "ctl"})
			targetError = err
			if err == nil {
				targetVMDir = dir
				*socketPath = GetControlSocketPathForVM(dir)
				ctlTarget = vmSelection{Directory: dir, Name: name}
			}
		}
	}
	currentCtlTarget = ctlTarget
	defer func() {
		currentCtlTarget = vmSelection{}
	}()

	if fs.NArg() < 1 {
		fs.Usage()
		return fmt.Errorf("command required")
	}

	// Extract subcommand. Copy remaining args so flag extraction can safely
	// modify the slice without aliasing fs.Args()'s backing array.
	cmdType := fs.Arg(0)
	subArgs := append([]string{}, fs.Args()[1:]...)
	if cmdType == "help" {
		fs.SetOutput(os.Stdout)
		fs.Usage()
		return nil
	}
	if ctlVMFlag != nil && *ctlVMFlag == "" && len(subArgs) > 0 {
		if _, ok := vmconfig.ExistingPath(cmdType); ok {
			return fmt.Errorf("unknown ctl command %q; did you mean: cove ctl -vm %s %s", cmdType, cmdType, strings.Join(subArgs, " "))
		}
	}
	if cmdType == "exec" {
		cmdType = "agent-exec"
	}
	if cmdType == "type" {
		cmdType = "text"
	}
	if len(subArgs) > 0 && isHelpArg(subArgs[0]) {
		if printCtlSubcommandUsage(os.Stdout, cmdType, subArgs) {
			return nil
		}
	}
	if cmdType == "disk" && len(subArgs) > 1 && isHelpArg(subArgs[1]) && printCtlSubcommandUsage(os.Stdout, cmdType, subArgs) {
		return nil
	}

	if targetError != nil {
		return targetError
	}

	// Subcommands that own their flag parsing (including --daemon, -o, --) get
	// the raw subArgs before the generic strippers below mangle them.
	if cmdType == "ready" {
		if windowsQEMUCTLVM(targetVMDir) {
			return ctlReadyWindowsQEMU(targetVMDir, subArgs)
		}
		sock := *socketPath
		if sock == "" {
			sock = GetControlSocketPath()
		}
		if strings.TrimSpace(*token) != "" {
			os.Setenv(controlTokenEnvVar, strings.TrimSpace(*token))
		}
		return ctlReady(sock, subArgs)
	}

	var useDaemon, stream bool
	if cmdType == "agent-exec" || cmdType == "agent-exec-stream" || cmdType == "agent-user-exec" {
		subArgs, useDaemon, stream = extractCtlExecFlags(subArgs, outputFile)
	} else {
		subArgs, useDaemon, stream = extractCtlSubcommandFlags(subArgs, outputFile)
	}
	if stream {
		switch cmdType {
		case "agent-exec":
			cmdType = "agent-exec-stream"
		case "agent-exec-stream":
		default:
			return fmt.Errorf("%s does not support --stream", cmdType)
		}
	}

	// Determine socket path
	sock := *socketPath
	if sock == "" {
		sock = GetControlSocketPath()
	}
	if strings.TrimSpace(*token) != "" {
		os.Setenv(controlTokenEnvVar, strings.TrimSpace(*token))
	}
	if handled, err := ctlMaybeHandleWindowsQEMU(targetVMDir, cmdType, subArgs, *timeout, *wait, *raw, *outputFile); handled {
		return err
	}

	switch cmdType {
	case "detect":
		return ctlDetectScreen(sock)
	case "ocr":
		region, err := parseOCROptions(subArgs)
		if err != nil {
			return err
		}
		return ctlOCR(sock, region)
	case "click-text":
		text, region, clickTimeout, err := parseClickTextOptions(subArgs)
		if err != nil {
			return err
		}
		return ctlClickText(sock, text, region, clickTimeout)
	case "click-menu":
		menu, item, clickTimeout, err := parseClickMenuOptions(subArgs)
		if err != nil {
			return err
		}
		return ctlClickMenu(sock, menu, item, clickTimeout)
	case "boot-script":
		if len(subArgs) < 1 {
			return fmt.Errorf("boot-script requires a script file path")
		}
		return ctlBootScript(sock, subArgs[0])
	case "step":
		return ctlStepMode(sock, *outputFile)
	case "setup-assist":
		if len(subArgs) < 2 {
			return fmt.Errorf("setup-assist requires: <username> <password>")
		}
		return ctlSetupAssist(sock, subArgs[0], subArgs[1])
	case "iterm2-proxy":
		return ctlITerm2Proxy(sock, subArgs, *raw)
	case "iterm2-proxy-stop":
		return ctlITerm2ProxyCommand(sock, "iterm2-proxy-stop", *raw)
	case "iterm2-proxy-status":
		return ctlITerm2ProxyCommand(sock, "iterm2-proxy-status", *raw)
	case "gui":
		if len(subArgs) < 1 {
			return fmt.Errorf("gui requires action: status, open, close, backend, capture-backend, input-backend, or terminal")
		}
		action := subArgs[0]
		if isHelpArg(action) {
			printCtlUsage(os.Stderr, fs)
			return nil
		}
		switch action {
		case "status":
			return ctlSimpleCommand(sock, "gui-status", *timeout, *raw)
		case "open":
			return ctlSimpleCommand(sock, "gui-open", *timeout, *raw)
		case "close":
			return ctlSimpleCommand(sock, "gui-close", *timeout, *raw)
		case "backend":
			if len(subArgs) < 2 {
				return fmt.Errorf("gui backend requires mode: auto, framebuffer, or window")
			}
			mode, err := parseAutomationBackend(subArgs[1])
			if err != nil {
				return err
			}
			return ctlSimpleCommand(sock, "gui-backend-"+mode.String(), *timeout, *raw)
		case "capture-backend":
			if len(subArgs) < 2 {
				return fmt.Errorf("gui capture-backend requires mode: auto, framebuffer, or window")
			}
			mode, err := parseAutomationCaptureBackend(subArgs[1])
			if err != nil {
				return err
			}
			return ctlSimpleCommand(sock, "gui-capture-backend-"+mode.String(), *timeout, *raw)
		case "input-backend":
			if len(subArgs) < 2 {
				return fmt.Errorf("gui input-backend requires mode: auto, direct, or window")
			}
			mode, err := parseAutomationInputBackend(subArgs[1])
			if err != nil {
				return err
			}
			return ctlSimpleCommand(sock, "gui-input-backend-"+mode.inputString(), *timeout, *raw)
		case "terminal":
			return ctlGUITerminal(sock, subArgs[1:])
		case "diagnose":
			return fmt.Errorf("gui diagnose requires a Windows QEMU VM; use cove ctl screenshot and cove ctl detect for this VM")
		default:
			return fmt.Errorf("unknown gui action: %s (use status, open, close, backend, capture-backend, input-backend, or terminal)", action)
		}
	case "vnc":
		if len(subArgs) < 1 {
			return fmt.Errorf("vnc requires action: status")
		}
		switch subArgs[0] {
		case "status":
			return ctlSimpleCommand(sock, "vnc-status", *timeout, *raw)
		default:
			return fmt.Errorf("unknown vnc action: %s (use status; start VNC with cove run -vnc :5901 -vnc-password <password>)", subArgs[0])
		}
	case "display":
		return ctlSimpleCommand(sock, "display", *timeout, *raw)
	case "debug-stub":
		if len(subArgs) < 1 {
			return fmt.Errorf("debug-stub requires action: status")
		}
		switch subArgs[0] {
		case "status":
			return ctlSimpleCommand(sock, "debug-stub-status", *timeout, *raw)
		default:
			return fmt.Errorf("unknown debug-stub action: %s (use status)", subArgs[0])
		}
	case "disk":
		return ctlRuntimeDiskCommand(sock, subArgs, *timeout, *raw)
	case "usb":
		return ctlRuntimeUSBCommand(sock, subArgs, *timeout, *raw)
	case "power":
		return ctlPowerCommand(sock, subArgs, *timeout, *raw)
	case "network-info":
		return ctlNetworkInfoCommand(sock, *timeout, *raw)
	}

	// Build proto request
	req := &controlpb.ControlRequest{Type: cmdType}
	req.AuthToken = resolveControlTokenForSocket(sock)
	var shutdownWait time.Duration

	switch cmdType {
	case "ping", "status", "server-info", "capabilities", "pause", "resume", "stop", "reboot-to-recovery", "boot-recovery", "shared-folders-apply", "shared-folders-runtime-status":
		// No payload needed

	case "request-stop":
		_, wait, err := parseCtlShutdownWaitArgs(subArgs, false)
		if err != nil {
			return err
		}
		shutdownWait = wait

	case "memory":
		if len(subArgs) < 1 {
			return fmt.Errorf("memory requires action: info or set <GB>")
		}
		action := subArgs[0]
		cmd := &controlpb.MemoryCommand{Action: action}
		if action == "set" {
			if len(subArgs) < 2 {
				return fmt.Errorf("memory set requires size in GB (e.g., memory set 8)")
			}
			var gb float64
			if _, err := fmt.Sscanf(subArgs[1], "%f", &gb); err != nil {
				return fmt.Errorf("invalid size: %s", subArgs[1])
			}
			cmd.SizeGb = gb
		}
		req.Command = &controlpb.ControlRequest_Memory{Memory: cmd}

	case "snapshot":
		if len(subArgs) < 1 {
			return fmt.Errorf("snapshot requires action: list, save, restore, or delete")
		}
		action := subArgs[0]
		rest := subArgs[1:]
		// Strip optional flags from the action's positional args. Currently
		// only "save" recognises -async; flags may appear before or after
		// the snapshot name so scripts can be written either way.
		var async bool
		var positional []string
		for _, a := range rest {
			switch a {
			case "-async", "--async":
				async = true
			default:
				positional = append(positional, a)
			}
		}
		cmd := &controlpb.SnapshotCommand{Action: action, Async: async}
		if action != "list" {
			if len(positional) < 1 {
				return fmt.Errorf("snapshot %s requires a name", action)
			}
			cmd.Name = positional[0]
		}
		if async && action != "save" {
			return fmt.Errorf("snapshot %s does not support -async (only save)", action)
		}
		req.Command = &controlpb.ControlRequest_Snapshot{Snapshot: cmd}

	case "operations":
		if len(subArgs) < 1 {
			return fmt.Errorf("operations requires action: get <id>, list, or wait <id>")
		}
		action := subArgs[0]
		switch action {
		case "list":
			req.Command = &controlpb.ControlRequest_Operations{
				Operations: &controlpb.OperationsCommand{Action: "list"},
			}
		case "get", "wait":
			if len(subArgs) < 2 {
				return fmt.Errorf("operations %s requires an op id", action)
			}
			// "wait" is a CLI-side polling loop; on the wire we send "get".
			req.Command = &controlpb.ControlRequest_Operations{
				Operations: &controlpb.OperationsCommand{Action: "get", Id: subArgs[1]},
			}
			if action == "wait" {
				return runOperationsWait(sock, subArgs[1], *timeout, *raw, *outputFile)
			}
		default:
			return fmt.Errorf("unknown operations action: %s", action)
		}

	case "screenshot":
		format, err := parseCtlScreenshotArgs(subArgs, outputFile)
		if err != nil {
			return err
		}
		req.Command = &controlpb.ControlRequest_Screenshot{
			Screenshot: &controlpb.ScreenshotCommand{
				Scale:   0.5,
				Quality: 60,
				Format:  format,
			},
		}

	case "key":
		if len(subArgs) < 1 {
			return fmt.Errorf("key command requires keycode or key name (e.g., return, tab, space)")
		}
		// Try key name first (return, tab, space, etc.), fall back to numeric keycode
		keySpec := subArgs[0]
		keycode := keyNameToCode(keySpec)
		if keycode == 0 && keySpec != "a" {
			// Not a known name and not "a" — try numeric
			var numCode int
			if _, err := fmt.Sscanf(keySpec, "%d", &numCode); err != nil {
				return fmt.Errorf("unknown key: %q (use a name like return, tab, space, or a numeric keycode)", keySpec)
			}
			keycode = uint16(numCode)
		}
		// Support explicit "down"/"up" for individual events, otherwise send
		// a complete press (down + up) as two sequential requests.
		if len(subArgs) >= 2 && (subArgs[1] == "down" || subArgs[1] == "up") {
			keyDown := subArgs[1] == "down"
			req.Command = &controlpb.ControlRequest_Key{
				Key: &controlpb.KeyCommand{
					KeyCode: uint32(keycode),
					KeyDown: keyDown,
				},
			}
		} else {
			// Full key press: send down, then up as two requests.
			downReq := &controlpb.ControlRequest{
				Type: "key",
				Command: &controlpb.ControlRequest_Key{
					Key: &controlpb.KeyCommand{
						KeyCode: uint32(keycode),
						KeyDown: true,
					},
				},
			}
			resp, err := ctlSendRequest(sock, downReq, *timeout, "key")
			if err != nil {
				return fmt.Errorf("key down: %w", err)
			}
			if !resp.Success {
				return fmt.Errorf("key down: %s", resp.Error)
			}
			time.Sleep(50 * time.Millisecond)
			// Now send key up
			req.Command = &controlpb.ControlRequest_Key{
				Key: &controlpb.KeyCommand{
					KeyCode: uint32(keycode),
					KeyDown: false,
				},
			}
		}

	case "mouse":
		if len(subArgs) < 3 {
			return fmt.Errorf("mouse command requires: x y action")
		}
		var x, y float64
		fmt.Sscanf(subArgs[0], "%f", &x)
		fmt.Sscanf(subArgs[1], "%f", &y)
		action := subArgs[2]
		req.Command = &controlpb.ControlRequest_Mouse{
			Mouse: &controlpb.MouseCommand{
				X:      x,
				Y:      y,
				Action: action,
			},
		}

	case "text":
		if len(subArgs) < 1 {
			return fmt.Errorf("text command requires string")
		}
		req.Command = &controlpb.ControlRequest_Text{
			Text: &controlpb.TextCommand{
				Text: strings.Join(subArgs, " "),
			},
		}

	// Agent commands
	case "agent-connect", "agent-ping", "agent-info", "agent-reboot", "agent-mount-volumes", "agent-status", "clipboard-status":
		// No payload needed

	case "agent-exec", "agent-user-exec":
		if len(subArgs) < 1 {
			return fmt.Errorf("exec requires at least one argument")
		}
		if cmdType == "agent-user-exec" && useDaemon {
			return fmt.Errorf("agent-user-exec cannot use --daemon")
		}
		if cmdType == "agent-exec" && !useDaemon {
			req.Type = "agent-exec-auto"
		}
		req.Command = &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args: subArgs,
			},
		}

	case "agent-exec-auto":
		return fmt.Errorf("agent-exec-auto is an internal control request; use \"exec\" or \"agent-exec\"")

	case "agent-read":
		if len(subArgs) < 1 {
			return fmt.Errorf("agent-read requires a file path")
		}
		req.Command = &controlpb.ControlRequest_AgentRead{
			AgentRead: &controlpb.AgentFileReadCommand{
				Path: subArgs[0],
			},
		}

	case "agent-write":
		if len(subArgs) < 2 {
			return fmt.Errorf("agent-write requires: <path> <data>")
		}
		req.Command = &controlpb.ControlRequest_AgentWrite{
			AgentWrite: &controlpb.AgentFileWriteCommand{
				Path: subArgs[0],
				Data: base64.StdEncoding.EncodeToString([]byte(subArgs[1])),
			},
		}

	case "agent-shutdown":
		force, wait, err := parseCtlShutdownWaitArgs(subArgs, true)
		if err != nil {
			return err
		}
		shutdownWait = wait
		req.Command = &controlpb.ControlRequest_AgentShutdown{
			AgentShutdown: &controlpb.AgentShutdownCommand{
				Force: force,
			},
		}

	case "agent-sshd":
		if len(subArgs) < 1 {
			return fmt.Errorf("agent-sshd requires: on, off, start, stop, enable, or status")
		}
		action := subArgs[0]
		switch action {
		case "on", "off", "start", "stop", "enable", "status":
		default:
			return fmt.Errorf("agent-sshd action must be on, off, start, stop, enable, or status")
		}
		req.Command = &controlpb.ControlRequest_AgentSshd{
			AgentSshd: &controlpb.AgentSSHDCommand{
				Action: action,
			},
		}

	case "agent-cp":
		if len(subArgs) < 2 {
			return fmt.Errorf("agent-cp requires: <host-path> <guest-path> or -from-guest <guest-path> <host-path>")
		}
		toGuest := true
		if subArgs[0] == "-from-guest" {
			toGuest = false
			subArgs = subArgs[1:]
			if len(subArgs) < 2 {
				return fmt.Errorf("agent-cp -from-guest requires: <guest-path> <host-path>")
			}
		}
		var hostPath, guestPath string
		if toGuest {
			hostPath = subArgs[0]
			guestPath = subArgs[1]
		} else {
			guestPath = subArgs[0]
			hostPath = subArgs[1]
		}
		// Resolve relative host paths.
		if !filepath.IsAbs(hostPath) {
			wd, _ := os.Getwd()
			hostPath = filepath.Join(wd, hostPath)
		}
		req.Command = &controlpb.ControlRequest_AgentCp{
			AgentCp: &controlpb.AgentCopyCommand{
				HostPath:  hostPath,
				GuestPath: guestPath,
				ToGuest:   toGuest,
			},
		}
		*timeout = 10 * time.Minute // large file default

	case "agent-exec-stream":
		if len(subArgs) < 1 {
			return fmt.Errorf("agent-exec-stream requires at least one argument")
		}
		if !useDaemon {
			req.Type = "agent-exec-stream-auto"
		}
		req.Command = &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args: subArgs,
			},
		}
		if *wait > 0 {
			pingReq := &controlpb.ControlRequest{Type: "agent-ping"}
			if err := ctlAgentWithRetry(sock, pingReq, *wait, *timeout, false); err != nil {
				return err
			}
		}
		return ctlExecStream(sock, req, *timeout)

	case "port-forward":
		if len(subArgs) < 1 {
			return fmt.Errorf("usage: ctl port-forward <start hostPort:guestPort | stop hostPort | list>")
		}
		action := subArgs[0]
		pfCmd := &controlpb.PortForwardCommand{Action: action}
		switch action {
		case "start":
			if len(subArgs) < 2 {
				return fmt.Errorf("usage: ctl port-forward start <hostPort:guestPort>")
			}
			parts := strings.SplitN(subArgs[1], ":", 2)
			if len(parts) != 2 {
				return fmt.Errorf("expected hostPort:guestPort, got %q", subArgs[1])
			}
			hp, hpErr := strconv.ParseUint(parts[0], 10, 32)
			if hpErr != nil {
				return fmt.Errorf("invalid host port: %w", hpErr)
			}
			gp, gpErr := strconv.ParseUint(parts[1], 10, 32)
			if gpErr != nil {
				return fmt.Errorf("invalid guest port: %w", gpErr)
			}
			pfCmd.HostPort = uint32(hp)
			pfCmd.GuestPort = uint32(gp)
		case "stop":
			if len(subArgs) < 2 {
				return fmt.Errorf("usage: ctl port-forward stop <hostPort>")
			}
			hp, parseErr := strconv.ParseUint(subArgs[1], 10, 32)
			if parseErr != nil {
				return fmt.Errorf("invalid host port: %w", parseErr)
			}
			pfCmd.HostPort = uint32(hp)
		case "list":
			// no extra args
		default:
			return fmt.Errorf("unknown port-forward action: %s (use start, stop, or list)", action)
		}
		req.Command = &controlpb.ControlRequest_PortForward{
			PortForward: pfCmd,
		}

	case "reset-password":
		if len(subArgs) < 2 {
			return fmt.Errorf("usage: ctl reset-password <username> <new-password>")
		}
		return ctlResetPasswordForVM(ctlTarget, sock, *timeout, subArgs[0], subArgs[1])

	default:
		return fmt.Errorf("unknown command: %s\nRun 'cove ctl help' for usage.", cmdType)
	}

	// For agent commands with -wait, retry until agent is ready
	isAgentCmd := strings.HasPrefix(cmdType, "agent-")
	if isAgentCmd && *wait > 0 {
		return ctlAgentWithRetry(sock, req, *wait, *timeout, *raw)
	}

	// Send request
	resp, err := ctlSendRequest(sock, req, ctlRequestTimeout(fs, *timeout), cmdType)
	if err != nil {
		return err
	}
	if !resp.Success && strings.HasPrefix(cmdType, "agent-") {
		return ctlAgentCommandError(sock, cmdType, resp.Error)
	}
	if err := markAgentCapabilityForCommand(sock, cmdType, resp); err != nil && verbose {
		fmt.Printf("warning: record guest agent capability: %v\n", err)
	}

	if !*raw {
		resp = ctlEnrichResponseForPrint(sock, resp, cmdType)
	}
	if err := ctlPrintResponse(resp, cmdType, *raw, *outputFile); err != nil {
		return err
	}
	if shutdownWait > 0 && resp.Success {
		if targetVMDir == "" && filepath.Base(sock) == "control.sock" {
			targetVMDir = filepath.Dir(sock)
		}
		return ctlWaitForVMStopped(sock, targetVMDir, shutdownWait)
	}
	return nil
}

func ctlRequestTimeout(fs *flag.FlagSet, timeout time.Duration) time.Duration {
	// Windows can spend 15s connecting to the daemon before acknowledging
	// the request. The --wait interval starts after that acknowledgement.
	if fs.Arg(0) == "request-stop" && !flagWasProvided(fs, "timeout") {
		return 20 * time.Second
	}
	return timeout
}

func ctlEnrichResponseForPrint(sock string, resp *controlpb.ControlResponse, cmdType string) *controlpb.ControlResponse {
	if resp == nil || !resp.Success || resp.Data == "" {
		return resp
	}
	switch cmdType {
	case "server-info":
		return ctlEnrichServerInfoResponse(resp)
	case "status":
		return ctlEnrichStatusResponse(sock, resp)
	case "agent-status":
		var status map[string]any
		if err := json.Unmarshal([]byte(resp.Data), &status); err != nil {
			return resp
		}
		info := resolvedVersion()
		status["cliVersion"] = map[string]string{"version": info.Version, "commit": info.Commit, "date": info.Date}
		data, err := json.Marshal(status)
		if err != nil {
			return resp
		}
		out := proto.Clone(resp).(*controlpb.ControlResponse)
		out.Data = string(data)
		out.Result = &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: out.Data}}
		return out
	default:
		return resp
	}
}

func ctlEnrichServerInfoResponse(resp *controlpb.ControlResponse) *controlpb.ControlResponse {
	var info RuntimeServerInfo
	if err := json.Unmarshal([]byte(resp.Data), &info); err != nil {
		return resp
	}
	if !enrichRuntimeServerInfo(&info) {
		return resp
	}
	data, err := json.Marshal(info)
	if err != nil {
		return resp
	}
	out := proto.Clone(resp).(*controlpb.ControlResponse)
	out.Data = string(data)
	return out
}

func ctlEnrichStatusResponse(sock string, resp *controlpb.ControlResponse) *controlpb.ControlResponse {
	var payload map[string]interface{}
	if err := json.Unmarshal([]byte(resp.Data), &payload); err != nil {
		return resp
	}
	if _, ok := payload["ownerPID"]; ok {
		if _, ok := payload["ownerCommand"]; ok {
			return resp
		}
	}
	info, ok := serverInfoForVMProcess(sock)
	if !ok {
		return resp
	}
	if info.PID != 0 {
		payload["ownerPID"] = info.PID
	}
	if info.PPID != 0 {
		payload["ownerPPID"] = info.PPID
	}
	if info.SessionID != 0 {
		payload["ownerSessionID"] = info.SessionID
	}
	if info.Command != "" {
		payload["ownerCommand"] = info.Command
	}
	if info.ParentCommand != "" {
		payload["ownerParentCommand"] = info.ParentCommand
	}
	if info.StartSource != "" {
		payload["startSource"] = info.StartSource
	}
	if info.StartedAt != "" {
		payload["ownerStartedAt"] = info.StartedAt
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return resp
	}
	out := proto.Clone(resp).(*controlpb.ControlResponse)
	out.Data = string(data)
	return out
}

func controlAliasArgs(kind string, args []string) []string {
	out := []string{kind}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-vm" || arg == "--vm":
			if i+1 < len(args) {
				out = append([]string{arg, args[i+1]}, out...)
				i++
				continue
			}
		case strings.HasPrefix(arg, "-vm=") || strings.HasPrefix(arg, "--vm="):
			out = append([]string{arg}, out...)
			continue
		}
		out = append(out, arg)
	}
	if kind == "gui" && !controlAliasHasAction(args) {
		out = append(out, "open")
	}
	if kind == "vnc" && !controlAliasHasAction(args) {
		out = append(out, "status")
	}
	return out
}

func controlAliasHasAction(args []string) bool {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-vm" || arg == "--vm":
			if i+1 < len(args) {
				i++
			}
		case strings.HasPrefix(arg, "-vm=") || strings.HasPrefix(arg, "--vm="):
		default:
			return true
		}
	}
	return false
}

func ctlSimpleCommand(sock, cmdType string, timeout time.Duration, raw bool) error {
	req := &controlpb.ControlRequest{
		Type:      cmdType,
		AuthToken: resolveControlTokenForSocket(sock),
	}
	resp, err := ctlSendRequest(sock, req, timeout, cmdType)
	if err != nil {
		return err
	}
	return ctlPrintResponse(resp, cmdType, raw, "")
}

func ctlNetworkInfoCommand(sock string, timeout time.Duration, raw bool) error {
	req := &controlpb.ControlRequest{
		Type:      "network-info",
		AuthToken: resolveControlTokenForSocket(sock),
	}
	resp, err := ctlSendRequest(sock, req, timeout, "network-info")
	if err != nil {
		return err
	}
	info := networkInfoFromResponse(resp)
	if ctlGuestIsLinux(sock) {
		client := NewControlClient(sock)
		client.SetTimeout(timeout)
		if info.GuestIp == "" {
			if res, err := client.AgentExecTypedTimeout(guestIPProbeArgs(true), nil, "", 5*time.Second); err == nil && res.GetExitCode() == 0 {
				info.GuestIp = parseGuestIP(res.GetStdout())
			}
		}
		if info.MacAddress == "" {
			info.MacAddress = linuxNetworkInfoMAC(sock, client)
		}
	}
	if info != nil {
		data, _ := protojsonMarshaler.Marshal(info)
		resp.Data = string(data)
		resp.Result = &controlpb.ControlResponse_NetworkInfo{NetworkInfo: info}
	}
	return ctlPrintResponse(resp, "network-info", raw, "")
}

func networkInfoFromResponse(resp *controlpb.ControlResponse) *controlpb.NetworkInfoResponse {
	if resp == nil {
		return nil
	}
	if info := resp.GetNetworkInfo(); info != nil {
		return info
	}
	info := &controlpb.NetworkInfoResponse{}
	if resp.Data != "" {
		_ = protojson.Unmarshal([]byte(resp.Data), info)
	}
	return info
}

func linuxNetworkInfoMAC(sock string, client *ControlClient) string {
	vmDirectory := filepath.Dir(sock)
	macPath := filepath.Join(vmDirectory, "mac.address")
	if data, err := os.ReadFile(macPath); err == nil {
		if mac := strings.TrimSpace(string(data)); mac != "" {
			return mac
		}
	}
	res, err := client.AgentExecTypedTimeout(linuxGuestMACProbeArgs(), nil, "", 5*time.Second)
	if err != nil || res.GetExitCode() != 0 {
		return ""
	}
	mac := parseGuestMAC(res.GetStdout())
	if mac == "" {
		return ""
	}
	if err := os.WriteFile(macPath, []byte(mac+"\n"), 0644); err != nil && verbose {
		fmt.Fprintf(os.Stderr, "warning: save linux MAC address: %v\n", err)
	}
	return mac
}

func ctlRuntimeDiskCommand(sock string, args []string, timeout time.Duration, raw bool) error {
	if len(args) < 1 {
		return fmt.Errorf("disk requires action: list, swap, or resize")
	}

	data := map[string]any{}
	switch args[0] {
	case "list":
		data["action"] = "list"
	case "swap":
		if err := denyAppleAppSandboxHostAccess("ctl disk swap"); err != nil {
			return err
		}
		if len(args) < 3 {
			return fmt.Errorf("usage: ctl disk swap <index> <path[:ro|rw]>")
		}
		index, err := parseNonNegativeInt(args[1], "disk index")
		if err != nil {
			return err
		}
		spec, err := ParseUSBStorageFlag(args[2])
		if err != nil {
			return err
		}
		data["action"] = "swap"
		data["index"] = index
		data["path"] = spec.Path
		data["read_only"] = spec.ReadOnly
	case "resize":
		if err := denyAppleAppSandboxHostAccess("ctl disk resize"); err != nil {
			return err
		}
		resizeArgs := args[1:]
		preflightOnly := false
		if len(resizeArgs) > 0 && (resizeArgs[0] == "--preflight" || resizeArgs[0] == "-preflight") {
			preflightOnly = true
			resizeArgs = resizeArgs[1:]
		}
		if len(resizeArgs) != 2 {
			return fmt.Errorf("usage: ctl disk resize [--preflight] <index> <size>")
		}
		index, err := parseNonNegativeInt(resizeArgs[0], "disk index")
		if err != nil {
			return err
		}
		sizeBytes, err := bytefmt.Parse(resizeArgs[1])
		if err != nil {
			return err
		}
		data["action"] = "resize"
		data["index"] = index
		data["size_bytes"] = sizeBytes
		data["preflight_only"] = preflightOnly
	default:
		return fmt.Errorf("unknown disk action: %s (use list, swap, or resize)", args[0])
	}

	resp, err := ctlSendJSON(sock, map[string]any{
		"type": "disk",
		"data": data,
	}, timeout)
	if err != nil {
		return err
	}
	return ctlPrintResponse(resp, "disk", raw, "")
}

func ctlRuntimeUSBCommand(sock string, args []string, timeout time.Duration, raw bool) error {
	if len(args) < 1 {
		return fmt.Errorf("usb requires action: list, attach-storage, attach-host-service, attach-host-location, or detach")
	}

	data := map[string]any{}
	switch args[0] {
	case "list":
		data["action"] = "list"
	case "attach-storage":
		if len(args) < 2 {
			return fmt.Errorf("usage: ctl usb attach-storage <path[:ro|rw]> [controller]")
		}
		spec, err := ParseUSBStorageFlag(args[1])
		if err != nil {
			return err
		}
		controllerIndex, err := parseOptionalNonNegativeInt(args[2:], "controller index")
		if err != nil {
			return err
		}
		data["action"] = "attach-mass-storage"
		data["controller_index"] = controllerIndex
		data["path"] = spec.Path
		data["read_only"] = spec.ReadOnly
	case "attach-host-service":
		if len(args) < 2 {
			return fmt.Errorf("usage: ctl usb attach-host-service <service-id> [controller]")
		}
		serviceID, err := parseUint32(args[1], "service id")
		if err != nil {
			return err
		}
		controllerIndex, err := parseOptionalNonNegativeInt(args[2:], "controller index")
		if err != nil {
			return err
		}
		data["action"] = "attach-passthrough"
		data["controller_index"] = controllerIndex
		data["service_id"] = serviceID
	case "attach-host-location":
		if len(args) < 2 {
			return fmt.Errorf("usage: ctl usb attach-host-location <location-id> [controller]")
		}
		locationID, err := parseUint32(args[1], "location id")
		if err != nil {
			return err
		}
		controllerIndex, err := parseOptionalNonNegativeInt(args[2:], "controller index")
		if err != nil {
			return err
		}
		data["action"] = "attach-passthrough"
		data["controller_index"] = controllerIndex
		data["location_id"] = locationID
	case "detach":
		if len(args) < 2 {
			return fmt.Errorf("usage: ctl usb detach <device-index> [controller]")
		}
		deviceIndex, err := parseNonNegativeInt(args[1], "device index")
		if err != nil {
			return err
		}
		controllerIndex, err := parseOptionalNonNegativeInt(args[2:], "controller index")
		if err != nil {
			return err
		}
		data["action"] = "detach"
		data["controller_index"] = controllerIndex
		data["device_index"] = deviceIndex
	default:
		return fmt.Errorf("unknown usb action: %s (use list, attach-storage, attach-host-service, attach-host-location, or detach)", args[0])
	}

	resp, err := ctlSendJSON(sock, map[string]any{
		"type": "usb",
		"data": data,
	}, timeout)
	if err != nil {
		return err
	}
	return ctlPrintResponse(resp, "usb", raw, "")
}

func parseNonNegativeInt(value, label string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", label, err)
	}
	if n < 0 {
		return 0, fmt.Errorf("%s must be >= 0", label)
	}
	return n, nil
}

func parseOptionalNonNegativeInt(values []string, label string) (int, error) {
	if len(values) == 0 {
		return 0, nil
	}
	if len(values) > 1 {
		return 0, fmt.Errorf("too many arguments")
	}
	return parseNonNegativeInt(values[0], label)
}

func parseUint32(value, label string) (uint32, error) {
	n, err := strconv.ParseUint(value, 0, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid %s: %w", label, err)
	}
	return uint32(n), nil
}

func ctlExecStream(sock string, req *controlpb.ControlRequest, timeout time.Duration) error {
	conn, err := net.DialTimeout("unix", sock, timeout)
	if err != nil {
		return ctlConnectError(sock, err)
	}
	defer conn.Close()

	conn.SetDeadline(time.Now().Add(timeout))

	reqToSend := req
	if req.AuthToken == "" {
		if token := resolveControlTokenForSocket(sock); token != "" {
			reqToSend = proto.Clone(req).(*controlpb.ControlRequest)
			reqToSend.AuthToken = token
		}
	}
	reqBytes, err := protojsonMarshaler.Marshal(reqToSend)
	if err != nil {
		return fmt.Errorf("marshal: %w", err)
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := conn.Write(reqBytes); err != nil {
		return fmt.Errorf("send: %w", err)
	}

	reader := bufio.NewReaderSize(conn, 256*1024)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("receive: %w", err)
		}

		var resp controlpb.ControlResponse
		if err := protojson.Unmarshal([]byte(line), &resp); err != nil {
			return fmt.Errorf("parse response: %w", err)
		}
		if !resp.Success {
			if strings.HasPrefix(req.Type, "agent-") {
				return ctlAgentCommandError(sock, req.Type, resp.Error)
			}
			return fmt.Errorf("command failed: %s", termfilter.Text(resp.Error))
		}
		if resp.Data == "" {
			continue
		}

		var event struct {
			Stream   string `json:"stream"`
			Data     string `json:"data"`
			Done     bool   `json:"done"`
			ExitCode int32  `json:"exitCode"`
		}
		if err := json.Unmarshal([]byte(resp.Data), &event); err != nil {
			fmt.Println(resp.Data)
			continue
		}

		if event.Data != "" {
			chunk, err := base64.StdEncoding.DecodeString(event.Data)
			if err != nil {
				fmt.Print(event.Data)
			} else if event.Stream == "stderr" {
				_, _ = os.Stderr.Write(chunk)
			} else {
				_, _ = os.Stdout.Write(chunk)
			}
		}

		if event.Done {
			if event.ExitCode != 0 {
				return fmt.Errorf("command exited with code %d", event.ExitCode)
			}
			return nil
		}
	}
}

// ctlSendRequest sends a proto request to the control socket and returns the response.
func ctlSendRequest(sock string, req *controlpb.ControlRequest, timeout time.Duration, cmdType string) (*controlpb.ControlResponse, error) {
	return ctlSendRequestUntil(sock, req, timeout, cmdType, time.Time{})
}

func ctlSendRequestUntil(sock string, req *controlpb.ControlRequest, timeout time.Duration, cmdType string, deadline time.Time) (*controlpb.ControlResponse, error) {
	dialTimeout := timeout
	if !deadline.IsZero() {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, fmt.Errorf("control request deadline: %w", os.ErrDeadlineExceeded)
		}
		dialTimeout = min(dialTimeout, remaining)
	}
	conn, err := net.DialTimeout("unix", sock, dialTimeout)
	if err != nil {
		return nil, ctlConnectError(sock, err)
	}
	defer conn.Close()

	// Screenshots may take longer and produce larger responses.
	// Text input may also be slow (80ms per character).
	readTimeout := timeout
	switch cmdType {
	case "screenshot":
		readTimeout = 30 * time.Second
	case "text":
		readTimeout = 60 * time.Second
	}
	readDeadline := time.Now().Add(readTimeout)
	if !deadline.IsZero() && deadline.Before(readDeadline) {
		readDeadline = deadline
	}
	conn.SetDeadline(readDeadline)

	// Marshal and send request
	reqToSend := req
	if req.AuthToken == "" {
		if token := resolveControlTokenForSocket(sock); token != "" {
			reqToSend = proto.Clone(req).(*controlpb.ControlRequest)
			reqToSend.AuthToken = token
		}
	}
	reqBytes, err := protojsonMarshaler.Marshal(reqToSend)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}
	reqBytes = append(reqBytes, '\n')
	if _, err := conn.Write(reqBytes); err != nil {
		return nil, fmt.Errorf("send: %w", err)
	}

	// Read response with larger buffer for screenshots
	reader := bufio.NewReaderSize(conn, 256*1024) // 256KB buffer
	respLine, err := reader.ReadString('\n')
	if err != nil {
		return nil, ctlReceiveError(sock, cmdType, err)
	}

	var resp controlpb.ControlResponse
	if err := protojson.Unmarshal([]byte(respLine), &resp); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	return &resp, nil
}

// ctlSendJSON sends a raw JSON object over the control socket and reads
// the protojson-encoded response. This is used for commands (like OCR)
// that pass parameters in a "data" field not modeled in the proto schema.
func ctlSendJSON(sock string, obj map[string]interface{}, timeout time.Duration) (*controlpb.ControlResponse, error) {
	if token := resolveControlTokenForSocket(sock); token != "" {
		obj["auth_token"] = token
	}
	reqBytes, err := json.Marshal(obj)
	if err != nil {
		return nil, fmt.Errorf("marshal: %w", err)
	}

	conn, err := net.DialTimeout("unix", sock, timeout)
	if err != nil {
		return nil, ctlConnectError(sock, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(timeout))

	reqBytes = append(reqBytes, '\n')
	if _, err := conn.Write(reqBytes); err != nil {
		return nil, fmt.Errorf("send: %w", err)
	}

	reader := bufio.NewReaderSize(conn, 256*1024)
	respLine, err := reader.ReadString('\n')
	if err != nil {
		return nil, ctlReceiveError(sock, fmt.Sprint(obj["type"]), err)
	}

	var resp controlpb.ControlResponse
	if err := protojson.Unmarshal([]byte(respLine), &resp); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}
	return &resp, nil
}

func ctlReceiveError(sock, cmdType string, err error) error {
	msg := fmt.Sprintf("receive %s response", cmdType)
	if strings.HasPrefix(cmdType, "agent-") || cmdType == "exec" {
		msg += fmt.Sprintf("; guest agent may be unavailable, check: cove ctl -socket %s agent-status", sock)
	}
	return fmt.Errorf("%s: %w", msg, err)
}

func resolveControlTokenForSocket(sock string) string {
	if token := strings.TrimSpace(os.Getenv(controlTokenEnvVar)); token != "" {
		return token
	}
	tokenPath := filepath.Join(filepath.Dir(sock), controlTokenFileName)
	token, err := LoadControlTokenFromPath(tokenPath)
	if err != nil {
		return ""
	}
	return token
}

// ctlPrintResponse handles formatting and output of a control response.
func ctlPrintResponse(resp *controlpb.ControlResponse, cmdType string, raw bool, outputFile string) error {
	if raw {
		// protojson escapes C0 controls but not the C1 range.
		data, _ := protojsonMarshaler.Marshal(resp)
		fmt.Println(termfilter.Text(string(data)))
		return nil
	}

	if !resp.Success {
		return fmt.Errorf("command failed: %s", termfilter.Text(resp.Error))
	}

	// Special handling for screenshot
	if cmdType == "screenshot" && resp.Data != "" {
		imgData, err := base64.StdEncoding.DecodeString(resp.Data)
		if err != nil {
			return fmt.Errorf("decode image: %w", err)
		}

		if outputFile != "" {
			if err := os.WriteFile(outputFile, imgData, 0644); err != nil {
				return fmt.Errorf("write file: %w", err)
			}
			fmt.Printf("Screenshot saved to %s (%d bytes)\n", outputFile, len(imgData))
		} else {
			// Write to stdout
			os.Stdout.Write(imgData)
		}
		return nil
	}

	if cmdType == "agent-sshd" {
		if rendered := controlclient.FormatAgentSSHDResponse(resp); rendered != "" {
			fmt.Print(termfilter.Text(rendered))
			return nil
		}
	}

	// Newer commands carry results in typed proto Result fields rather than
	// the legacy resp.Data string. Render those before falling back to Data.
	if rendered := controlclient.FormatOperationsResponse(resp); rendered != "" {
		fmt.Print(termfilter.Text(rendered))
		return nil
	}

	// Print response data. It can carry guest output, so strip
	// controls: JSON escapes C0 but not the C1 range.
	if resp.Data != "" {
		// Try to pretty print JSON
		var parsed interface{}
		if err := json.Unmarshal([]byte(resp.Data), &parsed); err == nil {
			pretty, _ := json.MarshalIndent(parsed, "", "  ")
			fmt.Println(termfilter.Text(string(pretty)))
		} else {
			fmt.Println(termfilter.Text(resp.Data))
		}
	} else {
		fmt.Println("OK")
	}

	return nil
}

// ctlAgentWithRetry retries an agent command until it succeeds or the wait deadline expires.
func ctlAgentWithRetry(sock string, req *controlpb.ControlRequest, wait, timeout time.Duration, raw bool) error {
	deadline := time.Now().Add(wait)
	attempt := 0
	for {
		attempt++
		resp, err := ctlSendRequest(sock, req, timeout, req.Type)
		if err == nil && resp.Success {
			if markErr := markAgentCapabilityForCommand(sock, req.Type, resp); markErr != nil && verbose {
				fmt.Printf("warning: record guest agent capability: %v\n", markErr)
			}
			return ctlPrintResponse(resp, req.Type, raw, "")
		}

		if time.Now().After(deadline) {
			if err != nil {
				return fmt.Errorf("guest agent not ready after %s: %w\n  possible causes:\n  - VM is still booting (try a longer -wait)\n  - agent not installed (run: cove provision-agent)\n  - agent crashed (check /var/log/vz-agent.log inside guest)", wait, err)
			}
			return fmt.Errorf("guest agent not ready after %s: %w", wait, ctlAgentCommandError(sock, req.Type, resp.Error))
		}

		if attempt == 1 {
			fmt.Fprintf(os.Stderr, "Connecting to guest agent (waiting up to %s)...\n", wait)
		}
		time.Sleep(2 * time.Second)
	}
}

func markAgentCapabilityForCommand(sock, cmdType string, resp *controlpb.ControlResponse) error {
	if resp == nil || !resp.Success {
		return nil
	}
	switch cmdType {
	case "agent-ping":
		return agentstate.MarkVerifiedForSocket(sock, agentstate.SourceRuntime)
	default:
		return nil
	}
}

func parseOCROptions(args []string) (string, error) {
	fs := flag.NewFlagSet("ocr", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	region := fs.String("region", "", "OCR region selector")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	if fs.NArg() != 0 {
		return "", fmt.Errorf("ocr: unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if _, err := ocrx.ParseSearchOptions(*region); err != nil {
		return "", err
	}
	return *region, nil
}

func parseGUITerminalOptions(args []string) (string, []string, error) {
	var user string
	for len(args) > 0 {
		switch args[0] {
		case "--":
			args = args[1:]
			if len(args) == 0 {
				return "", nil, fmt.Errorf("gui terminal requires command after --")
			}
			return user, args, nil
		case "--user", "-user":
			if len(args) < 2 || strings.TrimSpace(args[1]) == "" {
				return "", nil, fmt.Errorf("gui terminal --user requires a username")
			}
			user = args[1]
			args = args[2:]
		default:
			return user, args, nil
		}
	}
	return "", nil, fmt.Errorf("gui terminal requires command after --")
}

func ctlGUITerminal(socketPath string, args []string) error {
	user, command, err := parseGUITerminalOptions(args)
	if err != nil {
		return err
	}
	client := NewControlClient(socketPath)
	if err := launchGuestTerminal(client, user, command); err != nil {
		return err
	}
	fmt.Println("opened guest terminal")
	return nil
}

func parseClickTextOptions(args []string) (text, region string, timeout time.Duration, err error) {
	timeout = 10 * time.Second
	var textParts []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-region":
			if i+1 >= len(args) {
				return "", "", 0, fmt.Errorf("click-text: -region requires a value")
			}
			region = args[i+1]
			i++
		case "-timeout":
			if i+1 >= len(args) {
				return "", "", 0, fmt.Errorf("click-text: -timeout requires a value")
			}
			d, parseErr := time.ParseDuration(args[i+1])
			if parseErr != nil {
				return "", "", 0, fmt.Errorf("click-text: invalid timeout %q", args[i+1])
			}
			timeout = d
			i++
		default:
			textParts = append(textParts, args[i])
		}
	}
	if len(textParts) == 0 {
		return "", "", 0, fmt.Errorf("click-text requires text argument")
	}
	if _, err := ocrx.ParseSearchOptions(region); err != nil {
		return "", "", 0, err
	}
	return strings.Join(textParts, " "), region, timeout, nil
}

func parseClickMenuOptions(args []string) (menu, item string, timeout time.Duration, err error) {
	timeout = 10 * time.Second
	var parts []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-timeout":
			if i+1 >= len(args) {
				return "", "", 0, fmt.Errorf("click-menu: -timeout requires a value")
			}
			d, parseErr := time.ParseDuration(args[i+1])
			if parseErr != nil {
				return "", "", 0, fmt.Errorf("click-menu: invalid timeout %q", args[i+1])
			}
			timeout = d
			i++
		default:
			parts = append(parts, args[i])
		}
	}
	if len(parts) != 2 {
		return "", "", 0, fmt.Errorf("click-menu requires exactly 2 arguments: <menu> <item>")
	}
	return parts[0], parts[1], timeout, nil
}

// ctlOCR runs OCR on the current screen and prints all recognized text.
func ctlOCR(socketPath, regionSpec string) error {
	client := NewControlClient(socketPath)
	client.SetTimeout(30 * time.Second)

	img, err := client.Screenshot()
	if err != nil {
		return fmt.Errorf("screenshot: %w", err)
	}
	return ctlOCRImage(img, regionSpec)
}

func ctlOCRImage(img image.Image, regionSpec string) error {
	ocr := ocrx.NewService(false)
	opts, err := ocrx.ParseSearchOptions(regionSpec)
	if err != nil {
		return err
	}
	observations, err := ocr.RecognizeText(img)
	if err != nil {
		return fmt.Errorf("ocr: %w", err)
	}

	if opts.Region != nil {
		filtered := observations[:0]
		for _, obs := range observations {
			if observationInSearchRegion(obs, img.Bounds(), opts.Region) {
				filtered = append(filtered, obs)
			}
		}
		observations = filtered
	}

	if len(observations) == 0 {
		fmt.Println("(no text detected)")
		return nil
	}

	for _, obs := range observations {
		bounds := img.Bounds()
		normX := float64(obs.Center.X) / float64(bounds.Dx())
		normY := float64(obs.Center.Y) / float64(bounds.Dy())
		fmt.Printf("[%.2f] %q at norm(%.3f, %.3f) px(%d, %d)\n",
			obs.Confidence, obs.Text, normX, normY, obs.Center.X, obs.Center.Y)
	}
	return nil
}

// ctlClickText finds text on screen via OCR and clicks its center.
func ctlClickText(socketPath, text, region string, timeout time.Duration) error {
	resp, err := ctlSendOCRWithRegion(socketPath, "ocr-click", text, timeout.String(), region, timeout+10*time.Second)
	if err != nil {
		return err
	}
	if !resp.Success {
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Println(resp.Data)
	return nil
}

func ctlClickMenu(socketPath, menu, item string, timeout time.Duration) error {
	client := NewControlClient(socketPath)
	client.SetTimeout(timeout + 10*time.Second)
	ocr := ocrx.NewService(false)
	return clickMenuItemViaClient(client, ocr, menu, item, timeout)
}

// ctlBootScript loads and executes a vzscript automation file via the control socket.
func ctlBootScript(socketPath, scriptPath string) error {
	data, err := os.ReadFile(scriptPath)
	if err != nil {
		return fmt.Errorf("read script: %w", err)
	}

	if !isVZScriptAutomationFile(scriptPath, data) {
		return unsupportedAutomationScriptError(scriptPath)
	}
	fmt.Printf("Executing vzscript automation from %s\n", scriptPath)
	cfg := vzscriptConfig{
		socketPath: socketPath,
		verbose:    true,
	}
	return runVZScript(data, filepath.Base(scriptPath), cfg)
}

func activateStartupOptionsViaClient(client *ControlClient, ocr *ocrx.Service, timeout time.Duration) error {
	prevCapture, prevInput, err := client.GUIBackends()
	if err != nil {
		prevCapture, prevInput = "auto", "auto"
	}
	if err := client.SetGUIInputBackend("direct"); err != nil {
		return fmt.Errorf("set input backend direct: %w", err)
	}
	defer func() {
		_ = client.SetGUIInputBackend(prevInput)
	}()
	if err := client.SetGUICaptureBackend("window"); err != nil {
		return fmt.Errorf("set capture backend window: %w", err)
	}
	defer func() {
		_ = client.SetGUICaptureBackend(prevCapture)
	}()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		img, err := client.Screenshot()
		if err != nil {
			time.Sleep(time.Second)
			continue
		}

		width := float64(img.Bounds().Dx())
		height := float64(img.Bounds().Dy())
		if width == 0 || height == 0 {
			time.Sleep(250 * time.Millisecond)
			continue
		}

		if continueX, continueY, continueFound := ocr.FindTextWithOptions(img, "Continue", ocrx.SearchOptions{}); continueFound && continueBelongsToOptions(width, continueX) {
			if err := client.KeyPress(KeyCodeReturn); err == nil {
				time.Sleep(100 * time.Millisecond)
				return nil
			}
			time.Sleep(100 * time.Millisecond)
			return client.MouseClick(continueX/width, continueY/height)
		}

		optX, optY, found := ocr.FindTextWithOptions(img, "Options", ocrx.SearchOptions{})
		if !found {
			time.Sleep(time.Second)
			continue
		}
		if ok, err := activateStartupOptionsWithKeyboardViaClient(client, ocr); err != nil {
			return err
		} else if ok {
			return nil
		}
		for _, pt := range startupOptionsTilePoints(width, height, optX, optY) {
			if err := client.MouseClick(startupNorm(pt.X, width), startupNorm(pt.Y, height)); err != nil {
				return err
			}
			continueX, continueY, continueFound := waitForStartupOptionsContinueViaClient(client, ocr, 750*time.Millisecond)
			if continueFound {
				if err := client.MouseClick(startupNorm(continueX, width), startupNorm(continueY, height)); err == nil {
					time.Sleep(100 * time.Millisecond)
					return nil
				}
				if err := client.KeyPress(KeyCodeReturn); err == nil {
					time.Sleep(100 * time.Millisecond)
					return nil
				}
			}
		}
	}

	return fmt.Errorf("timeout activating Recovery Startup Options")
}

func activateStartupOptionsWithKeyboardViaClient(client *ControlClient, ocr *ocrx.Service) (bool, error) {
	for _, key := range []uint16{KeyCodeRightArrow, KeyCodeRightArrow} {
		if err := client.KeyPress(key); err != nil {
			return false, err
		}
		if _, _, found := waitForStartupOptionsContinueViaClient(client, ocr, 750*time.Millisecond); found {
			if err := client.KeyPress(KeyCodeReturn); err != nil {
				return false, err
			}
			time.Sleep(100 * time.Millisecond)
			return true, nil
		}
	}

	return false, nil
}

func waitForStartupOptionsContinueViaClient(client *ControlClient, ocr *ocrx.Service, timeout time.Duration) (float64, float64, bool) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		img, err := client.Screenshot()
		if err != nil {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		width := float64(img.Bounds().Dx())
		if x, y, found := ocr.FindTextWithOptions(img, "Continue", ocrx.SearchOptions{}); found && continueBelongsToOptions(width, x) {
			return x, y, true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return 0, 0, false
}

func startupNorm(v, size float64) float64 {
	if size <= 0 {
		return 0
	}
	n := v / size
	if n < 0 {
		return 0
	}
	if n > 1 {
		return 1
	}
	return n
}

func continueRecoveryLanguageViaClient(client *ControlClient, ocr *ocrx.Service, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	advanced := false
	for time.Now().Before(deadline) {
		img, err := client.Screenshot()
		if err != nil {
			time.Sleep(500 * time.Millisecond)
			continue
		}

		if _, _, found := ocr.FindTextWithOptions(img, "Utilities", ocrx.MenuSearchOptions()); found {
			return nil
		}

		if normX, normY, found := ocr.FindTextNormalizedWithOptions(img, "Continue", ocrx.SearchOptions{}); found {
			if err := client.KeyPress(KeyCodeReturn); err != nil {
				return err
			}
			time.Sleep(500 * time.Millisecond)
			next, err := client.Screenshot()
			if err == nil {
				if _, _, stillVisible := ocr.FindTextWithOptions(next, "Continue", ocrx.SearchOptions{}); stillVisible {
					if err := client.MouseClick(normX, normY); err != nil {
						return err
					}
				}
			}
			advanced = true
			time.Sleep(2 * time.Second)
			continue
		}

		if _, _, found := ocr.FindTextWithOptions(img, "Language", ocrx.SearchOptions{}); !found {
			if advanced {
				return nil
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}

		if err := client.KeyPress(KeyCodeReturn); err != nil {
			return err
		}
		advanced = true
		time.Sleep(2 * time.Second)
	}
	if advanced {
		return fmt.Errorf("timeout leaving Recovery language page")
	}
	return nil
}

func clickMenuItemViaClient(client *ControlClient, ocr *ocrx.Service, menu, item string, timeout time.Duration) error {
	opts := ocrx.MenuSearchOptions()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		// Step 1: click the menu title.
		menuClicked := false
		menuPhaseDeadline := time.Now().Add(3 * time.Second)
		if menuPhaseDeadline.After(deadline) {
			menuPhaseDeadline = deadline
		}
		for time.Now().Before(menuPhaseDeadline) {
			img, err := client.Screenshot()
			if err != nil {
				time.Sleep(200 * time.Millisecond)
				continue
			}
			normX, normY, found := ocr.FindTextNormalizedWithOptions(img, menu, opts)
			if found {
				if err := client.MouseClick(normX, normY); err != nil {
					return err
				}
				menuClicked = true
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		if !menuClicked {
			continue
		}

		// Step 2: click the menu item while the menu is open.
		time.Sleep(250 * time.Millisecond)
		itemPhaseDeadline := time.Now().Add(2 * time.Second)
		if itemPhaseDeadline.After(deadline) {
			itemPhaseDeadline = deadline
		}
		for time.Now().Before(itemPhaseDeadline) {
			img, err := client.Screenshot()
			if err != nil {
				time.Sleep(150 * time.Millisecond)
				continue
			}
			normX, normY, found := ocr.FindTextNormalizedWithOptions(img, item, opts)
			if found {
				return client.MouseClick(normX, normY)
			}
			time.Sleep(150 * time.Millisecond)
		}
	}
	return fmt.Errorf("timeout clicking menu item %q from menu %q", item, menu)
}

// ctlDetectScreen detects the current screen state
func ctlDetectScreen(socketPath string) error {
	client := NewControlClient(socketPath)
	client.SetTimeout(30 * time.Second)

	fmt.Println("Taking screenshot...")
	img, err := client.ScreenshotScaled(0.5)
	if err != nil {
		return fmt.Errorf("screenshot: %w", err)
	}

	// Print debug stats
	stats := DebugScreenAnalysis(img)
	fmt.Printf("Screen analysis:\n")
	fmt.Printf("  Overall brightness: %.1f\n", stats.OverallBrightness)
	fmt.Printf("  Center brightness: %.1f\n", stats.CenterBrightness)
	fmt.Printf("  Corner brightness: %.1f\n", stats.CornerBrightness)
	fmt.Printf("  Top brightness: %.1f\n", stats.TopBrightness)
	fmt.Printf("  Bottom brightness: %.1f\n", stats.BottomBrightness)
	fmt.Printf("  Colorfulness: %.1f\n", stats.Colorfulness)
	fmt.Printf("  Has gradient: %v\n", stats.HasGradient)
	fmt.Printf("  Has dock: %v\n", stats.HasDock)
	fmt.Printf("  Has login elements: %v\n", stats.HasLoginElements)

	state := DetectScreenState(img)
	fmt.Printf("Detected screen state (pixel): %s\n", state)

	// OCR-based detection
	ocr := ocrx.NewService(false)
	ocrState := DetectScreenStateOCR(img, ocr)
	fmt.Printf("Detected screen state (OCR):   %s\n", ocrState)
	effectiveState := state
	if ocrState != ScreenStateUnknown {
		effectiveState = ocrState
	}
	fmt.Printf("Detected screen state:         %s\n", effectiveState)

	// If it looks like Setup Assistant, detect the page with both methods
	if effectiveState == ScreenStateSetupAssistant {
		fullImg, err := client.Screenshot()
		if err == nil {
			page := DetectSetupAssistantPage(fullImg)
			fmt.Printf("Setup Assistant page (pixel): %s\n", page)
			ocrPage := OCRDetectSetupAssistantPage(fullImg, ocr)
			fmt.Printf("Setup Assistant page (OCR):   %s\n", ocrPage)
		}
	}

	return nil
}

func requireAgentExecSuccess(action string, resp *controlpb.ControlResponse) error {
	if resp == nil {
		return fmt.Errorf("%s: empty response", action)
	}
	if !resp.Success {
		if msg := strings.TrimSpace(resp.Error); msg != "" {
			return fmt.Errorf("%s: %s", action, msg)
		}
		return fmt.Errorf("%s: request failed", action)
	}
	if exec := resp.GetAgentExecResult(); exec != nil {
		if exec.GetExitCode() == 0 {
			return nil
		}
		return fmt.Errorf("%s: %s", action, pickReadyDetail(exec.GetStdout(), exec.GetStderr(), int(exec.GetExitCode())))
	}
	result := readyResultFromData(action, resp.Data)
	if result.OK {
		return nil
	}
	return fmt.Errorf("%s: %s", action, result.Detail)
}

// ctlResetPasswordForVM resets a user's password. If the VM is running and
// the guest agent is reachable, it uses dscl inside the guest. Otherwise it
// mounts the disk and stages kcpassword, loginwindow.plist, and a one-shot
// pwreset LaunchDaemon in a single elevated pass.
func ctlResetPasswordForVM(target vmSelection, sock string, timeout time.Duration, username, password string) error {
	if ctlGuestIsLinux(sock) {
		return ctlResetLinuxPassword(sock, timeout, username, password)
	}

	// Try agent first (VM running).
	req := &controlpb.ControlRequest{
		Type: "agent-exec",
		Command: &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args: []string{"dscl", ".", "-passwd", "/Users/" + username, password},
			},
		},
	}
	resp, err := ctlSendRequest(sock, req, timeout, "agent-exec")
	if err == nil && resp.Success {
		if err := requireAgentExecSuccess("reset password", resp); err != nil {
			return err
		}
		// Also update kcpassword for auto-login consistency.
		refreshCmd, cmdErr := autoLoginRefreshCommand(username, password)
		if cmdErr != nil {
			return cmdErr
		}
		kcReq := &controlpb.ControlRequest{
			Type: "agent-exec",
			Command: &controlpb.ControlRequest_AgentExec{
				AgentExec: &controlpb.AgentExecCommand{
					Args: []string{"bash", "-c", refreshCmd},
				},
			},
		}
		kcResp, err := ctlSendRequest(sock, kcReq, timeout, "agent-exec")
		if err != nil {
			return fmt.Errorf("refresh autologin artifacts: %w", err)
		}
		if err := requireAgentExecSuccess("refresh autologin artifacts", kcResp); err != nil {
			return err
		}
		if err := writeLoginScreenCredentialsCache(target.Directory, loginScreenCredentials{
			Username: username,
			Password: password,
		}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: cache autologin credentials: %v\n", err)
		}
		fmt.Printf("Password reset for %s (via guest agent)\n", username)
		return nil
	}

	// Agent not available — try offline disk injection.
	fmt.Println("Guest agent not reachable, attempting offline password reset...")
	if target.Directory == "" {
		return fmt.Errorf("cannot resolve VM directory for offline password reset; pass -vm <name>")
	}
	if err := refuseHardenedMount(target.Directory); err != nil {
		return err
	}
	diskPath := target.diskPath()
	if _, statErr := os.Stat(diskPath); os.IsNotExist(statErr) {
		return fmt.Errorf("vm disk not found: %s", diskPath)
	}

	// Stage all files to a temp dir first; the copies to the mounted volume
	// run in one elevated pass so they land root-owned even though the
	// unprivileged process cannot write system directories on the disk image.
	staging, err := os.MkdirTemp("", "cove-pwreset-")
	if err != nil {
		return fmt.Errorf("create staging dir: %w", err)
	}
	defer os.RemoveAll(staging)

	stage := func(name string, data []byte) (string, error) {
		p := filepath.Join(staging, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			return "", fmt.Errorf("stage %s: %w", name, err)
		}
		return p, nil
	}

	tmpKC, err := stage("kcpassword", pw.EncodeKC(password))
	if err != nil {
		return err
	}
	lwData, err := pw.EncodeLoginWindowPlist(pw.CreateLoginWindowPlist(username))
	if err != nil {
		return fmt.Errorf("encode loginwindow plist: %w", err)
	}
	tmpLW, err := stage("com.apple.loginwindow.plist", lwData)
	if err != nil {
		return err
	}

	// A LaunchDaemon that resets the password on next boot via dscl.
	escapedUserPath := shellEscape("/Users/" + username)
	escapedPassword := shellEscape(password)
	script := fmt.Sprintf(`#!/bin/bash
dscl . -passwd %s %s
rm -f /Library/LaunchDaemons/com.tmc.cove.pwreset.plist /var/db/vz-pwreset.sh
`, escapedUserPath, escapedPassword)
	tmpScript, err := stage("vz-pwreset.sh", []byte(script))
	if err != nil {
		return err
	}

	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>com.tmc.cove.pwreset</string>
	<key>ProgramArguments</key>
	<array>
		<string>/bin/bash</string>
		<string>/var/db/vz-pwreset.sh</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>`
	tmpPlist, err := stage("com.tmc.cove.pwreset.plist", []byte(plist))
	if err != nil {
		return err
	}

	mountPoint, device, dataPart, mountErr := attachAndMountDataVolume(diskPath)
	if mountErr != nil {
		return fmt.Errorf("mount data volume: %w", mountErr)
	}
	defer detachDiskForPath(device, diskPath)

	kcPath := filepath.Join(mountPoint, "private", "etc", "kcpassword")
	lwPath := filepath.Join(mountPoint, "Library", "Preferences", "com.apple.loginwindow.plist")
	scriptPath := filepath.Join(mountPoint, "private", "var", "db", "vz-pwreset.sh")
	plistPath := filepath.Join(mountPoint, "Library", "LaunchDaemons", "com.tmc.cove.pwreset.plist")

	em := &elevatedManifest{
		RemountOwners: []string{dataPart},
		CopyFiles: []elevatedCopy{
			{Src: tmpKC, Dst: kcPath, Mode: "0600", Owner: "root:wheel"},
			{Src: tmpLW, Dst: lwPath, Mode: "0644", Owner: "root:wheel"},
			{Src: tmpScript, Dst: scriptPath, Mode: "0755", Owner: "root:wheel"},
			{Src: tmpPlist, Dst: plistPath, Mode: "0644", Owner: "root:wheel"},
		},
		// launchd silently ignores the pwreset daemon unless it is root:wheel.
		VerifyChownTargets: []string{plistPath, scriptPath},
	}
	if err := runElevated(em, elevationPrompt(
		fmt.Sprintf("Reset password on VM %q.", target.elevationLabel()),
	)); err != nil {
		return fmt.Errorf("write password reset files: %w", err)
	}
	fmt.Printf("Updated kcpassword for auto-login at: %s\n", kcPath)
	fmt.Printf("Staged password reset LaunchDaemon at: %s\n", plistPath)

	if err := writeLoginScreenCredentialsCache(target.Directory, loginScreenCredentials{
		Username: username,
		Password: password,
	}); err != nil {
		fmt.Fprintf(os.Stderr, "warning: cache autologin credentials: %v\n", err)
	}

	fmt.Printf("Password reset staged for %s (will apply on next boot)\n", username)
	return nil
}

func ctlResetLinuxPassword(sock string, timeout time.Duration, username, password string) error {
	checkReq := &controlpb.ControlRequest{
		Type: "agent-exec",
		Command: &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args: []string{"id", "-u", username},
			},
		},
	}
	checkResp, err := ctlSendRequest(sock, checkReq, timeout, "agent-exec")
	if err != nil {
		return fmt.Errorf("linux reset-password requires a running guest agent: %w", err)
	}
	if err := requireLinuxUserExists(username, checkResp); err != nil {
		return err
	}

	req := &controlpb.ControlRequest{
		Type: "agent-exec",
		Command: &controlpb.ControlRequest_AgentExec{
			AgentExec: &controlpb.AgentExecCommand{
				Args: []string{"sh", "-lc", linuxResetPasswordScript(username, password)},
			},
		},
	}
	resp, err := ctlSendRequest(sock, req, timeout, "agent-exec")
	if err != nil {
		return fmt.Errorf("linux reset-password requires a running guest agent: %w", err)
	}
	if err := requireAgentExecSuccess("reset password", resp); err != nil {
		return err
	}
	fmt.Printf("Password reset for %s (via Linux guest agent)\n", username)
	return nil
}

func requireLinuxUserExists(username string, resp *controlpb.ControlResponse) error {
	if resp == nil {
		return fmt.Errorf("check linux user: empty response")
	}
	if !resp.Success {
		if msg := strings.TrimSpace(resp.Error); msg != "" {
			return fmt.Errorf("check linux user: %s", msg)
		}
		return fmt.Errorf("check linux user: request failed")
	}
	if exec := resp.GetAgentExecResult(); exec != nil {
		if exec.GetExitCode() == 0 {
			return nil
		}
		return linuxUserMissingError(username)
	}
	result := readyResultFromData("check linux user", resp.Data)
	if result.OK {
		return nil
	}
	return linuxUserMissingError(username)
}

func linuxUserMissingError(username string) error {
	return fmt.Errorf("user %q does not exist on this VM; create it first with cove ctl agent-exec --daemon -- useradd -m %s", username, username)
}

func linuxResetPasswordScript(username, password string) string {
	return fmt.Sprintf("printf %%s\\\\n %s | chpasswd", shellEscape(username+":"+password))
}

func autoLoginRefreshCommand(username, password string) (string, error) {
	loginWindowData, err := pw.EncodeLoginWindowPlist(pw.CreateLoginWindowPlist(username))
	if err != nil {
		return "", fmt.Errorf("encode loginwindow plist: %w", err)
	}
	kcpasswordB64 := shellEscape(base64.StdEncoding.EncodeToString(pw.EncodeKC(password)))
	loginWindowB64 := shellEscape(base64.StdEncoding.EncodeToString(loginWindowData))
	return fmt.Sprintf(
		"printf %%s %s | base64 -D > /etc/kcpassword && chmod 600 /etc/kcpassword && chown root:wheel /etc/kcpassword && "+
			"printf %%s %s | base64 -D > /Library/Preferences/com.apple.loginwindow.plist && "+
			"chmod 644 /Library/Preferences/com.apple.loginwindow.plist && "+
			"chown root:wheel /Library/Preferences/com.apple.loginwindow.plist",
		kcpasswordB64,
		loginWindowB64,
	), nil
}

// ctlSetupAssist runs the Setup Assistant automation
func ctlSetupAssist(socketPath, username, password string) error {
	if ctlGuestIsLinux(socketPath) {
		return fmt.Errorf("setup-assist is only supported for macOS guests; for Linux use cloud-init or cove up provisioning")
	}

	fmt.Println("=== Setup Assistant Automation ===")
	fmt.Printf("Username: %s\n", username)
	fmt.Println()

	client := NewControlClient(socketPath)
	client.SetTimeout(10 * time.Second)
	if _, err := client.sendRequest(&controlpb.ControlRequest{Type: "gui-input-backend-direct"}); err != nil {
		fmt.Printf("warning: set gui input backend to direct: %v\n", err)
	}

	// Create debug screenshot directory
	saveDir := filepath.Join(".", "setup_assistant_debug")
	fmt.Printf("Debug screenshots will be saved to: %s\n", saveDir)
	fmt.Println()

	assistant := NewSetupAssistant(SetupAssistantOptions{
		SocketPath: socketPath,
		Username:   username,
		Password:   password,
		Admin:      true,
		Verbose:    true,
		SaveDir:    saveDir,
	})

	if err := assistant.Run(); err != nil {
		return fmt.Errorf("setup assistant failed: %w\n  check whether the VM stopped: cove list\n  if it is still running, inspect the last screen: cove ctl -socket %s gui status", err, socketPath)
	}

	success, err := assistant.VerifyProvisioning()
	if err != nil {
		return fmt.Errorf("verification failed: %w", err)
	}

	if success {
		fmt.Println("\nProvisioning appears successful!")
	} else {
		fmt.Println("\nProvisioning may be incomplete. Check the VM screen.")
	}

	return nil
}

// ctlStepMode provides interactive step-through debugging for Setup Assistant
func ctlStepMode(socketPath, outputDir string) error {
	fmt.Println("=== Setup Assistant Step Mode ===")
	fmt.Println("Interactive debugging mode for Setup Assistant navigation")
	fmt.Println()
	fmt.Println("Commands:")
	fmt.Println("  [Enter]    - Detect state and suggest action")
	fmt.Println("  r          - Press Return key")
	fmt.Println("  t          - Press Tab key")
	fmt.Println("  e          - Press Escape key")
	fmt.Println("  s          - Save screenshot")
	fmt.Println("  a <action> - Execute suggested action")
	fmt.Println("  q          - Quit")
	fmt.Println()

	client := NewControlClient(socketPath)
	client.SetTimeout(30 * time.Second)

	// Test connection
	if err := client.Ping(); err != nil {
		return fmt.Errorf("cannot connect to VM: %w", err)
	}
	fmt.Println("Connected to VM control socket")
	fmt.Println()

	reader := bufio.NewReader(os.Stdin)
	stepNum := 0

	for {
		// Detect current state
		fmt.Printf("--- Step %d ---\n", stepNum)

		img, err := client.Screenshot()
		if err != nil {
			fmt.Fprintf(os.Stderr, "error: screenshot: %v\n", err)
		} else {
			screenState := DetectScreenState(img)
			fmt.Printf("Screen state: %s\n", screenState)

			if screenState == ScreenStateDesktop {
				fmt.Println("Reached desktop! Setup complete.")
				return nil
			}

			if screenState == ScreenStateLoginScreen {
				fmt.Println("Reached login screen.")
			}

			if screenState == ScreenStateSetupAssistant || screenState == ScreenStateUnknown {
				page := DetectSetupAssistantPage(img)
				fmt.Printf("Detected page: %s\n", page)
				suggestAction(page)
			}
		}

		fmt.Print("\nCommand (Enter=detect, r=Return, t=Tab, e=Escape, s=save, q=quit): ")
		input, _ := reader.ReadString('\n')
		input = strings.TrimSpace(input)

		switch input {
		case "", "d":
			// Just re-detect (loop continues)
			stepNum++

		case "r":
			fmt.Println("Pressing Return...")
			if err := client.KeyPress(KeyCodeReturn); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
			time.Sleep(500 * time.Millisecond)
			stepNum++

		case "t":
			fmt.Println("Pressing Tab...")
			if err := client.KeyPress(KeyCodeTab); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
			time.Sleep(200 * time.Millisecond)

		case "e":
			fmt.Println("Pressing Escape...")
			if err := client.KeyPress(KeyCodeEscape); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
			time.Sleep(500 * time.Millisecond)
			stepNum++

		case "sp":
			fmt.Println("Pressing Space...")
			if err := client.KeyPress(KeyCodeSpace); err != nil {
				fmt.Fprintf(os.Stderr, "error: %v\n", err)
			}
			time.Sleep(200 * time.Millisecond)

		case "s":
			// Save screenshot
			saveDir := outputDir
			if saveDir == "" {
				saveDir = "."
			}
			filename := filepath.Join(saveDir, fmt.Sprintf("step_%03d_%d.png", stepNum, time.Now().Unix()))
			if img != nil {
				if err := saveScreenshotPNG(img, filename); err != nil {
					fmt.Fprintf(os.Stderr, "error: saving screenshot: %v\n", err)
				} else {
					fmt.Printf("Saved: %s\n", filename)
				}
			} else {
				// Capture fresh
				img, err := client.Screenshot()
				if err != nil {
					fmt.Fprintf(os.Stderr, "error: screenshot: %v\n", err)
				} else {
					if err := saveScreenshotPNG(img, filename); err != nil {
						fmt.Fprintf(os.Stderr, "error: saving screenshot: %v\n", err)
					} else {
						fmt.Printf("Saved: %s\n", filename)
					}
				}
			}

		case "q":
			fmt.Println("Exiting step mode.")
			return nil

		default:
			// Try parsing as text to type
			if strings.HasPrefix(input, "type ") {
				text := strings.TrimPrefix(input, "type ")
				fmt.Printf("Typing: %s\n", text)
				if err := client.TypeText(text); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
				}
			} else if strings.HasPrefix(input, "key ") {
				var keycode int
				fmt.Sscanf(strings.TrimPrefix(input, "key "), "%d", &keycode)
				fmt.Printf("Pressing key %d...\n", keycode)
				if err := client.KeyPress(uint16(keycode)); err != nil {
					fmt.Fprintf(os.Stderr, "error: %v\n", err)
				}
			} else {
				fmt.Println("Unknown command. Use: Enter, r, t, e, s, q, type <text>, key <code>")
			}
		}

		fmt.Println()
	}
}

// suggestAction prints a suggested action for the detected page
func suggestAction(page string) {
	suggestions := map[string]string{
		"hello":           "Press Return to dismiss",
		"language":        "Press Return to accept default (English)",
		"country_region":  "Press Return to accept default country",
		"accessibility":   "Press Escape to skip, then Return to confirm",
		"wifi":            "Press Escape to skip (VM uses NAT)",
		"network":         "Press Escape to skip",
		"migration":       "Tab 3x to 'Not Now', then Return",
		"apple_id":        "Tab 4x to 'Set Up Later', then Return, then Return to confirm",
		"signin":          "Tab 4x to 'Set Up Later', then Return",
		"terms":           "Tab 2x to 'Agree', then Return, then Return to confirm",
		"user_account":    "This is where user account form should be filled",
		"express_setup":   "Tab to 'Customize Settings', then Return",
		"analytics":       "Space to uncheck, Tab, Space, Tab 3x, Return",
		"screen_time":     "Tab to 'Set Up Later', then Return",
		"siri":            "Tab to 'Don't Enable Siri', then Return",
		"touch_id":        "Tab to 'Set Up Later', then Return",
		"choose_look":     "Press Return to accept default",
		"appearance":      "Press Return to accept default",
		"privacy":         "Press Return to continue",
		"filevault":       "Tab to skip, then Return",
		"icloud_keychain": "Tab to skip, then Return",
		"unknown":         "Try: Return, or Tab+Return, or Escape",
	}

	if suggestion, ok := suggestions[page]; ok {
		fmt.Printf("Suggested action: %s\n", suggestion)
	} else {
		fmt.Printf("Suggested action: Try Return or Tab+Return\n")
	}
}

func ctlAgentCommandError(sock, cmdType, detail string) error {
	if ctlAgentErrorLooksGuestFailure(detail) {
		return fmt.Errorf("%s failed: %s", cmdType, detail)
	}
	state, err := ctlVMStatusState(sock, 2*time.Second)
	if err != nil || state == "" {
		return fmt.Errorf("guest agent unavailable: %s", detail)
	}

	switch vmstate.Canonical(state) {
	case "starting", "resuming", "restoring":
		return fmt.Errorf("guest agent unavailable: vm is %s (still booting)\n  retry with: cove ctl -wait 60s %s\n  details: %s", state, cmdType, detail)
	case "paused":
		return fmt.Errorf("guest agent unavailable: vm is paused\n  resume it first: cove ctl resume\n  details: %s", detail)
	case "stopped", "stopping", "error":
		return fmt.Errorf("guest agent unavailable: vm is %s\n  start it first: %s\n  details: %s", state, vmRunHintForSocket(sock), detail)
	case "running":
		return fmt.Errorf("guest agent unavailable while vm is running\n  vm may still be booting or vz-agent may not be installed/started\n  retry with: cove ctl -wait 60s %s\n  install agent if needed: cove provision-agent\n  details: %s", cmdType, detail)
	default:
		return fmt.Errorf("guest agent unavailable: vm state is %s\n  details: %s", state, detail)
	}
}

func ctlAgentErrorLooksGuestFailure(detail string) bool {
	detail = strings.ToLower(strings.TrimSpace(detail))
	if detail == "" {
		return false
	}
	for _, prefix := range []string{
		"not_found:",
		"permission_denied:",
		"already_exists:",
		"invalid_argument:",
		"failed_precondition:",
		"out_of_range:",
		"read: not_found:",
		"write: not_found:",
		"copy: not_found:",
		"read: permission_denied:",
		"write: permission_denied:",
		"copy: permission_denied:",
	} {
		if strings.HasPrefix(detail, prefix) {
			return true
		}
	}
	for _, marker := range []string{
		": no such file or directory",
		": permission denied",
		"exit status ",
		"exit code ",
	} {
		if strings.Contains(detail, marker) {
			return true
		}
	}
	return false
}

func ctlVMStatusState(sock string, timeout time.Duration) (string, error) {
	return ctlVMStatusStateUntil(sock, timeout, time.Time{})
}

func ctlVMStatusStateUntil(sock string, timeout time.Duration, deadline time.Time) (string, error) {
	if !deadline.IsZero() && !time.Now().Before(deadline) {
		return "", fmt.Errorf("control status deadline: %w", os.ErrDeadlineExceeded)
	}
	req := &controlpb.ControlRequest{
		Type:      "status",
		AuthToken: resolveControlTokenForSocket(sock),
	}
	resp, err := ctlSendRequestUntil(sock, req, timeout, "status", deadline)
	if err != nil {
		return "", err
	}
	if !resp.Success {
		return "", fmt.Errorf("status: %s", resp.Error)
	}
	if status := resp.GetStatus(); status != nil {
		return vmstate.Canonical(status.State), nil
	}

	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(resp.Data), &parsed); err != nil {
		return "", fmt.Errorf("parse status: %w", err)
	}
	rawState, _ := parsed["state"].(string)
	return vmstate.Canonical(rawState), nil
}

func ctlWaitForVMStopped(sock, dir string, wait time.Duration) error {
	return ctlWaitForVMStoppedWithStatus(sock, wait, func(timeout time.Duration, deadline time.Time) (string, error) {
		state, err := ctlVMStatusStateUntil(sock, timeout, deadline)
		// After acknowledging shutdown the runner may unlink the socket
		// before we can poll it. Wait for the run lock to be released too.
		if err != nil && runnerExited(dir, sock) {
			return vmstate.Canonical("stopped"), nil
		}
		return state, err
	})
}

func ctlWaitForVMStoppedWithStatus(sock string, wait time.Duration, status func(time.Duration, time.Time) (string, error)) error {
	if wait <= 0 {
		return nil
	}
	deadline := time.Now().Add(wait)
	timeout := max(ctlShutdownPollInterval, 250*time.Millisecond)
	lastState := "unknown"
	var lastErr error
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			if lastErr != nil {
				return fmt.Errorf("shutdown requested but stop not verified after %s (last state: %s): %w", wait, lastState, lastErr)
			}
			return fmt.Errorf("shutdown requested but stop not verified after %s (last state: %s)", wait, lastState)
		}
		state, err := status(min(timeout, remaining), deadline)
		if !time.Now().Before(deadline) && err == nil {
			err = fmt.Errorf("control status deadline: %w", os.ErrDeadlineExceeded)
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = nil
			if state != "" {
				lastState = state
			}
			if state == vmstate.Canonical("stopped") {
				fmt.Printf("VM state: %s\n", state)
				return nil
			}
		}
		sleep := min(ctlShutdownPollInterval, time.Until(deadline))
		if sleep > 0 {
			time.Sleep(sleep)
		}
	}
}

// ctlConnectError wraps a control socket dial error with actionable guidance.
func ctlConnectError(sock string, err error) error {
	dialErr := formatControlSocketDialError(sock, err)
	if dialErr == nil {
		return nil
	}
	if currentCtlTarget.Name != "" && !strings.Contains(dialErr.Error(), currentCtlTarget.Name) {
		msg := dialErr.Error()
		if strings.Contains(msg, "is not running:") {
			return fmt.Errorf("vm is not running: control socket not found at %s (vm %q)\n  start it with: cove -vm %s run", sock, currentCtlTarget.Name, currentCtlTarget.Name)
		}
	}
	return dialErr
}

// saveScreenshotPNG saves an image as PNG
func saveScreenshotPNG(img image.Image, filename string) error {
	f, err := os.Create(filename)
	if err != nil {
		return err
	}
	defer f.Close()

	return png.Encode(f, img)
}

// ctlITerm2Proxy starts the iTerm2 WebSocket proxy via the control socket.
func ctlITerm2Proxy(sock string, args []string, raw bool) error {
	fs := flag.NewFlagSet("iterm2-proxy", flag.ExitOnError)
	port := fs.Int("port", iterm2DefaultPort, "WebSocket listen port")
	if err := fs.Parse(args); err != nil {
		return err
	}

	client := NewControlClient(sock)
	req := &controlpb.ControlRequest{Type: "iterm2-proxy-start"}
	// Pass port in the JSON data field via the legacy raw-JSON path.
	// The server-side handler uses the default port; for non-default
	// ports we use a custom raw JSON approach.
	if *port != iterm2DefaultPort {
		// Send raw JSON directly for port override.
		timeout := client.Timeout()
		conn, err := net.DialTimeout("unix", sock, timeout)
		if err != nil {
			return ctlConnectError(sock, err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(timeout))

		token := resolveControlTokenForSocket(sock)
		rawReq := fmt.Sprintf(`{"type":"iterm2-proxy-start","auth_token":%q,"data":{"port":%d}}`, token, *port)
		if _, err := conn.Write(append([]byte(rawReq), '\n')); err != nil {
			return fmt.Errorf("write: %w", err)
		}
		reader := bufio.NewReader(conn)
		respLine, err := reader.ReadString('\n')
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
		if raw {
			fmt.Print(respLine)
			return nil
		}
		var resp controlpb.ControlResponse
		if err := protojson.Unmarshal([]byte(respLine), &resp); err != nil {
			return fmt.Errorf("parse: %w", err)
		}
		if resp.Error != "" {
			return fmt.Errorf("%s", resp.Error)
		}
		fmt.Println(resp.Data)
		return nil
	}

	resp, err := client.sendRequest(req)
	if err != nil {
		return err
	}
	if raw {
		data, _ := protojson.Marshal(resp)
		fmt.Println(string(data))
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Println(resp.Data)
	return nil
}

// runOperationsWait polls the per-VM operations registry every 500ms until
// the named op reaches a terminal state (succeeded|failed) or the per-call
// timeout is exceeded. Each poll reuses ctlSendRequest with its own dial,
// so transient socket errors during a long-running save (e.g., the VM
// briefly pauses on its dispatch queue) don't abort the wait.
func runOperationsWait(sock, opID string, timeout time.Duration, raw bool, outputFile string) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	const pollInterval = 500 * time.Millisecond
	deadline := time.Now().Add(1 * time.Hour) // wait up to an hour for huge saves; per-call timeout still applies
	for {
		req := &controlpb.ControlRequest{
			Type:      "operations",
			AuthToken: resolveControlTokenForSocket(sock),
			Command: &controlpb.ControlRequest_Operations{
				Operations: &controlpb.OperationsCommand{Action: "get", Id: opID},
			},
		}
		resp, err := ctlSendRequest(sock, req, timeout, "operations")
		if err == nil && resp.Error == "" {
			info := resp.GetOperation()
			if info != nil {
				switch info.Status {
				case "succeeded":
					return ctlPrintResponse(resp, "operations", raw, outputFile)
				case "failed":
					if err := ctlPrintResponse(resp, "operations", raw, outputFile); err != nil {
						return err
					}
					if info.ErrorMessage != "" {
						return fmt.Errorf("operation %s failed: %s", opID, info.ErrorMessage)
					}
					return fmt.Errorf("operation %s failed", opID)
				}
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("operation %s did not complete within %v", opID, time.Since(deadline.Add(-1*time.Hour)))
		}
		time.Sleep(pollInterval)
	}
}

// ctlITerm2ProxyCommand sends a simple iterm2-proxy-* command.
func ctlITerm2ProxyCommand(sock, cmdType string, raw bool) error {
	client := NewControlClient(sock)
	resp, err := client.sendRequest(&controlpb.ControlRequest{Type: cmdType})
	if err != nil {
		return err
	}
	if raw {
		data, _ := protojson.Marshal(resp)
		fmt.Println(string(data))
		return nil
	}
	if resp.Error != "" {
		return fmt.Errorf("%s", resp.Error)
	}
	fmt.Println(resp.Data)
	return nil
}
