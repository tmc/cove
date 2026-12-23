package main

import (
	"fmt"
	"strings"

	"github.com/tmc/cove/internal/vmrun"
	"github.com/tmc/cove/proto/controlpb"
)

// A controlSurface names what a control command touches beyond reading
// VM state or sending input to the guest.
type controlSurface string

const (
	surfaceNone           controlSurface = ""                  // status, input, lifecycle, screenshots
	surfaceAgent          controlSurface = "guest agent"       // cove exec and cp over vsock
	surfaceDiskSwap       controlSurface = "disk swap"         // attach another host disk image
	surfaceUSB            controlSurface = "usb attach"        // host image or host USB device
	surfacePortForward    controlSurface = "port forward"      // host listener or guest-to-host relay
	surfaceHostListener   controlSurface = "host listener"     // iTerm2 proxy
	surfaceSharedFolders  controlSurface = "shared folders"    // host directories into the guest
	surfaceVolumes        controlSurface = "volume mounts"     // host volumes into the guest
	surfaceStateSave      controlSurface = "vm state snapshot" // guest RAM images on the host
	surfaceAgentProvision controlSurface = "agent provisioning"
)

// allowsControlSurface reports whether a run under p may use s at
// runtime. Without a sandbox policy everything is allowed. A sandboxed
// or hardened run keeps the guest agent, status, input and screenshots,
// and refuses everything that adds a host resource to the running VM.
func (p SandboxPolicy) allowsControlSurface(s controlSurface) bool {
	if !p.Active() {
		return true
	}
	switch s {
	case surfaceNone, surfaceAgent:
		return true
	}
	return false
}

// A controlRule maps a command type to the surface it touches. Commands
// whose effect depends on an action list every action they accept;
// any other action is unknown.
type controlRule struct {
	surface controlSurface
	actions map[string]controlSurface
	action  func(req *controlpb.ControlRequest, raw []byte) string
}

func fixed(s controlSurface) controlRule { return controlRule{surface: s} }

// controlRules lists every command type the control server dispatches.
// TestControlRulesComplete fails when a dispatch case is missing here.
var controlRules = map[string]controlRule{
	// HandleStream.
	"agent-cp-stream":        fixed(surfaceAgent),
	"agent-exec-stream":      fixed(surfaceAgent),
	"agent-exec-stream-auto": fixed(surfaceAgent),
	"agent-user-exec-stream": fixed(surfaceAgent),
	"agent-exec-attach":      fixed(surfaceAgent),

	// HandleRaw.
	"ocr":                fixed(surfaceNone),
	"ocr-click":          fixed(surfaceNone),
	"ocr-wait":           fixed(surfaceNone),
	"ocr-gone":           fixed(surfaceNone),
	"ocr-all-text":       fixed(surfaceNone),
	"detect-page":        fixed(surfaceNone),
	"detect-screen":      fixed(surfaceNone),
	"iterm2-proxy-start": fixed(surfaceHostListener),
	"agent-exec-resize":  fixed(surfaceAgent),
	"agent-exec-signal":  fixed(surfaceAgent),
	"disk": {
		action: func(_ *controlpb.ControlRequest, raw []byte) string {
			req, err := parseRuntimeDiskActionRequest(raw)
			if err != nil {
				return ""
			}
			return req.actionName()
		},
		actions: map[string]controlSurface{
			"list":    surfaceNone,
			"inspect": surfaceNone,
			"swap":    surfaceDiskSwap,
			"resize":  surfaceDiskSwap,
		},
	},
	"pit": {
		action: func(_ *controlpb.ControlRequest, raw []byte) string {
			req, err := parsePITActionRequest(raw)
			if err != nil {
				return ""
			}
			return req.Action
		},
		actions: map[string]controlSurface{
			"save": surfaceStateSave,
			"swap": surfaceDiskSwap,
		},
	},
	"usb": {
		action: func(_ *controlpb.ControlRequest, raw []byte) string {
			req, err := parseRuntimeUSBRequest(raw)
			if err != nil {
				return ""
			}
			return req.Action
		},
		actions: map[string]controlSurface{
			string(runtimeUSBActionList):              surfaceNone,
			string(runtimeUSBActionDetach):            surfaceNone,
			string(runtimeUSBActionAttachMassStorage): surfaceUSB,
			string(runtimeUSBActionAttachPassthrough): surfaceUSB,
		},
	},

	// handleAgentCommand.
	"agent-ui-status":     fixed(surfaceAgent),
	"agent-ui-inspect":    fixed(surfaceAgent),
	"agent-ui-find":       fixed(surfaceAgent),
	"agent-tcc-fda-probe": fixed(surfaceAgent),
	"agent-connect":       fixed(surfaceAgent),
	"agent-ping":          fixed(surfaceAgent),
	"agent-info":          fixed(surfaceAgent),
	"agent-exec":          fixed(surfaceAgent),
	"agent-exec-auto":     fixed(surfaceAgent),
	"agent-read":          fixed(surfaceAgent),
	"agent-write":         fixed(surfaceAgent),
	"agent-shutdown":      fixed(surfaceAgent),
	"agent-reboot":        fixed(surfaceAgent),
	"agent-sshd":          fixed(surfaceAgent),
	"agent-cp":            fixed(surfaceAgent),
	"agent-user-exec":     fixed(surfaceAgent),
	"agent-status":        fixed(surfaceAgent),
	"agent-upgrade-stage": fixed(surfaceAgentProvision),
	"agent-mount-volumes": fixed(surfaceVolumes),

	// handleRequest.
	"clipboard-status":                fixed(surfaceNone),
	"screenshot":                      fixed(surfaceNone),
	"vnc-status":                      fixed(surfaceNone),
	"debug-stub-status":               fixed(surfaceNone),
	"server-info":                     fixed(surfaceNone),
	"display":                         fixed(surfaceNone),
	"ping":                            fixed(surfaceNone),
	"status":                          fixed(surfaceNone),
	"capabilities":                    fixed(surfaceNone),
	"window-label":                    fixed(surfaceNone),
	"reboot-to-recovery":              fixed(surfaceNone),
	"boot-recovery":                   fixed(surfaceNone),
	"shared-folders-apply":            fixed(surfaceSharedFolders),
	"shared-folders-apply-native":     fixed(surfaceSharedFolders),
	"shared-folders-runtime-status":   fixed(surfaceNone),
	"workspace-user-observe":          fixed(surfaceAgent),
	"iterm2-proxy-stop":               fixed(surfaceNone),
	"iterm2-proxy-status":             fixed(surfaceNone),
	"gui-open":                        fixed(surfaceNone),
	"gui-close":                       fixed(surfaceNone),
	"gui-status":                      fixed(surfaceNone),
	"gui-backend-auto":                fixed(surfaceNone),
	"gui-backend-framebuffer":         fixed(surfaceNone),
	"gui-backend-window":              fixed(surfaceNone),
	"gui-capture-backend-auto":        fixed(surfaceNone),
	"gui-capture-backend-framebuffer": fixed(surfaceNone),
	"gui-capture-backend-window":      fixed(surfaceNone),
	"gui-input-backend-auto":          fixed(surfaceNone),
	"gui-input-backend-direct":        fixed(surfaceNone),
	"gui-input-backend-window":        fixed(surfaceNone),
	"port-forward": {
		action: func(req *controlpb.ControlRequest, _ []byte) string {
			return req.GetPortForward().GetAction()
		},
		actions: map[string]controlSurface{
			"start":             surfacePortForward,
			"start-udp":         surfacePortForward,
			"start-reverse":     surfacePortForward,
			"start-reverse-udp": surfacePortForward,
			"stop":              surfaceNone,
			"list":              surfaceNone,
		},
	},
	"operations": {
		action: func(req *controlpb.ControlRequest, _ []byte) string {
			return req.GetOperations().GetAction()
		},
		actions: map[string]controlSurface{
			"get":  surfaceNone,
			"list": surfaceNone,
		},
	},
	"text":         fixed(surfaceNone),
	"key":          fixed(surfaceNone),
	"mouse":        fixed(surfaceNone),
	"pause":        fixed(surfaceNone),
	"resume":       fixed(surfaceNone),
	"stop":         fixed(surfaceNone),
	"request-stop": fixed(surfaceNone),
	"network-info": fixed(surfaceNone),
	"snapshot": {
		action: func(req *controlpb.ControlRequest, _ []byte) string {
			return req.GetSnapshot().GetAction()
		},
		actions: map[string]controlSurface{
			"save":    surfaceStateSave,
			"restore": surfaceStateSave,
			"delete":  surfaceStateSave,
			"list":    surfaceNone,
		},
	},
	"memory": {
		action: func(req *controlpb.ControlRequest, _ []byte) string {
			return req.GetMemory().GetAction()
		},
		actions: map[string]controlSurface{
			"info": surfaceNone,
			"set":  surfaceNone,
		},
	},
}

// classifyControl returns the surface a request touches. ok is false
// for a command type or action that controlRules does not list.
func classifyControl(req *controlpb.ControlRequest, raw []byte) (s controlSurface, ok bool) {
	rule, ok := controlRules[req.GetType()]
	if !ok {
		return surfaceNone, false
	}
	if rule.actions == nil {
		return rule.surface, true
	}
	s, ok = rule.actions[rule.action(req, raw)]
	return s, ok
}

// controlPolicy is the policy a ControlServer enforces. It is resolved
// once, from the run's HostConfig, and never fails.
type controlPolicy struct {
	sandbox  SandboxPolicy
	hardened bool
}

func newControlPolicy(hc vmrun.HostConfig) controlPolicy {
	return controlPolicy{sandbox: hostSandboxPolicy(hc), hardened: hc.Hardened}
}

func (p controlPolicy) String() string {
	if p.hardened {
		return "-hardened"
	}
	return "-sandbox-level " + string(p.sandbox.Level)
}

// admit decides whether the policy permits a control request. It
// returns nil to allow it, or the error response to send. Every
// dispatch door calls it before handling the request.
func (p controlPolicy) admit(req *controlpb.ControlRequest, raw []byte) *controlpb.ControlResponse {
	if !p.sandbox.Active() {
		return nil
	}
	s, ok := classifyControl(req, raw)
	if !ok {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("%s: unknown command or action not permitted under %s", describeControl(req, raw), p)}
	}
	if !p.sandbox.allowsControlSurface(s) {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("%s: %s not permitted under %s", describeControl(req, raw), s, p)}
	}
	return nil
}

func describeControl(req *controlpb.ControlRequest, raw []byte) string {
	t := req.GetType()
	if rule, ok := controlRules[t]; ok && rule.action != nil {
		if a := strings.TrimSpace(rule.action(req, raw)); a != "" {
			return t + " " + a
		}
	}
	return t
}
