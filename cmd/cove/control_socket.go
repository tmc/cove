// control_socket.go - Socket-based control for keyboard, mouse, and screenshots

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/dispatch"
	vz "github.com/tmc/apple/virtualization"
	ocrx "github.com/tmc/apple/x/vzkit/ocr"

	controlx "github.com/tmc/cove/internal/control"
	"github.com/tmc/cove/internal/control/operations"
	"github.com/tmc/cove/internal/controlserver"
	"github.com/tmc/cove/internal/vmrun"
	"github.com/tmc/cove/internal/vmstate"
	"github.com/tmc/cove/internal/wintransport"
	controlpb "github.com/tmc/cove/proto/controlpb"
)

const (
	controlTokenFileName = "control.token"
	controlVMDirFileName = "control.vm-dir"
	controlTokenEnvVar   = "VZ_MACOS_CTL_TOKEN"
	controlSocketMaxPath = 103
)

var (
	protojsonMarshaler   = controlx.ProtoJSONMarshaler
	protojsonUnmarshaler = controlx.ProtoJSONUnmarshaler
)

// ControlServer manages the Unix socket for VM control
type ControlServer struct {
	uiMu                sync.Mutex
	uiGeneration        string
	socketPath          string
	vmDir               string
	authToken           string
	controlServer       *controlx.Server
	listener            net.Listener
	vmView              vz.VZVirtualMachineView
	window              appkit.NSWindow
	vm                  vz.VZVirtualMachine
	vmQueue             dispatch.Queue
	mu                  sync.Mutex
	running             atomic.Bool
	capture             controlserver.Capture                    // diff cache + lazy OCR service, self-guarded
	bridge              controlserver.AgentBridge                // agent clients + health state (owns its own mutexes)
	consoleUserOverride func() (string, int, error)              // for tests or overrides
	vmStateOverride     func() (vz.VZVirtualMachineState, error) // for tests or overrides
	network             controlserver.NetworkBridge              // iterm2 proxy, port forwards, HTTP listeners, VNC/debug status
	input               controlserver.InputBridge                // mouse/keyboard delivery
	windowNum           int                                      // cached window number for thread-safe screenshot
	viewContentHeight   int                                      // cached view content height in pixels (excludes title bar)
	windowTitleMu       sync.RWMutex
	windowTitleBase     string
	windowTitleState    string
	windowTitleLabel    string
	life                controlserver.Lifecycle // policy counters
	lifeMu              sync.RWMutex
	lifeDone            chan struct{}
	gui                 VMGUIController
	captureMode         atomic.Int32
	inputMode           atomic.Int32
	runBundleMu         sync.RWMutex
	runBundle           *RunBundle
	metrics             runMetricRecorder
	runConfig           vmrun.RunConfig
	hostConfig          vmrun.HostConfig
	policy              atomic.Pointer[controlPolicy] // nil: no sandbox policy

	opsMu  sync.Mutex                    // guards opsReg lazy init
	opsReg *operations.OperationRegistry // file-backed at <vmDir>/operations/, lazy

	clipboardMonitor clipboardMonitorStatus
	agentDial        agentDialGate
	userAgentDial    agentDialGate
	windowsResolver  windowsVZGuestResolver
	hostPower        hostPowerCoordinator

	versionWarnMu  sync.Mutex
	warnedVersions map[string]bool
}

// NewControlServerWithVMDir creates a new control server bound to a specific VM directory.
func NewControlServerWithVMDir(socketPath, vmDirectory string) *ControlServer {
	if vmDirectory == "" {
		vmDirectory = vmDir
	}
	s := &ControlServer{
		socketPath: socketPath,
		vmDir:      vmDirectory,
	}
	s.startLifecycleContext()
	s.bridge = controlserver.NewAgentBridge(s)
	s.network = controlserver.NewNetworkBridge(s, s.listenGuestVsock)
	s.input = controlserver.NewInputBridge(s)
	s.capture.SetMetrics(s)
	capture, input := resolveAutomationBackends()
	s.setCaptureBackend(capture)
	s.setInputBackend(input)
	return s
}

func (s *ControlServer) SetRunContext(rc vmrun.RunConfig, hc vmrun.HostConfig) {
	if hc.VMDir == "" {
		hc.VMDir = s.vmDir
	}
	policy := newControlPolicy(hc)
	s.mu.Lock()
	s.runConfig = rc
	s.hostConfig = hc
	s.mu.Unlock()
	s.policy.Store(&policy)
}

// controlPolicy returns the policy set by SetRunContext. A server
// without a run context enforces no sandbox policy; every run path
// calls SetRunContext before Start.
func (s *ControlServer) controlPolicy() controlPolicy {
	if p := s.policy.Load(); p != nil {
		return *p
	}
	return controlPolicy{}
}

func (s *ControlServer) lifecycleContext() context.Context {
	s.lifeMu.RLock()
	done := s.lifeDone
	defer s.lifeMu.RUnlock()
	if done == nil {
		return context.Background()
	}
	return lifecycleDoneContext{done: done}
}

func (s *ControlServer) timeoutContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(s.lifecycleContext(), timeout)
}

func (s *ControlServer) startLifecycleContext() context.Context {
	s.lifeMu.Lock()
	if s.lifeDone == nil {
		s.lifeDone = make(chan struct{})
	}
	done := s.lifeDone
	s.lifeMu.Unlock()
	return lifecycleDoneContext{done: done}
}

func (s *ControlServer) shutdownLifecycleContext() {
	s.lifeMu.Lock()
	done := s.lifeDone
	if done != nil {
		close(done)
		s.lifeDone = nil
	}
	s.lifeMu.Unlock()
}

func (s *ControlServer) SetRunBundle(b *RunBundle) {
	s.runBundleMu.Lock()
	s.runBundle = b
	s.runBundleMu.Unlock()
}

func (s *ControlServer) SetMetricsRecorder(r runMetricRecorder) {
	s.runBundleMu.Lock()
	s.metrics = r
	s.runBundleMu.Unlock()
}

func (s *ControlServer) teeControlEvent(reqType string, resp interface{ GetError() string }) {
	s.runBundleMu.RLock()
	b := s.runBundle
	s.runBundleMu.RUnlock()
	if b != nil {
		b.TeeControlEvent(reqType, resp)
	}
}

func (s *ControlServer) EmitCaptureLatency(ctx context.Context, e controlserver.CaptureLatencyEvent) {
	s.runBundleMu.RLock()
	recorder := s.metrics
	s.runBundleMu.RUnlock()
	if recorder != nil {
		recorder.EmitCaptureLatency(ctx, e)
	}
}

func (s *ControlServer) recordMetric(eventType string, started time.Time, status string, extra map[string]any) {
	s.runBundleMu.RLock()
	recorder := s.metrics
	s.runBundleMu.RUnlock()
	if recorder != nil {
		recorder.EmitMetricEvent(eventType, started, status, extra)
	}
}

type lifecycleDoneContext struct {
	done <-chan struct{}
}

func (c lifecycleDoneContext) Deadline() (time.Time, bool) { return time.Time{}, false }

func (c lifecycleDoneContext) Done() <-chan struct{} { return c.done }

func (c lifecycleDoneContext) Err() error {
	select {
	case <-c.done:
		return context.Canceled
	default:
		return nil
	}
}

func (c lifecycleDoneContext) Value(any) any { return nil }

func (s *ControlServer) captureBackend() automationBackendMode {
	return automationBackendMode(s.captureMode.Load())
}

func (s *ControlServer) setCaptureBackend(mode automationBackendMode) {
	s.captureMode.Store(int32(mode))
}

func (s *ControlServer) inputBackend() automationBackendMode {
	return automationBackendMode(s.inputMode.Load())
}

func (s *ControlServer) setInputBackend(mode automationBackendMode) {
	s.inputMode.Store(int32(mode))
}

// inputs returns the input bridge with its host back-channel wired.
// InputBridge carries no mutable state, so direct &ControlServer{}
// tests can lazily construct the bridge here.
func (s *ControlServer) inputs() *controlserver.InputBridge {
	s.input = controlserver.NewInputBridge(s)
	return &s.input
}

func (s *ControlServer) rememberCaptureBounds(img image.Image) {
	s.capture.RememberBounds(img)
}

func (s *ControlServer) lastCaptureBounds() (width, height int) {
	return s.capture.LastBounds()
}

func (s *ControlServer) effectiveVMDir() string {
	if s.vmDir != "" {
		return s.vmDir
	}
	return vmDir
}

// SetVMViewWithWindow sets the VM view and window for input/screenshot operations
func (s *ControlServer) SetVMViewWithWindow(view vz.VZVirtualMachineView, window appkit.NSWindow) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vmView = view
	s.window = window
	if window.ID != 0 {
		s.windowNum = int(window.WindowNumber())
	} else {
		s.windowNum = 0
	}
	if view.ID != 0 {
		s.viewContentHeight = int(vmViewAsNSView(view).Bounds().Size.Height)
	} else {
		s.viewContentHeight = 0
	}
	if verbose {
		fmt.Printf("[control] SetVMViewWithWindow: vmView=%x window=%x windowNum=%d viewH=%d\n",
			view.ID, window.ID, s.windowNum, s.viewContentHeight)
	}
}

// SetVM sets the VM and dispatch queue for lifecycle operations (pause/resume/stop)
func (s *ControlServer) SetVM(vm vz.VZVirtualMachine, queue dispatch.Queue) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vm = vm
	s.vmQueue = queue
}

func (s *ControlServer) setPolicyStartTime(now time.Time) {
	s.life.SetPolicyStartTime(now)
}

func (s *ControlServer) policySnapshot() (time.Time, int64, bool) {
	return s.life.PolicySnapshot()
}

func (s *ControlServer) notePolicyExec() {
	s.life.NotePolicyExec()
}

func (s *ControlServer) markPolicyStopIssued() bool {
	return s.life.MarkPolicyStopIssued()
}

func (s *ControlServer) SetWindowTitleBase(base string) {
	s.windowTitleMu.Lock()
	defer s.windowTitleMu.Unlock()
	s.windowTitleBase = strings.TrimSpace(base)
}

func (s *ControlServer) SetWindowTitleState(state string) {
	s.windowTitleMu.Lock()
	defer s.windowTitleMu.Unlock()
	s.windowTitleState = strings.TrimSpace(state)
}

func (s *ControlServer) SetWindowTitleLabel(label string) {
	s.windowTitleMu.Lock()
	defer s.windowTitleMu.Unlock()
	s.windowTitleLabel = strings.TrimSpace(label)
}

func (s *ControlServer) WindowTitle() string {
	s.windowTitleMu.RLock()
	defer s.windowTitleMu.RUnlock()
	var parts []string
	if s.windowTitleBase != "" {
		parts = append(parts, s.windowTitleBase)
	}
	if s.windowTitleState != "" {
		parts = append(parts, s.windowTitleState)
	}
	if s.windowTitleLabel != "" {
		parts = append(parts, s.windowTitleLabel)
	}
	return strings.Join(parts, " — ")
}

// Start begins listening on the Unix socket
func (s *ControlServer) Start() error {
	lifecycleCtx := s.startLifecycleContext()
	if s.authToken == "" {
		token, err := EnsureControlTokenForVM(s.effectiveVMDir())
		if err != nil {
			return fmt.Errorf("control token: %w", err)
		}
		s.authToken = token
	}
	if err := s.prepareSocketPath(); err != nil {
		return err
	}
	s.setPolicyStartTime(vmLifecycleClock.Now())

	s.controlServer = &controlx.Server{
		SocketPath:    s.socketPath,
		Verbose:       verbose,
		AuthTokenPath: GetControlTokenPathForVM(s.effectiveVMDir()),
		Handler:       s,
		HealthMonitor: func() { s.agentHealthMonitor(lifecycleCtx) },
		AcceptError: func(err error) {
			fmt.Printf("Accept error: %v\n", err)
		},
		Started: func() {
			if verbose {
				fmt.Printf("Control socket listening at: %s\n", s.socketPath)
				fmt.Printf("Control auth token: %s\n", GetControlTokenPathForVM(s.effectiveVMDir()))
			}
		},
	}
	s.running.Store(true)
	s.startHostPowerObserver()
	return s.controlServer.Start(lifecycleCtx)
}

func (s *ControlServer) prepareSocketPath() error {
	if err := os.MkdirAll(filepath.Dir(s.socketPath), 0700); err != nil {
		return fmt.Errorf("create control socket dir: %w", err)
	}
	vmDir := s.effectiveVMDir()
	if !controlSocketUsesVMDir(vmDir, s.socketPath) {
		tokenPath := filepath.Join(filepath.Dir(s.socketPath), controlTokenFileName)
		if err := os.WriteFile(tokenPath, []byte(s.authToken+"\n"), 0600); err != nil {
			return fmt.Errorf("write short control token: %w", err)
		}
		vmDirPath := filepath.Join(filepath.Dir(s.socketPath), controlVMDirFileName)
		if err := os.WriteFile(vmDirPath, []byte(vmDir+"\n"), 0600); err != nil {
			return fmt.Errorf("write short control VM dir: %w", err)
		}
	}
	return nil
}

// Stop closes the control server
func (s *ControlServer) Stop() {
	s.running.Store(false)
	s.stopHostPowerObserver()
	proxyCtx, cancel := s.timeoutContext(5 * time.Second)
	s.network.StopITerm2Proxy(proxyCtx)
	cancel()
	s.shutdownLifecycleContext()
	s.network.StopPortForwards()
	s.network.CloseHTTPListeners()
	if s.listener != nil {
		s.listener.Close()
	}
	if s.controlServer != nil {
		s.controlServer.Stop()
		s.controlServer = nil
	} else {
		os.Remove(s.socketPath)
	}
	s.cleanupShortSocketPath()
}

func (s *ControlServer) cleanupShortSocketPath() {
	if controlSocketUsesVMDir(s.effectiveVMDir(), s.socketPath) {
		return
	}
	dir := filepath.Dir(s.socketPath)
	_ = os.Remove(filepath.Join(dir, controlTokenFileName))
	_ = os.Remove(filepath.Join(dir, controlVMDirFileName))
	_ = os.Remove(dir)
}

func (s *ControlServer) handleConnection(conn net.Conn) {
	controlx.ServeConnection(conn, s)
}

func writeResponse(conn net.Conn, resp *controlpb.ControlResponse) error {
	return controlx.WriteResponse(conn, resp)
}

func populateLegacyRequestPayloads(line string, req *controlpb.ControlRequest) {
	controlx.PopulateLegacyRequestPayloads(line, req)
}

func (s *ControlServer) Authorize(token string) bool {
	return s.authorizeRequest(token)
}

func (s *ControlServer) HandleStream(conn net.Conn, req *controlpb.ControlRequest, raw []byte) (bool, bool) {
	if resp := s.controlPolicy().admit(req, raw); resp != nil {
		writeResponse(conn, resp)
		return true, false
	}
	if req.Type == "agent-cp-stream" {
		s.handleCopyStream(conn, req)
		return true, true
	}
	switch req.Type {
	case "agent-exec-stream", "agent-exec-stream-auto", "agent-user-exec-stream":
		if err := conn.SetDeadline(time.Time{}); err != nil {
			return true, true
		}
		s.handleAgentExecStreamConnection(conn, req)
		return true, false
	}

	if req.Type == "agent-exec-attach" {
		if err := conn.SetDeadline(time.Time{}); err != nil {
			return true, true
		}
		s.handleAgentExecAttachConnection(conn, raw)
		return true, true
	}
	return false, false
}

func (s *ControlServer) HandleRaw(req *controlpb.ControlRequest, raw []byte) (*controlpb.ControlResponse, bool) {
	if resp := s.controlPolicy().admit(req, raw); resp != nil {
		return resp, true
	}
	if req.Type == "ocr" {
		if ocrCmd := req.GetOcr(); ocrCmd != nil {
			mapped := &controlpb.ControlRequest{Type: "ocr-" + ocrCmd.Action}
			fakeJSON, _ := json.Marshal(map[string]any{
				"type": "ocr-" + ocrCmd.Action,
				"data": map[string]string{"text": ocrCmd.Text, "timeout": ocrCmd.Timeout},
			})
			if resp, ok := s.handleOCRSocketCommand(mapped, fakeJSON); ok {
				return resp, true
			}
		}
		return &controlpb.ControlResponse{Error: "missing ocr command payload"}, true
	}

	if resp, ok := s.handleOCRSocketCommand(req, raw); ok {
		return resp, true
	}

	if req.Type == "iterm2-proxy-start" {
		port := parseITerm2ProxyPort(raw)
		if port > 0 {
			return s.handleITerm2ProxyStartWithPort(port), true
		}
		return s.handleITerm2ProxyStart(), true
	}

	switch req.Type {
	case "disk":
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.handleDiskJSONRequest(raw), true
	case "pit":
		return s.handlePITJSONRequest(raw), true
	case "usb":
		return s.handleRuntimeUSBJSONRequest(raw), true
	case "agent-exec-resize":
		return s.handleAgentExecResizeJSON(raw), true
	case "agent-exec-signal":
		return s.handleAgentExecSignalJSON(raw), true
	}
	return nil, false
}

func (s *ControlServer) Handle(req *controlpb.ControlRequest) *controlpb.ControlResponse {
	return s.handleRequest(req)
}

func (s *ControlServer) Event(reqType string, resp *controlpb.ControlResponse) {
	s.teeControlEvent(reqType, resp)
}

func (s *ControlServer) handleRequest(req *controlpb.ControlRequest) *controlpb.ControlResponse {
	// HTTP calls handleRequest directly, without the raw JSON line.
	if resp := s.controlPolicy().admit(req, nil); resp != nil {
		return resp
	}
	// Agent commands use a separate mutex so long-running agent-exec calls
	// don't block non-agent operations (screenshots, key events, etc.).
	if resp, ok := s.handleAgentCommand(req); ok {
		return resp
	}

	// Handle lock-free commands first. These use thread-safe APIs
	// (CGWindowListCreateImage, VM state queries) and must not block
	// behind the mutex — otherwise a slow screenshot holds up ping/status.
	switch req.Type {
	case "clipboard-status":
		return statusControlResponse(s.clipboardStatus())
	case "screenshot":
		cmd := req.GetScreenshot()
		if cmd == nil {
			cmd = &controlpb.ScreenshotCommand{}
		}
		return s.takeScreenshotWithOptions(cmd)
	case "vnc-status":
		return s.handleVNCStatus()
	case "debug-stub-status":
		return s.handleDebugStubStatus()
	case "server-info":
		return s.handleServerInfo()
	case "display":
		return s.handleDisplayStatus()
	case "ping":
		return &controlpb.ControlResponse{Success: true, Data: "pong", Result: &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: "pong"}}}
	case "status":
		return s.getVMStatus()
	case "capabilities":
		return s.getCapabilities()
	case "window-label":
		label := ""
		if cmd := req.GetText(); cmd != nil {
			label = cmd.Text
		}
		s.SetWindowTitleLabel(label)
		return &controlpb.ControlResponse{Success: true, Data: label, Result: &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: label}}}
	case "reboot-to-recovery", "boot-recovery":
		return s.rebootToRecovery()
	case "request-stop":
		return s.requestStopVM()
	case "shared-folders-apply":
		return s.handleSharedFoldersApply()
	case "shared-folders-apply-native":
		return s.handleSharedFoldersApplyMode(false)
	case "workspace-user-observe":
		return s.handleWorkspaceUserObserve(req)
	case "shared-folders-runtime-status":
		return s.handleSharedFoldersRuntimeStatus()
	case "iterm2-proxy-stop":
		return s.handleITerm2ProxyStop()
	case "iterm2-proxy-status":
		return s.handleITerm2ProxyStatus()
	case "gui-open", "gui-close", "gui-status",
		"gui-backend-auto", "gui-backend-framebuffer", "gui-backend-window",
		"gui-capture-backend-auto", "gui-capture-backend-framebuffer", "gui-capture-backend-window",
		"gui-input-backend-auto", "gui-input-backend-direct", "gui-input-backend-window":
		return s.handleGUIRequest(req.Type)
	case "port-forward":
		cmd := req.GetPortForward()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing port-forward command payload"}
		}
		return s.handlePortForward(cmd)
	case "operations":
		cmd := req.GetOperations()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing operations command payload"}
		}
		return s.handleOperationsCommand(cmd)
	}
	if req.Type == "text" {
		cmd := req.GetText()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing text command payload"}
		}
		return s.typeText(cmd)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	switch req.Type {
	case "key":
		cmd := req.GetKey()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing key command payload"}
		}
		return s.sendKeyEvent(cmd)
	case "mouse":
		cmd := req.GetMouse()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing mouse command payload"}
		}
		return s.sendMouseEvent(cmd)
	case "pause":
		return s.pauseVM()
	case "resume":
		return s.resumeVM()
	case "stop":
		return s.stopVM()
	case "snapshot":
		cmd := req.GetSnapshot()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing snapshot command payload"}
		}
		return s.handleSnapshotCommand(cmd)
	case "memory":
		cmd := req.GetMemory()
		if cmd == nil {
			return &controlpb.ControlResponse{Error: "missing memory command payload"}
		}
		return s.handleMemoryCommand(cmd)
	case "network-info":
		return s.handleNetworkInfo()
	default:
		return &controlpb.ControlResponse{Error: fmt.Sprintf("unknown command type: %s\nValid commands include ping, status, capabilities, screenshot, key, mouse, text, pause, resume, stop, snapshot, memory, and network-info.", req.Type)}
	}
}

// getOCR returns the lazily-initialized OCR service.
func (s *ControlServer) getOCR() *ocrx.Service {
	return s.capture.Service(verbose)
}

// ocrDataParams extracts text and timeout from the JSON "data" field.
type ocrDataParams struct {
	Text    string `json:"text"`
	Timeout string `json:"timeout"`
	Region  string `json:"region"`
}

func parseOCRData(rawJSON []byte) ocrDataParams {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(rawJSON, &raw); err != nil {
		return ocrDataParams{}
	}
	blob, ok := raw["data"]
	if !ok {
		return ocrDataParams{}
	}
	var p ocrDataParams
	json.Unmarshal(blob, &p)
	return p
}

// handleOCRSocketCommand handles OCR-related commands that need the raw JSON
// line to extract parameters. Returns (response, true) if handled.
func (s *ControlServer) handleOCRSocketCommand(req *controlpb.ControlRequest, rawJSON []byte) (*controlpb.ControlResponse, bool) {
	switch req.Type {
	case "ocr-click":
		p := parseOCRData(rawJSON)
		if p.Text == "" {
			return &controlpb.ControlResponse{Error: "ocr-click requires text"}, true
		}
		opts, err := ocrx.ParseSearchOptions(p.Region)
		if err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}, true
		}
		timeout := 10 * time.Second
		if p.Timeout != "" {
			if d, err := time.ParseDuration(p.Timeout); err == nil {
				timeout = d
			}
		}
		ocr := s.getOCR()
		if err := s.OCRClickTextWithOptions(ocr, p.Text, timeout, opts); err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}, true
		}
		return &controlpb.ControlResponse{Success: true, Data: fmt.Sprintf("clicked %q", p.Text), Result: &controlpb.ControlResponse_OcrText{OcrText: &controlpb.OCRTextResponse{Text: fmt.Sprintf("clicked %q", p.Text)}}}, true

	case "ocr-wait":
		p := parseOCRData(rawJSON)
		if p.Text == "" {
			return &controlpb.ControlResponse{Error: "ocr-wait requires text"}, true
		}
		opts, err := ocrx.ParseSearchOptions(p.Region)
		if err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}, true
		}
		timeout := 60 * time.Second
		if p.Timeout != "" {
			if d, err := time.ParseDuration(p.Timeout); err == nil {
				timeout = d
			}
		}
		ocr := s.getOCR()
		if err := s.OCRWaitForTextWithOptions(ocr, p.Text, timeout, opts); err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}, true
		}
		return &controlpb.ControlResponse{Success: true, Data: fmt.Sprintf("found %q", p.Text), Result: &controlpb.ControlResponse_OcrText{OcrText: &controlpb.OCRTextResponse{Text: fmt.Sprintf("found %q", p.Text)}}}, true

	case "ocr-gone":
		p := parseOCRData(rawJSON)
		if p.Text == "" {
			return &controlpb.ControlResponse{Error: "ocr-gone requires text"}, true
		}
		opts, err := ocrx.ParseSearchOptions(p.Region)
		if err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}, true
		}
		timeout := 30 * time.Second
		if p.Timeout != "" {
			if d, err := time.ParseDuration(p.Timeout); err == nil {
				timeout = d
			}
		}
		ocr := s.getOCR()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			img, errMsg := s.captureDisplayImage()
			if errMsg != "" {
				time.Sleep(time.Second)
				continue
			}
			_, _, found := ocr.FindTextNormalizedWithOptions(img, p.Text, opts)
			if !found {
				return &controlpb.ControlResponse{Success: true, Data: fmt.Sprintf("%q gone", p.Text), Result: &controlpb.ControlResponse_OcrText{OcrText: &controlpb.OCRTextResponse{Text: fmt.Sprintf("%q gone", p.Text)}}}, true
			}
			time.Sleep(time.Second)
		}
		return &controlpb.ControlResponse{Error: fmt.Sprintf("timeout: text %q still visible", p.Text)}, true

	case "ocr-all-text":
		ocr := s.getOCR()
		text, err := s.OCRAllText(ocr)
		if err != nil {
			return &controlpb.ControlResponse{Error: err.Error()}, true
		}
		return &controlpb.ControlResponse{Success: true, Data: text, Result: &controlpb.ControlResponse_OcrText{OcrText: &controlpb.OCRTextResponse{Text: text}}}, true

	case "detect-page":
		ocr := s.getOCR()
		page := s.OCRDetectPage(ocr)
		return &controlpb.ControlResponse{Success: true, Data: page, Result: &controlpb.ControlResponse_OcrText{OcrText: &controlpb.OCRTextResponse{Text: page}}}, true

	case "detect-screen":
		ocr := s.getOCR()
		img, errMsg := s.captureDisplayImage()
		if errMsg != "" {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("capture: %s", errMsg)}, true
		}
		state := DetectScreenStateOCR(img, ocr)
		return &controlpb.ControlResponse{Success: true, Data: state.String(), Result: &controlpb.ControlResponse_ScreenDetection{ScreenDetection: &controlpb.ScreenDetectionResponse{State: state.String()}}}, true
	}
	return nil, false
}

func (s *ControlServer) authorizeRequest(token string) bool {
	if s.authToken == "" {
		return true
	}
	provided := strings.TrimSpace(token)
	return subtle.ConstantTimeCompare([]byte(provided), []byte(s.authToken)) == 1
}

// sendKeyEvent sends a keyboard event to the VM.
// Uses direct HID report injection via VZVirtualMachine's private
// sendKeyboardEvents:keyboardID: API. This is the same path that
// VZVirtualMachineView.keyDown: uses internally.
// Falls back to NSEvent or CGEvent delivery if HID injection fails.
func (s *ControlServer) sendKeyEvent(cmd *controlpb.KeyCommand) *controlpb.ControlResponse {
	return s.inputs().SendKey(cmd)
}

func (s *ControlServer) sendKeyEventPrimitive(cmd *controlpb.KeyCommand) *controlpb.ControlResponse {
	return s.inputs().SendKeyPrimitive(cmd)
}

func modifierKeySequence(flags uint32) []uint32 {
	var seq []uint32
	if flags&(1<<18) != 0 { // Control
		seq = append(seq, 59)
	}
	if flags&(1<<19) != 0 { // Option
		seq = append(seq, 58)
	}
	if flags&(1<<17) != 0 { // Shift
		seq = append(seq, 56)
	}
	if flags&(1<<20) != 0 { // Command
		seq = append(seq, 55)
	}
	return seq
}

var hidKeyboardDeprecatedEnvLogOnce sync.Once
var sendKeyEventPrivateHook func(*ControlServer, *controlpb.KeyCommand) *controlpb.ControlResponse

func allowHIDKeyboard() bool {
	return !disableHIDKeyboardOptOut()
}

func disableHIDKeyboardOptOut() bool {
	legacy, ok := envBool("VZ_MACOS_EXPERIMENTAL_HID_KEYBOARD")
	if ok {
		hidKeyboardDeprecatedEnvLogOnce.Do(func() {
			fmt.Println("VZ_MACOS_EXPERIMENTAL_HID_KEYBOARD is deprecated; HID keyboard input is enabled by default; use VZ_MACOS_DISABLE_HID_KEYBOARD=1 to disable it")
		})
	}
	if envBoolTrue("VZ_MACOS_DISABLE_HID_KEYBOARD") {
		return true
	}
	if ok && !legacy {
		return true
	}
	return false
}

func envBoolTrue(name string) bool {
	v, ok := envBool(name)
	return ok && v
}

func envBool(name string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	}
	return false, false
}

// sendMouseEvent forwards a mouse event to the input bridge.
func (s *ControlServer) sendMouseEvent(cmd *controlpb.MouseCommand) *controlpb.ControlResponse {
	return s.inputs().SendMouse(cmd)
}

// keyboardEventUnicodeString is a thin forwarder kept for tests in
// package main. The implementation lives alongside the input bridge in
// the controlserver package.
func keyboardEventUnicodeString(cmd *controlpb.KeyCommand) string {
	return controlserver.KeyboardEventUnicodeString(cmd)
}

func mapWindowCapturePointToViewPoint(x, y float64, captureW, captureH int, boundsW, contentH float64) (viewX, viewY float64) {
	if captureW <= 0 || captureH <= 0 || boundsW <= 0 || contentH <= 0 {
		return x, contentH - y
	}

	viewX = x * (boundsW / float64(captureW))

	topInset := float64(captureH) - contentH
	if topInset < 0 {
		topInset = 0
	}
	contentY := y - topInset
	if contentY < 0 {
		contentY = 0
	}
	if contentY > contentH {
		contentY = contentH
	}
	viewY = contentH - contentY
	return viewX, viewY
}

func mapNormalizedWindowCapturePointToViewPoint(x, y float64, captureW, captureH int, boundsW, contentH float64) (viewX, viewY float64) {
	if captureW <= 0 || captureH <= 0 {
		return x * boundsW, (1.0 - y) * contentH
	}
	return mapWindowCapturePointToViewPoint(
		x*float64(captureW),
		y*float64(captureH),
		captureW,
		captureH,
		boundsW,
		contentH,
	)
}

// typeText forwards a text-typing command to the input bridge.
func (s *ControlServer) typeText(cmd *controlpb.TextCommand) *controlpb.ControlResponse {
	return s.inputs().TypeText(cmd)
}

// GetControlSocketPath returns the default socket path
func GetControlSocketPath() string {
	return GetControlSocketPathForVM(vmDir)
}

// GetControlSocketPathForVM returns the control socket path for a specific VM dir.
func GetControlSocketPathForVM(vmDirectory string) string {
	return controlSocketPathForVMWithTemp(vmDirectory, os.TempDir())
}

func controlSocketPathForVMWithTemp(vmDirectory, tempDir string) string {
	path := filepath.Join(vmDirectory, "control.sock")
	if len(path) <= controlSocketMaxPath {
		return path
	}
	sum := sha256.Sum256([]byte(filepath.Clean(vmDirectory)))
	name := "cv" + hex.EncodeToString(sum[:6])
	path = filepath.Join(tempDir, name, "c.sock")
	if len(path) <= controlSocketMaxPath {
		return path
	}
	return filepath.Join(string(filepath.Separator), "tmp", name, "c.sock")
}

func controlSocketUsesVMDir(vmDirectory, socketPath string) bool {
	return filepath.Clean(socketPath) == filepath.Clean(filepath.Join(vmDirectory, "control.sock"))
}

// GetControlTokenPathForVM returns the control token file path for a specific VM dir.
func GetControlTokenPathForVM(vmDirectory string) string {
	return filepath.Join(vmDirectory, controlTokenFileName)
}

// LoadControlTokenFromPath reads a control token file and trims whitespace.
func LoadControlTokenFromPath(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if token == "" {
		return "", fmt.Errorf("empty token in %s", path)
	}
	return token, nil
}

// EnsureControlTokenForVM returns a VM control token, creating one if needed.
// VZ_MACOS_CTL_TOKEN overrides file loading/generation.
func EnsureControlTokenForVM(vmDirectory string) (string, error) {
	if token := strings.TrimSpace(os.Getenv(controlTokenEnvVar)); token != "" {
		tokenPath := GetControlTokenPathForVM(vmDirectory)
		if err := os.MkdirAll(vmDirectory, 0755); err != nil {
			return "", fmt.Errorf("create vm dir %s: %w", vmDirectory, err)
		}
		if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0600); err != nil {
			return "", fmt.Errorf("write %s: %w", tokenPath, err)
		}
		return token, nil
	}

	tokenPath := GetControlTokenPathForVM(vmDirectory)
	token, err := LoadControlTokenFromPath(tokenPath)
	if err == nil {
		return token, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}

	token, err = generateControlToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(vmDirectory, 0755); err != nil {
		return "", fmt.Errorf("create vm dir %s: %w", vmDirectory, err)
	}
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0600); err != nil {
		return "", fmt.Errorf("write %s: %w", tokenPath, err)
	}
	return token, nil
}

func generateControlToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// =============================================================================
// VM lifecycle control commands
// =============================================================================

// getVMStatus returns the current VM state and available operations.
func (s *ControlServer) getVMStatus() *controlpb.ControlResponse {
	if s.vm.ID == 0 || s.vmQueue.Handle() == 0 {
		return &controlpb.ControlResponse{Error: "VM not configured"}
	}

	// VM state queries must be done on the VM's dispatch queue
	var state vz.VZVirtualMachineState
	var canPause, canResume, canStop, canRequestStop bool

	done := make(chan struct{})
	DispatchAsyncQueue(s.vmQueue, func() {
		defer close(done)
		state = vz.VZVirtualMachineState(s.vm.State())
		canPause = s.vm.CanPause()
		canResume = s.vm.CanResume()
		canStop = s.vm.CanStop()
		canRequestStop = s.vm.CanRequestStop()
	})
	<-done

	status := map[string]interface{}{
		"state":          vmstate.Label(state),
		"canPause":       canPause,
		"canResume":      canResume,
		"canStop":        canStop,
		"canRequestStop": canRequestStop,
	}
	startedAt, execCount, stopIssued := s.policySnapshot()
	status["policyStartedAt"] = startedAt.Format(time.RFC3339)
	status["policyExecCount"] = execCount
	status["policyStopIssued"] = stopIssued
	owner := currentRuntimeOwnerInfo()
	status["ownerPID"] = owner.PID
	status["ownerPPID"] = owner.PPID
	status["ownerSessionID"] = owner.SessionID
	status["ownerCommand"] = owner.Command
	status["ownerParentCommand"] = owner.ParentCommand
	status["startSource"] = owner.StartSource
	lastPing := s.bridge.LastPing()
	status["lastPing"] = lastPing.Format(time.RFC3339)

	data, _ := json.Marshal(status)
	return &controlpb.ControlResponse{
		Success: true,
		Data:    string(data),
		Result: &controlpb.ControlResponse_Status{Status: &controlpb.StatusResponse{
			State:          vmstate.Label(state),
			CanPause:       canPause,
			CanResume:      canResume,
			CanStop:        canStop,
			CanRequestStop: canRequestStop,
		}},
	}
}

// pauseVM pauses the VM.
func (s *ControlServer) pauseVM() *controlpb.ControlResponse {
	if s.vm.ID == 0 || s.vmQueue.Handle() == 0 {
		return &controlpb.ControlResponse{Error: "VM not configured"}
	}

	// Check state on VM queue
	var canPause bool
	var state vz.VZVirtualMachineState
	checkDone := make(chan struct{})
	DispatchAsyncQueue(s.vmQueue, func() {
		defer close(checkDone)
		canPause = s.vm.CanPause()
		state = vz.VZVirtualMachineState(s.vm.State())
	})
	<-checkDone

	if !canPause {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("cannot pause VM in state: %s", state.String())}
	}

	errCh := make(chan error, 1)
	DispatchAsyncQueue(s.vmQueue, func() {
		s.vm.PauseWithCompletionHandler(func(err error) {
			errCh <- err
		})
	})

	// Wait for completion with timeout
	select {
	case err := <-errCh:
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("pause failed: %v", err)}
		}
		return &controlpb.ControlResponse{Success: true, Data: "paused", Result: &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: "paused"}}}
	case <-time.After(10 * time.Second):
		return &controlpb.ControlResponse{Error: "pause timed out"}
	}
}

// resumeVM resumes a paused VM.
func (s *ControlServer) resumeVM() *controlpb.ControlResponse {
	if s.vm.ID == 0 || s.vmQueue.Handle() == 0 {
		return &controlpb.ControlResponse{Error: "VM not configured"}
	}

	// Check state on VM queue
	var canResume bool
	var state vz.VZVirtualMachineState
	checkDone := make(chan struct{})
	DispatchAsyncQueue(s.vmQueue, func() {
		defer close(checkDone)
		canResume = s.vm.CanResume()
		state = vz.VZVirtualMachineState(s.vm.State())
	})
	<-checkDone

	if !canResume {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("cannot resume VM in state: %s", state.String())}
	}

	errCh := make(chan error, 1)
	DispatchAsyncQueue(s.vmQueue, func() {
		s.vm.ResumeWithCompletionHandler(func(err error) {
			errCh <- err
		})
	})

	// Wait for completion with timeout
	select {
	case err := <-errCh:
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("resume failed: %v", err)}
		}
		return &controlpb.ControlResponse{Success: true, Data: "resumed", Result: &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: "resumed"}}}
	case <-time.After(10 * time.Second):
		return &controlpb.ControlResponse{Error: "resume timed out"}
	}
}

// stopVM forcefully stops the VM.
func (s *ControlServer) stopVM() *controlpb.ControlResponse {
	if s.vm.ID == 0 || s.vmQueue.Handle() == 0 {
		return &controlpb.ControlResponse{Error: "VM not configured"}
	}

	// Check state on VM queue
	var canStop bool
	var state vz.VZVirtualMachineState
	checkDone := make(chan struct{})
	DispatchAsyncQueue(s.vmQueue, func() {
		defer close(checkDone)
		canStop = s.vm.CanStop()
		state = vz.VZVirtualMachineState(s.vm.State())
	})
	<-checkDone

	if !canStop {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("cannot stop VM in state: %s", state.String())}
	}

	teardownRequestedProxy(s)

	errCh := make(chan error, 1)
	DispatchAsyncQueue(s.vmQueue, func() {
		s.vm.StopWithCompletionHandler(func(err error) {
			errCh <- err
		})
	})

	// Wait for completion with timeout
	select {
	case err := <-errCh:
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("stop failed: %v", err)}
		}
		return &controlpb.ControlResponse{Success: true, Data: "stopped", Result: &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: "stopped"}}}
	case <-time.After(30 * time.Second):
		return &controlpb.ControlResponse{Error: "stop timed out"}
	}
}

func (s *ControlServer) rebootToRecovery() *controlpb.ControlResponse {
	s.mu.Lock()
	vm := s.vm
	queue := s.vmQueue
	s.mu.Unlock()
	if vm.ID == 0 || queue.Handle() == 0 {
		return &controlpb.ControlResponse{Error: "VM not configured"}
	}

	done := make(chan error, 1)
	beginVMBootTransition()
	go func() {
		defer endVMBootTransition()
		if err := stopVMForBootTransition("control", vm, queue); err != nil {
			done <- fmt.Errorf("stop before recovery: %w", err)
			return
		}
		if hasSuspendStateForVM(s.vmDir) {
			if err := moveAsideSuspendStateForVM(s.vmDir, "recovery-mode"); err != nil {
				done <- err
				return
			}
		}
		setActiveBootSessionMode(bootSessionModeRecovery)
		done <- startVMAfterStop(vm, queue, func(handler func(error)) {
			opts := vz.NewVZMacOSVirtualMachineStartOptions()
			opts.SetStartUpFromMacOSRecovery(true)
			vm.StartWithOptionsCompletionHandler(&opts.VZVirtualMachineStartOptions, handler)
		})
	}()

	select {
	case err := <-done:
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("reboot to recovery failed: %v", err)}
		}
		msg := "booted to recovery mode"
		return &controlpb.ControlResponse{
			Success: true,
			Data:    msg,
			Result:  &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: msg}},
		}
	case <-time.After(2 * time.Minute):
		return &controlpb.ControlResponse{Error: "reboot to recovery timed out"}
	}
}

const windowsRequestStopAgentTimeout = 5 * time.Second

func controlMessageResponse(msg string) *controlpb.ControlResponse {
	return &controlpb.ControlResponse{
		Success: true,
		Data:    msg,
		Result:  &controlpb.ControlResponse_Message{Message: &controlpb.MessageResponse{Message: msg}},
	}
}

// requestStopVM requests a graceful guest shutdown.
// On Windows VMs, it also invokes the guest agent's Shutdown RPC when reachable
// because Apple VZ's ACPI power button is ignored unless Windows power settings
// map PBUTTONACTION to Shut Down.
func (s *ControlServer) requestStopVM() *controlpb.ControlResponse {
	s.mu.Lock()
	vm := s.vm
	queue := s.vmQueue
	s.mu.Unlock()
	if vm.ID == 0 || queue.Handle() == 0 {
		return &controlpb.ControlResponse{Error: "VM not configured"}
	}

	queryState := func() (vz.VZVirtualMachineState, bool, error) {
		var canRequestStop bool
		var state vz.VZVirtualMachineState
		done := make(chan struct{})
		DispatchAsyncQueue(queue, func() {
			defer close(done)
			canRequestStop = vm.CanRequestStop()
			state = vz.VZVirtualMachineState(vm.State())
		})
		<-done
		return state, canRequestStop, nil
	}
	sendACPI := func() (bool, error) {
		var ok bool
		var err error
		done := make(chan struct{})
		DispatchAsyncQueue(queue, func() {
			defer close(done)
			ok, err = vm.RequestStopWithError()
		})
		<-done
		return ok, err
	}

	if s.Windows() {
		timeout := windowsRequestStopAgentTimeout
		if _, err := os.Stat(wintransport.AgentTokenPath(s.effectiveVMDir(), wintransport.AgentRoleDaemon)); err == nil {
			timeout = 15 * time.Second
		}
		return s.requestStopWindowsVM(queryState, sendACPI, s.requestWindowsAgentShutdown, timeout)
	}

	state, canRequestStop, err := queryState()
	if err != nil {
		return &controlpb.ControlResponse{Error: err.Error()}
	}
	if !canRequestStop {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("cannot request stop in state: %s", state.String())}
	}
	ok, err := sendACPI()
	if err != nil || !ok {
		if err != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("request stop failed: %v", err)}
		}
		return &controlpb.ControlResponse{Error: "request stop failed"}
	}
	return controlMessageResponse("stop requested (ACPI power button sent)")
}

func (s *ControlServer) requestStopWindowsVM(
	queryState func() (vz.VZVirtualMachineState, bool, error),
	sendACPI func() (bool, error),
	agentShutdown func(context.Context) error,
	agentTimeout time.Duration,
) *controlpb.ControlResponse {
	state, canRequestStop, err := queryState()
	if err != nil {
		return &controlpb.ControlResponse{Error: err.Error()}
	}
	if !canRequestStop && state != vz.VZVirtualMachineStateRunning {
		return &controlpb.ControlResponse{Error: fmt.Sprintf("cannot request stop in state: %s", state.String())}
	}

	if agentTimeout <= 0 {
		agentTimeout = windowsRequestStopAgentTimeout
	}

	var agentOK bool
	var agentErr error
	if state == vz.VZVirtualMachineStateRunning && agentShutdown != nil {
		ctx, cancel := s.timeoutContext(agentTimeout)
		agentErr = agentShutdown(ctx)
		cancel()
		agentOK = agentErr == nil
		if agentErr != nil {
			slog.Warn("request-stop: windows guest agent shutdown unavailable", "err", agentErr)
		}
	}

	var acpiOK bool
	var acpiErr error
	if canRequestStop && sendACPI != nil {
		acpiOK, acpiErr = sendACPI()
		if !acpiOK && acpiErr == nil {
			acpiErr = fmt.Errorf("request stop returned false")
		}
		if acpiErr != nil {
			slog.Warn("request-stop: windows ACPI power button failed", "err", acpiErr)
		}
	}

	switch {
	case agentOK && acpiOK:
		slog.Info("request-stop: windows shutdown requested", "method", "agent+acpi")
		return controlMessageResponse("stop requested (guest agent shutdown and ACPI power button sent)")
	case agentOK:
		slog.Info("request-stop: windows shutdown requested", "method", "agent")
		return controlMessageResponse("stop requested (guest agent shutdown initiated)")
	case acpiOK:
		slog.Info("request-stop: windows shutdown requested", "method", "acpi", "agent_err", agentErr)
		return controlMessageResponse("stop requested (ACPI power button sent; guest agent unavailable)")
	default:
		if !canRequestStop {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("cannot request stop in state: %s (guest agent: %v)", state.String(), agentErr)}
		}
		if agentErr != nil {
			return &controlpb.ControlResponse{Error: fmt.Sprintf("request stop failed (acpi: %v; guest agent: %v)", acpiErr, agentErr)}
		}
		return &controlpb.ControlResponse{Error: fmt.Sprintf("request stop failed: %v", acpiErr)}
	}
}

// handleNetworkInfo returns the VM's network configuration including MAC address
// and optionally the guest IP address (if the agent is available).
func (s *ControlServer) handleNetworkInfo() *controlpb.ControlResponse {
	info := &controlpb.NetworkInfoResponse{
		Mode: networkMode,
	}

	// Read MAC address from saved file
	macPath := filepath.Join(s.effectiveVMDir(), "mac.address")
	if data, err := os.ReadFile(macPath); err == nil {
		info.MacAddress = strings.TrimSpace(string(data))
	}

	if s.Windows() {
		if ip, err := s.windowsResolver.Resolve(s.effectiveVMDir()); err == nil {
			info.GuestIp = ip
		}
	}

	ctx, cancel := s.timeoutContext(5 * time.Second)
	defer cancel()
	if !s.Windows() {
		if a, err := s.bridge.GetAgentContext(ctx); err == nil {
			if info.MacAddress == "" && linuxMode {
				if result, err := a.Exec(ctx, linuxGuestMACProbeArgs(), nil, ""); err == nil && result.ExitCode == 0 {
					info.MacAddress = parseGuestMAC(responseText(result.Stdout))
					if info.MacAddress != "" {
						_ = os.WriteFile(macPath, []byte(info.MacAddress+"\n"), 0644)
					}
				}
			}
			result, err := a.Exec(ctx, guestIPProbeArgs(linuxMode), nil, "")
			if err == nil && result.ExitCode == 0 {
				info.GuestIp = parseGuestIP(responseText(result.Stdout))
			}
		}
	}

	data, _ := protojsonMarshaler.Marshal(info)
	return &controlpb.ControlResponse{
		Success: true,
		Data:    string(data),
		Result:  &controlpb.ControlResponse_NetworkInfo{NetworkInfo: info},
	}
}

func guestIPProbeArgs(linuxGuest bool) []string {
	if linuxGuest {
		return []string{"sh", "-lc", linuxGuestIPProbeScript}
	}
	return []string{"ipconfig", "getifaddr", "en0"}
}

func linuxGuestMACProbeArgs() []string {
	return []string{"sh", "-lc", linuxGuestMACProbeScript}
}

const linuxGuestIPProbeScript = `ip=$(ip -4 -o addr show eth0 2>/dev/null | awk '{print $4}' | head -1)
if [ -z "$ip" ]; then
	ip=$(hostname -I 2>/dev/null | awk '{print $1}')
fi
printf '%s\n' "$ip"`

const linuxGuestMACProbeScript = `iface=$(ip route show default 2>/dev/null | awk '{print $5; exit}')
if [ -z "$iface" ]; then
	iface=$(ls /sys/class/net 2>/dev/null | awk '$1 != "lo" {print $1; exit}')
fi
if [ -n "$iface" ] && [ -r "/sys/class/net/$iface/address" ]; then
	cat "/sys/class/net/$iface/address"
fi`

func parseGuestIP(out string) string {
	ip := strings.TrimSpace(out)
	if i := strings.IndexByte(ip, '/'); i >= 0 {
		ip = ip[:i]
	}
	return strings.TrimSpace(ip)
}

func parseGuestMAC(out string) string {
	return strings.ToLower(strings.TrimSpace(out))
}

func (s *ControlServer) getCapabilities() *controlpb.ControlResponse {
	s.mu.Lock()
	guiAvailable := s.gui != nil
	s.mu.Unlock()
	commands := controlCapabilityCommands(linuxMode, windowsMode)
	features := controlCapabilityFeatures(guiAvailable, linuxMode, windowsMode)
	payload := map[string]any{
		"protocolVersion": "vz.control.v1",
		"encoding":        "protojson",
		"auth": map[string]any{
			"required":    s.authToken != "",
			"field":       "auth_token",
			"legacyField": "token",
			"tokenPath":   GetControlTokenPathForVM(s.effectiveVMDir()),
		},
		"legacyJsonCompat": map[string]bool{
			"screenshotFlatFields": true,
			"snapshotDataField":    true,
			"memoryDataField":      true,
			"agentExecFlatFields":  true,
			"tokenField":           true,
		},
		"features": features,
		"commands": commands,
	}

	data, _ := json.Marshal(payload)
	return &controlpb.ControlResponse{
		Success: true,
		Data:    string(data),
		Result: &controlpb.ControlResponse_Capabilities{Capabilities: &controlpb.CapabilitiesResponse{
			ProtocolVersion: "vz.control.v1",
			Encoding:        "protojson",
			Commands:        commands,
			Features:        features,
			AuthRequired:    s.authToken != "",
		}},
	}
}

func controlCapabilityCommands(linuxGuest, windowsGuest bool) []string {
	commands := []string{
		"ping", "status", "capabilities", "screenshot", "key", "mouse", "text",
		"pause", "resume", "stop", "request-stop", "memory", "network-info",
		"shared-folders-apply", "shared-folders-apply-native", "shared-folders-runtime-status", "workspace-user-observe", "gui-open", "gui-close", "gui-status", "port-forward",
		"vnc-status", "debug-stub-status", "server-info", "display", "disk", "usb",
		"agent-connect", "agent-ping", "agent-info", "agent-exec", "agent-exec-stream", "agent-exec-stream-auto",
		"agent-exec-attach", "agent-exec-resize", "agent-exec-signal",
		"agent-read", "agent-write", "agent-cp", "agent-shutdown", "agent-reboot",
		"agent-sshd", "agent-mount-volumes", "agent-status", "agent-tcc-fda-probe",
		"agent-ui-status", "agent-ui-inspect", "agent-ui-find",
	}
	if !windowsGuest {
		commands = append(commands, "snapshot", "pit")
	}
	if !linuxGuest && !windowsGuest {
		commands = append(commands, "reboot-to-recovery")
	}
	return commands
}

func controlCapabilityFeatures(guiAvailable, linuxGuest, windowsGuest bool) map[string]bool {
	return map[string]bool{
		"agentExecStream":    true,
		"screenshotDiff":     true,
		"snapshots":          !windowsGuest,
		"pitSnapshots":       !windowsGuest,
		"suspend":            !windowsGuest,
		"memoryBalloon":      true,
		"guiAttach":          guiAvailable,
		"vncStatus":          true,
		"debugStubStatus":    true,
		"runtimeDiskControl": true,
		"runtimeUSBControl":  true,
	}
}
