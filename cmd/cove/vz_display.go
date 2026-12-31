package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
	"github.com/tmc/cove/internal/wintransport"
)

const (
	vzDisplayGuestRoot        = `C:\Cove\files`
	vzDisplayGateway          = "192.168.64.1"
	vzDisplayDefault          = vzDisplayGateway + ":49191"
	vzDisplayMaxFrame         = 4 << 20     // generous cap for a 1920x1200 PNG
	vzDisplayMaxPixels        = 3840 * 2160 // bound host RGBA allocation from an untrusted guest frame header
	vzDisplayStale            = 5 * time.Second
	vzDisplayQueueMax         = 64
	vzDisplayReliableQueueMax = 64
)

var errVZControlQueueFull = errors.New("control queue full")

type vzQueuedCommand struct {
	seq      uint64
	cmd      string
	queuedAt time.Time
}

// Pointer command flags understood by the guest agent. A single pointer command
// both positions the cursor (absolute) and applies the button transition.
const (
	vzPointerMove      = 1
	vzPointerLeftDown  = 2
	vzPointerLeftUp    = 4
	vzPointerRightDown = 8
	vzPointerRightUp   = 16
)

var vzDisplayViewClassCounter atomic.Int64
var vzDisplayMenuClassCounter atomic.Int64

// vzPointerCommand encodes an absolute-pixel pointer event for the guest.
func vzPointerCommand(x, y, flags int) string {
	return fmt.Sprintf("pointer:%d,%d,%d", x, y, flags)
}

// vzWheelCommand encodes a scroll-wheel delta for the guest.
func vzWheelCommand(delta int) string { return fmt.Sprintf("wheel:%d", delta) }

// vzTextCommand encodes UTF-8 text for the guest to inject as unicode input.
func vzTextCommand(text string) string { return "text:" + text }

// vzKeyCommand encodes an atomic key tap (press+release) by virtual-key code.
func vzKeyCommand(vk int) string { return fmt.Sprintf("key:%d", vk) }

// vzMapPoint maps a point within a viewW x viewH view (top-left origin) to an
// absolute guest pixel within size. It clamps to the frame bounds so the guest
// never rejects an off-by-one edge coordinate.
func vzMapPoint(px, py, viewW, viewH float64, size image.Point) (int, int) {
	if viewW <= 0 {
		viewW = float64(size.X)
	}
	if viewH <= 0 {
		viewH = float64(size.Y)
	}
	x := int(px/viewW*float64(size.X) + 0.5)
	y := int(py/viewH*float64(size.Y) + 0.5)
	x = max(0, min(x, size.X-1))
	y = max(0, min(y, size.Y-1))
	return x, y
}

const (
	vzMaxFileTransfer        = 256 << 20 // 256 MiB max file transfer
	vzMaxStagingBytes        = 512 << 20 // 512 MiB aggregate staging cap across active transfers
	vzMaxConcurrentTransfers = 4
	vzMaxClipboard           = 10 << 20 // 10 MiB max clipboard payload
)

var errVZStagingBudgetExceeded = errors.New("staging byte budget exceeded")

type vzTransferState int

const (
	vzTransferPending vzTransferState = iota
	vzTransferUploading
	vzTransferComplete
	vzTransferClosed
)

type vzFileTransfer struct {
	id        string
	mode      string // "push" or "pull"
	session   string
	guestPath string

	mu          sync.Mutex
	state       vzTransferState
	sha256      string
	size        int64
	tempPath    string
	stagedBytes int64
	doneErr     error

	done     chan error
	doneOnce sync.Once
}

func (t *vzFileTransfer) finish(err error) {
	t.doneOnce.Do(func() {
		t.mu.Lock()
		t.doneErr = err
		if t.state != vzTransferClosed {
			t.state = vzTransferComplete
		}
		t.mu.Unlock()
		t.done <- err
	})
}

func newVZTransferID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// vzDisplayServer receives frames pushed by the guest capture agent and hands
// back queued input commands. It is the unit-tested core of the VZ viewer and
// has no dependency on AppKit or a running VM.
type vzDisplayServer struct {
	token string
	now   func() time.Time // injectable clock for staleness tests

	mu            sync.Mutex
	latestPNG     []byte
	latestImg     image.Image
	latestRGBA    *image.RGBA
	latestFormat  string
	size          image.Point
	session       string
	frameTime     time.Time
	controlTime   time.Time
	frames        int64
	fps           float64
	fpsWindow     []time.Time
	nextCmdSeq    uint64
	reliableQueue []vzQueuedCommand
	inputQueue    []vzQueuedCommand
	pendingMove   *vzQueuedCommand
	encodePNG     func(io.Writer, image.Image) error

	clipboardText     string
	clipboardSeq      uint64
	lastGuestClipTime time.Time
	getHostClipboard  func() (string, error)
	setHostClipboard  func(string) error

	exportDir               string
	guestRoot               string
	allowClipboard          bool
	allowGuestClipboardHost bool
	agentArtifact           *vzAgentArtifact

	transfersMu            sync.Mutex
	transfers              map[string]*vzFileTransfer
	activeTransfers        int
	maxConcurrentTransfers int
	stagedBytes            int64
	maxStagingBytes        int64
	stagingDir             string
	ownsStagingDir         bool
	stagingLock            *os.File

	needKeyframe atomic.Bool
	playAudio    func(context.Context, io.Reader) error
	audioActive  atomic.Bool
	metrics      vzDisplayMetrics

	controlNotify chan struct{}

	onFrame func() // called after each accepted frame, outside the lock
	onReady func()
}

func newVZDisplayServer(token string) *vzDisplayServer {
	s := &vzDisplayServer{
		token:                   token,
		now:                     time.Now,
		encodePNG:               png.Encode,
		transfers:               make(map[string]*vzFileTransfer),
		maxConcurrentTransfers:  vzMaxConcurrentTransfers,
		maxStagingBytes:         vzMaxStagingBytes,
		guestRoot:               vzDisplayGuestRoot,
		exportDir:               filepath.Join(".", "export"),
		allowGuestClipboardHost: false,
		controlNotify:           make(chan struct{}, 1),
	}
	s.needKeyframe.Store(true)
	if runtime.GOOS == "darwin" {
		s.getHostClipboard = getDarwinClipboard
		s.setHostClipboard = setDarwinClipboard
	}
	return s
}

// handler routes guest-facing endpoints and loopback management endpoints.
// Every route requires an allowed peer (loopback or VZ NAT 192.168.64.0/24)
// and Authorization: Bearer <token>; tokens are never accepted in URLs.
func (s *vzDisplayServer) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		s.handleFrame(w, r)
	})
	if s.playAudio != nil {
		mux.HandleFunc("/audio", s.handleAudio)
	}
	mux.HandleFunc("/control", s.handleControl)
	mux.HandleFunc("/status", s.handleStatus)
	mux.HandleFunc("/frame", s.handleGetFrame)
	mux.HandleFunc("/input", s.handleInput)
	mux.HandleFunc("/clipboard", s.handleClipboard)
	mux.HandleFunc("/file/push", s.handleFilePush)
	mux.HandleFunc("/file/pull", s.handleFilePull)
	mux.HandleFunc("/file/data", s.handleFileData)
	mux.HandleFunc("/file/status", s.handleFileStatus)
	mux.HandleFunc("/screen.exe", s.handleDownloadScreen)
	mux.HandleFunc("/agent.json", s.handleAgentManifest)
	authed := wintransport.RequireBearerAuth(s.token, mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isAllowedPeerRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		authed.ServeHTTP(w, r)
	})
}

func setVZReadDeadline(w http.ResponseWriter, d time.Duration) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(d))
}

func (s *vzDisplayServer) handleDownloadScreen(w http.ResponseWriter, r *http.Request) {
	if !s.requireAgentArtifact(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("X-File-SHA256", s.agentArtifact.manifest.SHA256)
	w.Header().Set("ETag", `"`+s.agentArtifact.manifest.SHA256+`"`)
	http.ServeContent(w, r, "screen.exe", time.Time{}, bytes.NewReader(s.agentArtifact.data))
}

func (s *vzDisplayServer) handleFrame(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setVZReadDeadline(w, 15*time.Second)
	r.Body = http.MaxBytesReader(w, r.Body, vzDisplayMaxFrame)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) == 0 || len(body) > vzDisplayMaxFrame {
		http.Error(w, "bad frame", http.StatusBadRequest)
		return
	}
	session := r.Header.Get("X-Session")
	if err := s.ingestFrame(session, body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.needKeyframe.Load() {
		w.Header().Set("X-Need-Keyframe", "1")
	}
	// The guest sets X-Control-Poll:1 and takes input from /control, so the
	// frame response is normally empty. Honor a non-polling guest by returning
	// one queued command inline.
	reply := ""
	if r.Header.Get("X-Control-Poll") != "1" {
		if cmds := s.takeControl(session, 1); len(cmds) > 0 {
			reply = cmds[0]
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, reply)
}

func (s *vzDisplayServer) handleControl(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		s.handleInput(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	session := r.Header.Get("X-Session")
	if session == "" {
		http.Error(w, "missing X-Session", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	now := s.now()
	if s.session == "" {
		s.session = session
		s.controlTime = now
	} else if session == s.session {
		s.controlTime = now
	} else {
		freshFrame := !s.frameTime.IsZero() && now.Sub(s.frameTime) <= vzDisplayStale
		freshControl := !s.controlTime.IsZero() && now.Sub(s.controlTime) <= vzDisplayStale
		s.mu.Unlock()
		if freshFrame || freshControl {
			http.Error(w, "session mismatch", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, "[]\n")
		return
	}
	s.mu.Unlock()
	commands := s.drainControl(session)
	waitParam := r.Header.Get("X-Control-Wait") == "1" || r.URL.Query().Get("wait") == "1"
	if len(commands) == 0 && !s.needKeyframe.Load() && waitParam {
		select {
		case <-s.controlNotify:
		default:
		}
		commands = s.drainControl(session)
		if len(commands) == 0 {
			select {
			case <-s.controlNotify:
				commands = s.drainControl(session)
			case <-time.After(100 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
	}
	if commands == nil {
		commands = []string{}
	}
	if s.needKeyframe.CompareAndSwap(true, false) {
		commands = append([]string{"keyframe"}, commands...)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(commands)
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *vzDisplayServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	frames := s.frames
	queued := s.queuedCountLocked()
	session := s.session
	fps := s.fps
	format := s.latestFormat
	wPx := s.size.X
	hPx := s.size.Y
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(map[string]any{
		"state":   s.connectionState(),
		"frames":  frames,
		"fps":     fps,
		"format":  format,
		"width":   wPx,
		"height":  hPx,
		"queued":  queued,
		"session": session,
		"metrics": s.metrics.snapshot(),
	})
}

func (s *vzDisplayServer) handleGetFrame(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	data := s.latestPNGBytes()
	if len(data) == 0 {
		http.Error(w, "no frame", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(data)
}

func (s *vzDisplayServer) handleInput(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method == http.MethodGet {
		s.handleControl(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	setVZReadDeadline(w, 5*time.Second)
	r.Body = http.MaxBytesReader(w, r.Body, 1024)
	body, err := io.ReadAll(r.Body)
	if err != nil || len(body) == 0 {
		http.Error(w, "bad input", http.StatusBadRequest)
		return
	}
	lines := strings.Split(string(body), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(line), "exec:") {
			http.Error(w, "exec command is forbidden on display transport", http.StatusBadRequest)
			return
		}
		if isVZReliableCommand(line) {
			if err := s.enqueueReliable(line); err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
		} else {
			s.enqueue(line)
		}
	}
	w.WriteHeader(http.StatusOK)
}

func getDarwinClipboard() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pbpaste")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func setDarwinClipboard(text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "pbcopy")
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func (s *vzDisplayServer) handleClipboard(w http.ResponseWriter, r *http.Request) {
	if !s.allowClipboard {
		http.Error(w, "clipboard sharing disabled (enable with -clipboard)", http.StatusForbidden)
		return
	}
	isLoop := isLoopbackRequest(r)

	switch r.Method {
	case http.MethodGet:
		// Only host loopback callers can trigger reading the host macOS clipboard.
		// Guest callers over NAT (192.168.64.x) only receive the shared staged clipboard,
		// preventing untrusted guest processes from vacuuming host secrets.
		var hostText string
		var hasHostText bool
		if isLoop && s.getHostClipboard != nil {
			if txt, err := s.getHostClipboard(); err == nil {
				hostText = txt
				hasHostText = true
			}
		}

		s.mu.Lock()
		if hasHostText && hostText != s.clipboardText {
			s.clipboardText = hostText
			s.clipboardSeq++
		}
		text := s.clipboardText
		seq := s.clipboardSeq
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Clipboard-Seq", strconv.FormatUint(seq, 10))
		if len(text) > vzMaxClipboard {
			text = text[:vzMaxClipboard]
		}
		io.WriteString(w, text)

	case http.MethodPost:
		if !isLoop {
			if !s.allowGuestClipboardHost {
				http.Error(w, "guest-to-host clipboard sync disabled (enable with -clipboard-guest-to-host)", http.StatusForbidden)
				return
			}
			// Rate limit guest clipboard pushes (max 10/second)
			s.mu.Lock()
			now := s.now()
			if now.Sub(s.lastGuestClipTime) < 100*time.Millisecond {
				s.mu.Unlock()
				http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
				return
			}
			s.lastGuestClipTime = now
			s.mu.Unlock()
		}

		if r.ContentLength > vzMaxClipboard {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}

		setVZReadDeadline(w, 30*time.Second)
		r.Body = http.MaxBytesReader(w, r.Body, vzMaxClipboard)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		if len(body) > vzMaxClipboard {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}

		text := string(body)
		log.Printf("handleClipboard: POST from %s: len=%d", r.RemoteAddr, len(text))

		shouldSetHost := !isLoop
		notify := false
		s.mu.Lock()
		if text != s.clipboardText {
			if isLoop {
				b64 := base64.StdEncoding.EncodeToString([]byte(text))
				if err := s.enqueueReliableLocked("clip:" + b64); err != nil {
					s.mu.Unlock()
					http.Error(w, err.Error(), http.StatusServiceUnavailable)
					return
				}
				notify = true
			}
			s.clipboardText = text
			s.clipboardSeq++
			shouldSetHost = true
		}
		seq := s.clipboardSeq
		s.mu.Unlock()

		if notify {
			s.notifyControl()
		}

		// Run host clipboard write OUTSIDE the server mutex
		if shouldSetHost && s.setHostClipboard != nil {
			if err := s.setHostClipboard(text); err != nil {
				log.Printf("setHostClipboard failed: %v", err)
			}
		}

		w.Header().Set("X-Clipboard-Seq", strconv.FormatUint(seq, 10))
		w.WriteHeader(http.StatusOK)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// isAllowedGuestPath validates that guestPath is a safe file path strictly within
// the specified Windows root, rejecting traversal, UNC prefixes, Windows ADS
// colons, trailing dots/spaces, and reserved Windows device names.
func isAllowedGuestPath(guestPath, root string) bool {
	if guestPath == "" || root == "" || strings.ContainsRune(guestPath, 0) || strings.ContainsRune(root, 0) {
		return false
	}
	if strings.HasPrefix(guestPath, `\\`) || strings.HasPrefix(guestPath, "//") {
		return false
	}
	normRoot := strings.TrimRight(strings.ReplaceAll(root, `\`, "/"), "/")
	rawGuest := strings.ReplaceAll(guestPath, `\`, "/")
	if strings.HasSuffix(rawGuest, "/") {
		return false
	}
	lowerRoot := strings.ToLower(normRoot)
	lowerClean := strings.ToLower(path.Clean(rawGuest))
	if !strings.HasPrefix(lowerClean, lowerRoot+"/") {
		return false
	}
	if len(rawGuest) <= len(normRoot) || !strings.EqualFold(rawGuest[:len(normRoot)], normRoot) || rawGuest[len(normRoot)] != '/' {
		return false
	}
	rel := rawGuest[len(normRoot)+1:]
	if rel == "" {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		if !utf8.ValidString(part) || strings.ContainsAny(part, `<>:"|?*`) || strings.IndexFunc(part, func(r rune) bool { return r < 32 }) >= 0 {
			return false
		}
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$":
			return false
		}
		if strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT") {
			switch base[3:] {
			case "1", "2", "3", "4", "5", "6", "7", "8", "9", "¹", "²", "³":
				return false
			}
		}
	}
	return true
}

// A second receiver, even on another port, must not remove active transfers.
func (s *vzDisplayServer) prepareStaging(vmDir string) error {
	dir := filepath.Join(vmDir, "staging")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() {
		if s.stagingLock != f {
			f.Close()
		}
	}()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("lock staging directory: %w", err)
	}
	if err := f.Chmod(0o700); err != nil {
		return err
	}
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "cove-file-") && !e.IsDir() {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	s.stagingDir = dir
	s.stagingLock = f
	s.exportDir = filepath.Join(vmDir, "export")
	return nil
}

func (s *vzDisplayServer) ensureStagingDir() (string, error) {
	s.transfersMu.Lock()
	defer s.transfersMu.Unlock()
	if s.stagingDir != "" {
		if err := os.MkdirAll(s.stagingDir, 0o700); err != nil {
			return "", err
		}
		return s.stagingDir, nil
	}
	dir, err := os.MkdirTemp("", "cove-vz-staging-*")
	if err != nil {
		return "", err
	}
	s.stagingDir = dir
	s.ownsStagingDir = true
	return dir, nil
}

func (s *vzDisplayServer) close() {
	s.transfersMu.Lock()
	dir := s.stagingDir
	owns := s.ownsStagingDir
	s.ownsStagingDir = false
	if s.stagingLock != nil {
		s.stagingLock.Close()
		s.stagingLock = nil
	}
	s.transfersMu.Unlock()
	if owns && dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func (s *vzDisplayServer) activeSession() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session
}

func (s *vzDisplayServer) acquireTransferSlot() bool {
	s.transfersMu.Lock()
	defer s.transfersMu.Unlock()
	limit := s.maxConcurrentTransfers
	if limit <= 0 {
		limit = vzMaxConcurrentTransfers
	}
	if s.activeTransfers >= limit {
		return false
	}
	s.activeTransfers++
	return true
}

func (s *vzDisplayServer) releaseTransferSlot() {
	s.transfersMu.Lock()
	if s.activeTransfers > 0 {
		s.activeTransfers--
	}
	s.transfersMu.Unlock()
}

func (s *vzDisplayServer) reserveStagingBytes(n int64) bool {
	if n <= 0 {
		return true
	}
	s.transfersMu.Lock()
	defer s.transfersMu.Unlock()
	limit := s.maxStagingBytes
	if limit <= 0 {
		limit = vzMaxStagingBytes
	}
	if s.stagedBytes+n > limit {
		return false
	}
	s.stagedBytes += n
	return true
}

func (s *vzDisplayServer) releaseStagingBytes(n int64) {
	if n <= 0 {
		return
	}
	s.transfersMu.Lock()
	s.stagedBytes -= n
	if s.stagedBytes < 0 {
		s.stagedBytes = 0
	}
	s.transfersMu.Unlock()
}

type vzStagingWriter struct {
	s       *vzDisplayServer
	dst     io.Writer
	written int64
}

func (w *vzStagingWriter) Write(p []byte) (int, error) {
	if !w.s.reserveStagingBytes(int64(len(p))) {
		return 0, errVZStagingBudgetExceeded
	}
	n, err := w.dst.Write(p)
	w.written += int64(n)
	if n < len(p) {
		w.s.releaseStagingBytes(int64(len(p) - n))
	}
	return n, err
}

func (s *vzDisplayServer) closeTransfer(t *vzFileTransfer) {
	s.transfersMu.Lock()
	delete(s.transfers, t.id)
	s.transfersMu.Unlock()

	t.mu.Lock()
	t.state = vzTransferClosed
	tempPath := t.tempPath
	staged := t.stagedBytes
	t.tempPath = ""
	t.stagedBytes = 0
	t.mu.Unlock()

	if tempPath != "" {
		_ = os.Remove(tempPath)
	}
	s.releaseStagingBytes(staged)
}

func (s *vzDisplayServer) checkTransferSession(r *http.Request, t *vzFileTransfer) bool {
	reqSession := r.Header.Get("X-Session")
	if reqSession == "" {
		return false
	}
	expected := t.session
	if expected == "" {
		expected = s.activeSession()
	}
	return expected == "" || reqSession == expected
}

// isAllowedExportPath validates that destPath is located within exportDir.
// If destPath is relative, it is resolved against exportDir.
// Returns the absolute clean target path or an error if outside exportDir.
func isAllowedExportPath(destPath, exportDir string) (string, error) {
	if destPath == "" {
		return "", errors.New("empty dest path")
	}
	if strings.Contains(destPath, "\x00") {
		return "", errors.New("dest path contains null byte")
	}
	cleanExport, err := filepath.Abs(exportDir)
	if err != nil {
		cleanExport = filepath.Clean(exportDir)
	}
	target := destPath
	if !filepath.IsAbs(target) {
		target = filepath.Join(cleanExport, target)
	}
	cleanTarget, err := filepath.Abs(target)
	if err != nil {
		cleanTarget = filepath.Clean(target)
	}
	rel, err := filepath.Rel(cleanExport, cleanTarget)
	if err != nil || strings.HasPrefix(rel, "..") || rel == "." {
		return "", fmt.Errorf("dest path %q is outside export directory %q", destPath, cleanExport)
	}
	return cleanTarget, nil
}

func (s *vzDisplayServer) handleFilePush(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	guestPath := r.URL.Query().Get("path")
	if guestPath == "" {
		guestPath = r.Header.Get("X-Guest-Path")
	}
	if guestPath == "" {
		http.Error(w, "missing path parameter or X-Guest-Path header", http.StatusBadRequest)
		return
	}

	root := s.guestRoot
	if root == "" {
		root = vzDisplayGuestRoot
	}
	if !isAllowedGuestPath(guestPath, root) {
		http.Error(w, fmt.Sprintf("guest path outside allowed root %s", root), http.StatusForbidden)
		return
	}
	if r.ContentLength > vzMaxFileTransfer {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if !s.acquireTransferSlot() {
		http.Error(w, "too many concurrent transfers", http.StatusTooManyRequests)
		return
	}
	defer s.releaseTransferSlot()

	stagingDir, err := s.ensureStagingDir()
	if err != nil {
		http.Error(w, fmt.Sprintf("staging dir: %v", err), http.StatusInternalServerError)
		return
	}
	tmp, err := os.CreateTemp(stagingDir, "cove-file-push-*")
	if err != nil {
		http.Error(w, fmt.Sprintf("create temp: %v", err), http.StatusInternalServerError)
		return
	}
	tmpPath := tmp.Name()
	stagedWriter := &vzStagingWriter{s: s, dst: tmp}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.Remove(tmpPath)
			s.releaseStagingBytes(stagedWriter.written)
		}
	}()

	setVZReadDeadline(w, 65*time.Second)
	r.Body = http.MaxBytesReader(w, r.Body, vzMaxFileTransfer)
	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(stagedWriter, hasher), r.Body)
	closeErr := tmp.Close()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		if errors.Is(err, errVZStagingBudgetExceeded) {
			http.Error(w, "staging budget exceeded", http.StatusInsufficientStorage)
			return
		}
		http.Error(w, fmt.Sprintf("copy payload: %v", err), http.StatusBadRequest)
		return
	}
	if closeErr != nil {
		http.Error(w, fmt.Sprintf("close temp: %v", closeErr), http.StatusInternalServerError)
		return
	}
	if size > vzMaxFileTransfer {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	if r.ContentLength > 0 && size != r.ContentLength {
		http.Error(w, "content length mismatch", http.StatusBadRequest)
		return
	}

	sumHex := hex.EncodeToString(hasher.Sum(nil))
	transferID, err := newVZTransferID()
	if err != nil {
		http.Error(w, fmt.Sprintf("generate transfer id: %v", err), http.StatusInternalServerError)
		return
	}

	t := &vzFileTransfer{
		id:          transferID,
		mode:        "push",
		session:     s.activeSession(),
		guestPath:   guestPath,
		state:       vzTransferPending,
		sha256:      sumHex,
		size:        size,
		tempPath:    tmpPath,
		stagedBytes: stagedWriter.written,
		done:        make(chan error, 1),
	}
	cleanupTemp = false

	s.transfersMu.Lock()
	s.transfers[transferID] = t
	s.transfersMu.Unlock()
	defer s.closeTransfer(t)

	log.Printf("handleFilePush: path=%q size=%d transferID=%q", guestPath, size, transferID)
	if err := s.enqueueReliable(fmt.Sprintf("file:get:%s:%s", transferID, guestPath)); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}

	select {
	case err := <-t.done:
		if err != nil {
			http.Error(w, fmt.Sprintf("transfer failed: %v", err), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"status": "ok",
			"path":   guestPath,
			"size":   size,
			"sha256": sumHex,
		})
	case <-time.After(60 * time.Second):
		http.Error(w, "transfer timed out", http.StatusGatewayTimeout)
	case <-r.Context().Done():
		http.Error(w, "client cancelled", http.StatusRequestTimeout)
	}
}

func (s *vzDisplayServer) handleFilePull(w http.ResponseWriter, r *http.Request) {
	if !isLoopbackRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	guestPath := r.URL.Query().Get("path")
	if guestPath == "" {
		guestPath = r.Header.Get("X-Guest-Path")
	}
	if guestPath == "" {
		http.Error(w, "missing path parameter or X-Guest-Path header", http.StatusBadRequest)
		return
	}
	root := s.guestRoot
	if root == "" {
		root = vzDisplayGuestRoot
	}
	if !isAllowedGuestPath(guestPath, root) {
		http.Error(w, fmt.Sprintf("guest path outside allowed root %s", root), http.StatusForbidden)
		return
	}

	destPath := r.URL.Query().Get("dest")
	var targetDest string
	var exportRoot *os.Root
	var exportName string
	if destPath != "" {
		exportDir := s.exportDir
		if exportDir == "" {
			exportDir = filepath.Join(".", "export")
		}
		var err error
		targetDest, err = isAllowedExportPath(destPath, exportDir)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		exportDir, err = filepath.Abs(exportDir)
		if err == nil {
			exportName, err = filepath.Rel(exportDir, targetDest)
		}
		if err == nil {
			err = os.MkdirAll(exportDir, 0o755)
		}
		if err == nil {
			exportRoot, err = os.OpenRoot(exportDir)
		}
		if err != nil {
			http.Error(w, "open export root: "+err.Error(), http.StatusInternalServerError)
			return
		}
		defer exportRoot.Close()
	}

	if !s.acquireTransferSlot() {
		http.Error(w, "too many concurrent transfers", http.StatusTooManyRequests)
		return
	}
	defer s.releaseTransferSlot()

	transferID, err := newVZTransferID()
	if err != nil {
		http.Error(w, fmt.Sprintf("generate transfer id: %v", err), http.StatusInternalServerError)
		return
	}
	t := &vzFileTransfer{
		id:        transferID,
		mode:      "pull",
		session:   s.activeSession(),
		guestPath: guestPath,
		state:     vzTransferPending,
		done:      make(chan error, 1),
	}

	s.transfersMu.Lock()
	s.transfers[transferID] = t
	s.transfersMu.Unlock()
	defer s.closeTransfer(t)

	if err := s.enqueueReliable(fmt.Sprintf("file:put:%s:%s", transferID, guestPath)); err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}

	select {
	case err := <-t.done:
		if err != nil {
			http.Error(w, fmt.Sprintf("transfer failed: %v", err), http.StatusBadGateway)
			return
		}
		t.mu.Lock()
		tempPath := t.tempPath
		size := t.size
		sumHex := t.sha256
		t.mu.Unlock()
		f, err := os.Open(tempPath)
		if err != nil {
			http.Error(w, fmt.Sprintf("open pulled file: %v", err), http.StatusInternalServerError)
			return
		}
		defer f.Close()

		if targetDest != "" {
			if err := installVZExport(r.Context(), exportRoot, exportName, f, size, sumHex); err != nil {
				http.Error(w, fmt.Sprintf("install dest: %v", err), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"source": guestPath,
				"dest":   targetDest,
				"size":   size,
				"sha256": sumHex,
			})
			return
		}

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("X-File-SHA256", sumHex)
		written, err := io.Copy(w, f)
		if err != nil || written != size {
			log.Printf("handleFilePull: stream copy failed or incomplete: written=%d want=%d err=%v", written, size, err)
		}

	case <-time.After(60 * time.Second):
		http.Error(w, "transfer timed out", http.StatusGatewayTimeout)
	case <-r.Context().Done():
		http.Error(w, "client cancelled", http.StatusRequestTimeout)
	}
}

func (s *vzDisplayServer) handleFileData(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	s.transfersMu.Lock()
	t, ok := s.transfers[id]
	s.transfersMu.Unlock()
	log.Printf("handleFileData: id=%q method=%s found=%v", id, r.Method, ok)
	if !ok {
		http.Error(w, "transfer not found", http.StatusNotFound)
		return
	}
	if !s.checkTransferSession(r, t) {
		http.Error(w, "session mismatch", http.StatusForbidden)
		return
	}

	if r.Method == http.MethodGet {
		if t.mode != "push" {
			http.Error(w, "transfer not in push mode", http.StatusBadRequest)
			return
		}
		t.mu.Lock()
		if t.state == vzTransferClosed || t.tempPath == "" {
			t.mu.Unlock()
			http.Error(w, "transfer closed", http.StatusGone)
			return
		}
		f, err := os.Open(t.tempPath)
		size := t.size
		sumHex := t.sha256
		t.mu.Unlock()
		if err != nil {
			http.Error(w, fmt.Sprintf("open staged file: %v", err), http.StatusInternalServerError)
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("X-File-SHA256", sumHex)
		io.Copy(w, f)
		return
	}

	if t.mode != "pull" {
		http.Error(w, "transfer not in pull mode", http.StatusBadRequest)
		return
	}
	if r.ContentLength > vzMaxFileTransfer {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}

	t.mu.Lock()
	if t.state != vzTransferPending {
		t.mu.Unlock()
		http.Error(w, "transfer already has an upload or is closed", http.StatusConflict)
		return
	}
	t.state = vzTransferUploading
	t.mu.Unlock()

	stagingDir, err := s.ensureStagingDir()
	if err != nil {
		t.finish(fmt.Errorf("staging dir: %w", err))
		http.Error(w, fmt.Sprintf("staging dir: %v", err), http.StatusInternalServerError)
		return
	}
	tmp, err := os.CreateTemp(stagingDir, "cove-file-pull-*")
	if err != nil {
		t.finish(fmt.Errorf("create temp: %w", err))
		http.Error(w, fmt.Sprintf("create temp: %v", err), http.StatusInternalServerError)
		return
	}
	tmpPath := tmp.Name()
	stagedWriter := &vzStagingWriter{s: s, dst: tmp}
	cleanupLocal := true
	defer func() {
		if cleanupLocal {
			_ = os.Remove(tmpPath)
			s.releaseStagingBytes(stagedWriter.written)
		}
	}()

	setVZReadDeadline(w, 65*time.Second)
	r.Body = http.MaxBytesReader(w, r.Body, vzMaxFileTransfer)
	hasher := sha256.New()
	size, err := io.Copy(io.MultiWriter(stagedWriter, hasher), r.Body)
	closeErr := tmp.Close()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			t.finish(fmt.Errorf("payload too large"))
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		if errors.Is(err, errVZStagingBudgetExceeded) {
			t.finish(err)
			http.Error(w, "staging budget exceeded", http.StatusInsufficientStorage)
			return
		}
		t.finish(fmt.Errorf("read body: %w", err))
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if closeErr != nil {
		t.finish(fmt.Errorf("close temp: %w", closeErr))
		http.Error(w, closeErr.Error(), http.StatusInternalServerError)
		return
	}
	if size > vzMaxFileTransfer {
		t.finish(fmt.Errorf("payload too large: %d > %d", size, vzMaxFileTransfer))
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
		return
	}
	sumHex := hex.EncodeToString(hasher.Sum(nil))
	guestSum := r.Header.Get("X-File-SHA256")
	if guestSum == "" || !strings.EqualFold(guestSum, sumHex) {
		t.finish(fmt.Errorf("sha256 mismatch: guest=%s host=%s", guestSum, sumHex))
		http.Error(w, "sha256 mismatch", http.StatusBadRequest)
		return
	}

	t.mu.Lock()
	if t.state != vzTransferUploading {
		t.mu.Unlock()
		http.Error(w, "transfer closed", http.StatusGone)
		return
	}
	t.tempPath = tmpPath
	t.size = size
	t.sha256 = sumHex
	t.stagedBytes = stagedWriter.written
	t.state = vzTransferComplete
	cleanupLocal = false
	t.mu.Unlock()

	t.finish(nil)
	w.WriteHeader(http.StatusOK)
}

func (s *vzDisplayServer) handleFileStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := r.URL.Query().Get("id")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}
	guestSHA := r.URL.Query().Get("sha256")
	status := r.URL.Query().Get("status")
	if status == "" {
		http.Error(w, "missing status", http.StatusBadRequest)
		return
	}
	s.transfersMu.Lock()
	t, ok := s.transfers[id]
	s.transfersMu.Unlock()
	log.Printf("handleFileStatus: id=%q status=%q sha256=%q found=%v", id, status, guestSHA, ok)
	if !ok {
		http.Error(w, "transfer not found", http.StatusNotFound)
		return
	}
	if !s.checkTransferSession(r, t) {
		http.Error(w, "session mismatch", http.StatusForbidden)
		return
	}
	if status != "ok" {
		t.mu.Lock()
		closed := t.state == vzTransferComplete || t.state == vzTransferClosed
		t.mu.Unlock()
		if closed {
			http.Error(w, "transfer already complete", http.StatusConflict)
			return
		}
		err := fmt.Errorf("guest reported failure: %s", status)
		t.finish(err)
		w.WriteHeader(http.StatusOK)
		return
	}
	if t.mode != "push" {
		http.Error(w, "status ok only valid for push transfers", http.StatusBadRequest)
		return
	}
	t.mu.Lock()
	wantSHA := t.sha256
	closed := t.state == vzTransferComplete || t.state == vzTransferClosed
	t.mu.Unlock()
	if guestSHA == "" || !strings.EqualFold(guestSHA, wantSHA) {
		err := fmt.Errorf("sha256 mismatch: host=%s guest=%s", wantSHA, guestSHA)
		t.finish(err)
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if closed {
		http.Error(w, "transfer already complete", http.StatusConflict)
		return
	}
	t.finish(nil)
	w.WriteHeader(http.StatusOK)
}

// ingestFrame validates and stores a pushed frame (PNG, JPEG, or dirty rects).
// A change in session (a fresh guest agent launch, e.g. after a warm restart)
// clears any pending input so stale commands never reach the new session.
func (s *vzDisplayServer) ingestFrame(session string, body []byte) error {
	start := time.Now()
	if len(body) < 8 {
		return fmt.Errorf("frame too short")
	}

	var img image.Image
	var err error
	var pngBytes []byte
	var format string
	if !bytes.HasPrefix(body, []byte("COVERECT")) {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("decode frame dimensions: %w", err)
		}
		if !vzValidFrameSize(cfg.Width, cfg.Height) {
			return fmt.Errorf("invalid frame dimensions %dx%d", cfg.Width, cfg.Height)
		}
	}

	if strings.HasPrefix(string(body[:8]), "\x89PNG\r\n\x1a\n") {
		img, err = png.Decode(bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("decode frame: %w", err)
		}
		pngBytes = body
		format = "png"
	} else if body[0] == 0xff && body[1] == 0xd8 && body[2] == 0xff {
		img, err = jpeg.Decode(bytes.NewReader(body))
		if err != nil {
			return fmt.Errorf("decode frame: %w", err)
		}
		format = "jpeg"
	} else if strings.HasPrefix(string(body[:8]), "COVERECT") {
		return s.ingestDirtyRects(session, body)
	} else {
		return fmt.Errorf("unknown frame format")
	}

	s.mu.Lock()
	if session != s.session {
		if s.session != "" {
			s.metrics.recordReconnect()
		}
		s.clearQueuesLocked()
		s.needKeyframe.Store(true)
	}
	s.session = session
	if format == "png" || format == "jpeg" {
		s.needKeyframe.Store(false)
		rgba, ok := img.(*image.RGBA)
		if !ok {
			rgba = image.NewRGBA(img.Bounds())
			draw.Draw(rgba, rgba.Bounds(), img, image.Point{}, draw.Src)
		}
		s.latestRGBA = rgba
		img = rgba
	}
	s.latestPNG = pngBytes
	s.latestImg = img
	s.latestFormat = format
	s.size = img.Bounds().Size()
	now := s.now()
	s.frameTime = now
	s.frames++
	s.recordFPS(now)
	onFrame := s.onFrame
	s.mu.Unlock()
	s.metrics.recordFrame(format, len(body), time.Since(start))
	if onFrame != nil {
		onFrame()
	}
	return nil
}

type parsedDirtyRect struct {
	rx, ry, rw, rh int
	format         byte
	data           []byte
	jpegImg        image.Image
}

func vzValidFrameSize(w, h int) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w <= vzDisplayMaxPixels/h
}

func (s *vzDisplayServer) ingestDirtyRects(session string, body []byte) error {
	start := time.Now()
	if len(body) < 14 {
		return fmt.Errorf("dirty rect header too short")
	}
	w := int(binary.BigEndian.Uint16(body[8:10]))
	h := int(binary.BigEndian.Uint16(body[10:12]))
	numRects := int(binary.BigEndian.Uint16(body[12:14]))
	if !vzValidFrameSize(w, h) {
		return fmt.Errorf("invalid screen dimensions %dx%d", w, h)
	}
	if numRects > (len(body)-14)/13 {
		return fmt.Errorf("truncated dirty rect headers")
	}

	rects := make([]parsedDirtyRect, 0, numRects)
	offset := 14
	for i := 0; i < numRects; i++ {
		if len(body)-offset < 13 {
			return fmt.Errorf("truncated dirty rect header")
		}
		rx := int(binary.BigEndian.Uint16(body[offset : offset+2]))
		ry := int(binary.BigEndian.Uint16(body[offset+2 : offset+4]))
		rw := int(binary.BigEndian.Uint16(body[offset+4 : offset+6]))
		rh := int(binary.BigEndian.Uint16(body[offset+6 : offset+8]))
		format := body[offset+8]
		datalen := int(binary.BigEndian.Uint32(body[offset+9 : offset+13]))
		offset += 13
		if datalen < 0 || len(body)-offset < datalen {
			return fmt.Errorf("truncated dirty rect data")
		}
		data := body[offset : offset+datalen]
		offset += datalen

		if rx < 0 || ry < 0 || rw <= 0 || rh <= 0 || rx > w-rw || ry > h-rh {
			return fmt.Errorf("dirty rect out of bounds")
		}

		var jpegImg image.Image
		switch format {
		case 1: // JPEG tile
			cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
			if err != nil {
				return fmt.Errorf("decode jpeg tile dimensions: %w", err)
			}
			if cfg.Width != rw || cfg.Height != rh {
				return fmt.Errorf("jpeg tile dimensions %dx%d, want %dx%d", cfg.Width, cfg.Height, rw, rh)
			}
			jpegImg, err = jpeg.Decode(bytes.NewReader(data))
			if err != nil {
				return fmt.Errorf("decode jpeg tile: %w", err)
			}
		case 2, 3: // raw RGBA (2) or BGRA (3)
			expectedLen := rw * rh * 4
			if datalen != expectedLen {
				return fmt.Errorf("raw tile length mismatch: got %d, want %d", datalen, expectedLen)
			}
		default:
			return fmt.Errorf("unknown tile format %d", format)
		}

		rects = append(rects, parsedDirtyRect{
			rx:      rx,
			ry:      ry,
			rw:      rw,
			rh:      rh,
			format:  format,
			data:    data,
			jpegImg: jpegImg,
		})
	}
	if offset != len(body) {
		return fmt.Errorf("trailing dirty rect data")
	}

	s.mu.Lock()
	if session != s.session || s.latestRGBA == nil || s.latestRGBA.Rect.Dx() != w || s.latestRGBA.Rect.Dy() != h {
		s.needKeyframe.Store(true)
		s.mu.Unlock()
		return nil
	}
	if len(rects) == 0 {
		s.frameTime = s.now()
		s.mu.Unlock()
		s.metrics.recordFrame("heartbeat", len(body), time.Since(start))
		return nil
	}

	for _, r := range rects {
		if r.format == 1 && r.jpegImg != nil {
			draw.Draw(s.latestRGBA, image.Rect(r.rx, r.ry, r.rx+r.rw, r.ry+r.rh), r.jpegImg, image.Point{}, draw.Src)
		} else if r.format == 2 {
			for row := 0; row < r.rh; row++ {
				dstIdx := s.latestRGBA.PixOffset(r.rx, r.ry+row)
				srcIdx := row * r.rw * 4
				for col := 0; col < r.rw; col++ {
					s.latestRGBA.Pix[dstIdx+col*4] = r.data[srcIdx+col*4]
					s.latestRGBA.Pix[dstIdx+col*4+1] = r.data[srcIdx+col*4+1]
					s.latestRGBA.Pix[dstIdx+col*4+2] = r.data[srcIdx+col*4+2]
					s.latestRGBA.Pix[dstIdx+col*4+3] = 0xFF
				}
			}
		} else if r.format == 3 {
			for row := 0; row < r.rh; row++ {
				dstIdx := s.latestRGBA.PixOffset(r.rx, r.ry+row)
				srcIdx := row * r.rw * 4
				for col := 0; col < r.rw; col++ {
					s.latestRGBA.Pix[dstIdx+col*4] = r.data[srcIdx+col*4+2]
					s.latestRGBA.Pix[dstIdx+col*4+1] = r.data[srcIdx+col*4+1]
					s.latestRGBA.Pix[dstIdx+col*4+2] = r.data[srcIdx+col*4]
					s.latestRGBA.Pix[dstIdx+col*4+3] = 0xFF
				}
			}
		}
	}

	if session != s.session {
		s.clearQueuesLocked()
	}
	s.session = session
	s.latestPNG = nil
	s.latestImg = s.latestRGBA
	s.latestFormat = "tiles"
	s.size = image.Point{X: w, Y: h}
	now := s.now()
	s.frameTime = now
	s.frames++
	s.recordFPS(now)
	onFrame := s.onFrame
	s.mu.Unlock()
	s.metrics.recordFrame("tiles", len(body), time.Since(start))

	if onFrame != nil {
		onFrame()
	}
	return nil
}

func (s *vzDisplayServer) recordFPS(now time.Time) {
	s.fpsWindow = append(s.fpsWindow, now)
	cutoff := now.Add(-1 * time.Second)
	idx := 0
	for idx < len(s.fpsWindow) && s.fpsWindow[idx].Before(cutoff) {
		idx++
	}
	s.fpsWindow = s.fpsWindow[idx:]
	if len(s.fpsWindow) > 1 {
		dt := now.Sub(s.fpsWindow[0]).Seconds()
		if dt > 0 {
			s.fps = float64(len(s.fpsWindow)-1) / dt
		}
	}
}

func isVZReliableCommand(cmd string) bool {
	return strings.HasPrefix(cmd, "file:") ||
		strings.HasPrefix(cmd, "clip:") ||
		strings.HasPrefix(cmd, "paste:") ||
		strings.HasPrefix(cmd, "clipboard:")
}

func (s *vzDisplayServer) nextSeqLocked() uint64 {
	s.nextCmdSeq++
	return s.nextCmdSeq
}

func (s *vzDisplayServer) notifyControl() {
	select {
	case s.controlNotify <- struct{}{}:
	default:
	}
}

func (s *vzDisplayServer) clearQueuesLocked() {
	s.reliableQueue = nil
	s.inputQueue = nil
	s.pendingMove = nil
}

func (s *vzDisplayServer) queuedCountLocked() int {
	n := len(s.reliableQueue) + len(s.inputQueue)
	if s.pendingMove != nil {
		n++
	}
	return n
}

func (s *vzDisplayServer) appendInputItemLocked(item vzQueuedCommand) {
	if len(s.inputQueue) >= vzDisplayQueueMax {
		s.inputQueue = []vzQueuedCommand{{seq: s.nextSeqLocked(), cmd: "release"}}
	}
	s.inputQueue = append(s.inputQueue, item)
}

func (s *vzDisplayServer) flushPendingMoveLocked() {
	if s.pendingMove == nil {
		return
	}
	move := *s.pendingMove
	s.pendingMove = nil
	s.appendInputItemLocked(move)
}

func (s *vzDisplayServer) enqueueReliableLocked(command string) error {
	if command == "" {
		return nil
	}
	if len(s.reliableQueue) >= vzDisplayReliableQueueMax {
		return errVZControlQueueFull
	}
	// Keep the encoded batch below the guest's 16 MiB control limit.
	remaining := 14 << 20
	for _, item := range s.reliableQueue {
		remaining -= len(item.cmd)
	}
	if len(command) > remaining {
		return errVZControlQueueFull
	}
	s.flushPendingMoveLocked()
	s.reliableQueue = append(s.reliableQueue, vzQueuedCommand{seq: s.nextSeqLocked(), cmd: command, queuedAt: s.clockNow()})
	return nil
}

// Only a matching guest with recent frame or control activity can receive input.
func (s *vzDisplayServer) drainControl(session string) []string {
	return s.takeControl(session, vzDisplayQueueMax+vzDisplayReliableQueueMax+1)
}

func (s *vzDisplayServer) takeControl(session string, limit int) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if session != s.session {
		return []string{}
	}
	freshFrame := !s.frameTime.IsZero() && s.now().Sub(s.frameTime) <= vzDisplayStale
	freshControl := !s.controlTime.IsZero() && s.now().Sub(s.controlTime) <= vzDisplayStale
	if !freshFrame && !freshControl {
		return []string{}
	}
	return s.takeCommandsLocked(limit)
}

func (s *vzDisplayServer) clockNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *vzDisplayServer) takeCommandsLocked(limit int) []string {
	n := min(limit, s.queuedCountLocked())
	now := s.clockNow()
	commands := make([]string, 0, n)
	for range n {
		var item vzQueuedCommand
		switch {
		case len(s.reliableQueue) > 0 && (len(s.inputQueue) == 0 || s.reliableQueue[0].seq < s.inputQueue[0].seq):
			item = s.reliableQueue[0]
			s.reliableQueue[0] = vzQueuedCommand{}
			s.reliableQueue = s.reliableQueue[1:]
		case len(s.inputQueue) > 0:
			item = s.inputQueue[0]
			s.inputQueue[0] = vzQueuedCommand{}
			s.inputQueue = s.inputQueue[1:]
		default:
			item = *s.pendingMove
			s.pendingMove = nil
		}
		if !item.queuedAt.IsZero() {
			s.metrics.recordInputDelivery(now.Sub(item.queuedAt))
		}
		commands = append(commands, item.cmd)
	}
	return commands
}

func (s *vzDisplayServer) enqueueReliable(command string) error {
	if command == "" {
		return nil
	}
	s.mu.Lock()
	err := s.enqueueReliableLocked(command)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.notifyControl()
	return nil
}

// Overflow releases held input before accepting more events.
func (s *vzDisplayServer) enqueue(command string) {
	s.enqueueCommand(command, false)
}

func (s *vzDisplayServer) enqueueCommand(command string, replaceableMove bool) {
	if command == "" {
		return
	}
	s.mu.Lock()
	now := s.clockNow()
	if replaceableMove {
		s.pendingMove = &vzQueuedCommand{seq: s.nextSeqLocked(), cmd: command, queuedAt: now}
	} else {
		s.flushPendingMoveLocked()
		s.appendInputItemLocked(vzQueuedCommand{seq: s.nextSeqLocked(), cmd: command, queuedAt: now})
	}
	s.mu.Unlock()
	s.notifyControl()
}

// snapshot returns the latest decoded frame and the running frame count, used
// by the viewer to update the window only when a new frame has arrived.
func (s *vzDisplayServer) snapshot(after int64) (*image.RGBA, int64) {
	return s.snapshotInto(after, nil)
}

func (s *vzDisplayServer) snapshotInto(after int64, dst *image.RGBA) (*image.RGBA, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latestRGBA == nil || s.frames == after {
		return nil, s.frames
	}
	if dst == nil || dst.Rect != s.latestRGBA.Rect || dst.Stride != s.latestRGBA.Stride || len(dst.Pix) != len(s.latestRGBA.Pix) {
		img := *s.latestRGBA
		img.Pix = bytes.Clone(img.Pix)
		return &img, s.frames
	}
	copy(dst.Pix, s.latestRGBA.Pix)
	return dst, s.frames
}

// latestPNGBytes returns the most recent raw PNG frame, encoding an immutable
// snapshot outside s.mu and caching only against the matching frame generation.
func (s *vzDisplayServer) latestPNGBytes() []byte {
	s.mu.Lock()
	if len(s.latestPNG) > 0 {
		out := s.latestPNG
		s.mu.Unlock()
		return out
	}
	if s.latestRGBA == nil && s.latestImg == nil {
		s.mu.Unlock()
		return nil
	}
	gen := s.frames
	var snap image.Image
	if s.latestRGBA != nil {
		cp := *s.latestRGBA
		cp.Pix = bytes.Clone(cp.Pix)
		snap = &cp
	} else {
		snap = s.latestImg
	}
	encode := s.encodePNG
	if encode == nil {
		encode = png.Encode
	}
	s.mu.Unlock()

	var buf bytes.Buffer
	if err := encode(&buf, snap); err != nil {
		return nil
	}
	encoded := buf.Bytes()

	s.mu.Lock()
	if s.frames == gen && len(s.latestPNG) == 0 {
		s.latestPNG = encoded
	}
	s.mu.Unlock()
	return encoded
}

func (s *vzDisplayServer) frameSize() image.Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.size
}

// newVZDisplayToken returns a fresh URL path token matching the research
// receiver (24 random bytes, hex-encoded).
func newVZDisplayToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

type vzDisplayOption func(*vzDisplayServer)

func withExportDir(dir string) vzDisplayOption {
	return func(s *vzDisplayServer) {
		s.exportDir = dir
	}
}

func withGuestRoot(root string) vzDisplayOption {
	return func(s *vzDisplayServer) {
		s.guestRoot = root
	}
}

func withClipboard(allow bool) vzDisplayOption {
	return func(s *vzDisplayServer) {
		s.allowClipboard = allow
	}
}

func withGuestClipboardHost(allow bool) vzDisplayOption {
	return func(s *vzDisplayServer) {
		s.allowGuestClipboardHost = allow
		if allow {
			s.allowClipboard = true
		}
	}
}

func newVZDisplayFlagSet(name string, audio *bool, clipboard *bool) (*flag.FlagSet, *string, *string, *string, *string, *time.Duration, *string, *string, *bool, *string, *string, *string) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.BoolVar(audio, "audio", false, "play cove-audio stereo PCM with ffplay")
	fs.BoolVar(clipboard, "clipboard", false, "enable opt-in clipboard sharing in the viewer (default: false)")
	vm := fs.String("vm", "", "registered VM name")
	vmDirFlag := fs.String("vm-dir", "", "VM state directory (bypasses the -vm registration lookup)")
	tokenFileFlag := fs.String("token-file", "", "path to file containing Bearer auth token of at least 32 hex characters (default: <vmDir>/display-endpoint.json)")
	listen := fs.String("listen", vzDisplayDefault, "host address for the guest frame receiver (falls back to all interfaces if the VZ gateway is not up yet)")
	refresh := fs.Duration("refresh", 16*time.Millisecond, "window refresh interval")
	exportDirFlag := fs.String("export-dir", "", "host export directory for pulled files (default: <vmDir>/export or ./export)")
	guestRootFlag := fs.String("guest-root", vzDisplayGuestRoot, "allowed guest filesystem root for pushed files")
	clipboardGuestFlag := fs.Bool("clipboard-guest-to-host", false, "allow guest to overwrite host clipboard (default: false; implies -clipboard)")
	agentFile := fs.String("agent-file", "", "Windows ARM64 agent executable to offer for download")
	agentSHA256 := fs.String("agent-sha256", "", "required SHA-256 of the selected agent executable")
	agentVersion := fs.String("agent-version", "", "version of the selected agent executable")
	return fs, vm, vmDirFlag, tokenFileFlag, listen, refresh, exportDirFlag, guestRootFlag, clipboardGuestFlag, agentFile, agentSHA256, agentVersion
}

func printVZDisplayUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: cove vz-display [flags]")
	fmt.Fprintln(w, "\nOpen the Windows-on-VZ display viewer and guest capture receiver.")
	fmt.Fprintln(w, "\nFlags:")
	fs, _, _, _, _, _, _, _, _, _, _, _ := newVZDisplayFlagSet("vz-display", new(bool), new(bool))
	fs.SetOutput(w)
	fs.PrintDefaults()
}

func runVZDisplayCommand(env commandEnv, name string, args []string) int {
	var audio bool
	var clipboard bool
	fs, vm, vmDirFlag, tokenFileFlag, listen, refresh, exportDirFlag, guestRootFlag, clipboardGuestFlag, agentFile, agentSHA256, agentVersion := newVZDisplayFlagSet(name, &audio, &clipboard)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printVZDisplayUsage(env.Stdout)
			return 0
		}
		fmt.Fprintf(env.Stderr, "vz-display: %v\n", err)
		printVZDisplayUsage(env.Stderr)
		return 2
	}
	var artifact *vzAgentArtifact
	if *agentFile != "" || *agentSHA256 != "" || *agentVersion != "" {
		var err error
		artifact, err = loadVZAgentArtifact(*agentFile, *agentVersion, *agentSHA256)
		if err != nil {
			fmt.Fprintf(env.Stderr, "vz-display: %v\n", err)
			return 2
		}
	}
	dir, display, err := resolveVZDisplayDir(*vm, *vmDirFlag)
	if err != nil {
		fmt.Fprintf(env.Stderr, "vz-display: %v\n", err)
		return 2
	}
	token, err := resolveVZDisplayTokenFromFile(dir, *tokenFileFlag)
	if err != nil {
		fmt.Fprintf(env.Stderr, "vz-display: %v\n", err)
		return 1
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	opts := []vzDisplayOption{
		func(s *vzDisplayServer) { s.agentArtifact = artifact },
		withGuestRoot(*guestRootFlag),
		withClipboard(clipboard),
		withGuestClipboardHost(*clipboardGuestFlag),
	}
	if audio {
		play, err := vzAudioPlayer()
		if err != nil {
			fmt.Fprintln(env.Stderr, err)
			return 1
		}
		opts = append(opts, func(s *vzDisplayServer) { s.playAudio = play })
	}
	if *exportDirFlag != "" {
		opts = append(opts, withExportDir(*exportDirFlag))
	} else if dir != "" {
		opts = append(opts, withExportDir(filepath.Join(dir, "export")))
	}

	if err := runWindowsVZDisplayWindow(ctx, dir, display, *listen, token, *refresh, opts...); err != nil {
		fmt.Fprintf(env.Stderr, "vz-display: %v\n", err)
		return 1
	}
	return 0
}

// resolveVZDisplayDir selects the VM state directory from an explicit -vm-dir
// path or a registered -vm name, and returns a display name for the window.
func resolveVZDisplayDir(vm, vmDir string) (dir, name string, err error) {
	if vmDir != "" {
		info, statErr := os.Stat(vmDir)
		if statErr != nil {
			return "", "", fmt.Errorf("vm-dir: %w", statErr)
		}
		if !info.IsDir() {
			return "", "", fmt.Errorf("vm-dir: %s is not a directory", vmDir)
		}
		return vmDir, filepath.Base(filepath.Clean(vmDir)), nil
	}
	if vm == "" {
		return "", "", fmt.Errorf("one of -vm or -vm-dir is required")
	}
	dir, err = requireExistingVMDir("vz-display", vm)
	if err != nil {
		return "", "", err
	}
	return dir, vm, nil
}

func resolveVZDisplayTokenFromFile(vmDir, tokenFile string) (string, error) {
	if strings.TrimSpace(tokenFile) != "" {
		tok, err := wintransport.ReadTokenFile(tokenFile)
		if err != nil {
			return "", err
		}
		if err := validateVZDisplayToken(tok); err != nil {
			return "", fmt.Errorf("%s: %w", tokenFile, err)
		}
		return tok, nil
	}
	if ep, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(vmDir)); err == nil {
		return ep.Token, nil
	}
	return resolveVZDisplayToken(vmDir, "")
}

// resolveVZDisplayToken returns the Bearer token for the frame receiver. An
// explicit token wins; otherwise it reads <vmDir>/token, and when that is
// absent mints a random token and persists it there (0600).
func resolveVZDisplayToken(vmDir, flagToken string) (string, error) {
	if flagToken != "" {
		if err := validateVZDisplayToken(flagToken); err != nil {
			return "", err
		}
		return flagToken, nil
	}
	tokenPath := filepath.Join(vmDir, "token")
	if data, err := os.ReadFile(tokenPath); err == nil {
		token := strings.TrimSpace(string(data))
		if err := validateVZDisplayToken(token); err != nil {
			return "", fmt.Errorf("%s: %w", tokenPath, err)
		}
		return token, nil
	}
	token, err := newVZDisplayToken()
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("save token: %w", err)
	}
	return token, nil
}

const vzDisplayMinTokenLen = 32

func validateVZDisplayToken(token string) error {
	if len(token) < vzDisplayMinTokenLen {
		return fmt.Errorf("token must be at least %d hex characters", vzDisplayMinTokenLen)
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return fmt.Errorf("token must contain only hex characters")
		}
	}
	return nil
}

var vzDefaultNATPrefix = netip.MustParsePrefix("192.168.64.0/24")

func vzParsePeerIP(remoteAddr string) (netip.Addr, bool) {
	if remoteAddr == "" {
		return netip.Addr{}, false
	}
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func vzAllowedPeerIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsLoopback() || vzDefaultNATPrefix.Contains(ip)
}

func isAllowedPeerRequest(r *http.Request) bool {
	ip, ok := vzParsePeerIP(r.RemoteAddr)
	return ok && vzAllowedPeerIP(ip)
}

type vzPeerFilterListener struct {
	net.Listener
	allow func(netip.Addr) bool
}

func (l *vzPeerFilterListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if addr, ok := vzParsePeerIP(conn.RemoteAddr().String()); ok && l.allow(addr) {
			return conn, nil
		}
		conn.Close()
	}
}

func vzDisplayFallbackAddr(listenAddr string) string {
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil || host != vzDisplayGateway {
		return ""
	}
	return net.JoinHostPort("", port)
}

func serveVZDisplay(s *http.Server, l net.Listener) {
	if err := s.Serve(tls.NewListener(l, s.TLSConfig)); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintf(os.Stderr, "vz-display: serve %s: %v\n", l.Addr(), err)
	}
}

func (s *vzDisplayServer) listen(listenAddr string) (net.Listener, error) {
	return vzDisplayListenWith(listenAddr, net.Listen, 3, 50*time.Millisecond, func(ip netip.Addr) bool {
		if vzAllowedPeerIP(ip) {
			return true
		}
		if s.metrics.recordRejectedPeer(time.Now()) {
			fmt.Fprintf(os.Stderr, "vz-display: rejected peer %s\n", ip)
		}
		return false
	})
}

func vzDisplayListenWith(
	listenAddr string,
	listen func(network, addr string) (net.Listener, error),
	retries int,
	retryDelay time.Duration,
	allowPeer func(netip.Addr) bool,
) (net.Listener, error) {
	portInUseErr := func(err error) error {
		return fmt.Errorf("port already in use (%w) — another cove vz-display server or VM session may be running; stop the existing session or specify a different address via -listen", err)
	}
	wrap := func(l net.Listener) net.Listener {
		return &vzPeerFilterListener{Listener: l, allow: allowPeer}
	}

	listener, err := listen("tcp", listenAddr)
	if err == nil {
		return wrap(listener), nil
	}
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, portInUseErr(err)
	}
	fallback := vzDisplayFallbackAddr(listenAddr)
	if fallback == "" || !errors.Is(err, syscall.EADDRNOTAVAIL) {
		return nil, err
	}

	for i := 0; i < retries; i++ {
		if retryDelay > 0 {
			time.Sleep(retryDelay)
		}
		listener, err = listen("tcp", listenAddr)
		if err == nil {
			return wrap(listener), nil
		}
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, portInUseErr(err)
		}
		if !errors.Is(err, syscall.EADDRNOTAVAIL) {
			return nil, err
		}
	}

	// The NAT gateway is IPv4. An unrelated IPv6 listener may own this port.
	fallbackListener, fallbackErr := listen("tcp4", fallback)
	if fallbackErr != nil {
		if errors.Is(fallbackErr, syscall.EADDRINUSE) {
			return nil, portInUseErr(fallbackErr)
		}
		return nil, fmt.Errorf("vz gateway %s unavailable (%v) and peer-filtered fallback %s failed (%w); start the VM first or pass -listen", listenAddr, err, fallback, fallbackErr)
	}
	return wrap(fallbackListener), nil
}

func newVZDisplayHTTPServer(h http.Handler) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
}

// runWindowsVZDisplayWindow opens a native window mirroring the Windows guest
// desktop. Unlike the QEMU viewer (which pulls frames over RFB), Apple VZ
// provides no scanout for Windows guests, so the in-guest capture agent pushes
// frames to a host HTTP receiver and polls for input. This is the host half of
// that pipeline: an embedded receiver plus an AppKit window whose input events
// are translated into agent commands.
func runWindowsVZDisplayWindow(ctx context.Context, vmDir, name, listenAddr, token string, refresh time.Duration, opts ...vzDisplayOption) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if refresh <= 0 {
		refresh = 200 * time.Millisecond
	}
	if err := validateVZDisplayToken(token); err != nil {
		return err
	}
	if err := checkWindowsCloneCredentialsReady(vmDir); err != nil {
		return err
	}
	server := newVZDisplayServer(token)
	defer server.close()
	for _, opt := range opts {
		opt(server)
	}

	listener, err := server.listen(listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	defer listener.Close()
	if vmDir != "" {
		if err := server.prepareStaging(vmDir); err != nil {
			return fmt.Errorf("prepare staging dir: %w", err)
		}
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listenURL := fmt.Sprintf("https://%s:%d", vzDisplayGateway, port)
	ep, certPEM, keyPEM, err := wintransport.EnsureDisplayEndpoint(vmDir, listenURL)
	if err != nil {
		return fmt.Errorf("ensure display tls endpoint: %w", err)
	}
	if ep.Token != token {
		ep.Token = token
		if err := wintransport.WriteEndpointConfig(wintransport.DisplayEndpointPath(vmDir), ep); err != nil {
			return fmt.Errorf("write display-endpoint.json: %w", err)
		}
	}
	srvTLS, err := wintransport.ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		return fmt.Errorf("configure display tls: %w", err)
	}
	httpServer := newVZDisplayHTTPServer(server.handler())
	httpServer.TLSConfig = srvTLS
	go serveVZDisplay(httpServer, listener)
	defer httpServer.Close()

	if loopbackListener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
		defer loopbackListener.Close()
		go serveVZDisplay(httpServer, loopbackListener)
	}

	input := &vzDisplayInput{server: server}
	if server.onReady != nil {
		server.onReady()
	}
	first := vzDisplayPlaceholder(1280, 800)

	app := ensureAppReady(appkit.NSApplicationActivationPolicyRegular)
	var closed atomic.Bool
	var view appkit.NSImageView
	var window appkit.NSWindow
	var windowDelegate appkit.NSWindowDelegateObject
	var frameAutosaveName appkit.NSWindowFrameAutosaveName
	var menuTarget objc.ID
	var statusLabel appkit.NSTextField
	runOnUIThreadSync(func() {
		transformToForegroundApp()
		setAppIcon(&app)
		setDockBadgeLabel(app, name)
		rect := imageContentRect(first)
		view = newVZDisplayImageView(corefoundation.CGRect{Size: rect.Size}, input)
		view.NSView.SetWantsLayer(true)
		view.SetImageScaling(appkit.NSImageScaleAxesIndependently)
		view.NSView.SetAutoresizingMask(appkit.NSViewWidthSizable | appkit.NSViewHeightSizable)
		presentVZDisplayImage(first, view.SetImage)

		statusLabel = appkit.NewTextFieldLabelWithString(vzDisplayStateMessage("waiting-for-agent"))
		fontClass := appkit.GetNSFontClass()
		font := fontClass.SystemFontOfSizeWeight(15, -0.2)
		statusLabel.SetFont(font)
		statusLabel.SetAlignment(appkit.NSTextAlignmentCenter)
		textColor := objc.Send[objc.ID](objc.ID(objc.GetClass("NSColor")), objc.Sel("colorWithWhite:alpha:"), 1.0, 0.7)
		objc.Send[objc.ID](statusLabel.ID, objc.Sel("setTextColor:"), textColor)
		objc.Send[objc.ID](statusLabel.ID, objc.Sel("setBezeled:"), false)
		objc.Send[objc.ID](statusLabel.ID, objc.Sel("setDrawsBackground:"), false)
		objc.Send[objc.ID](statusLabel.ID, objc.Sel("setEditable:"), false)
		labelHeight := 60.0
		statusLabel.SetFrame(corefoundation.CGRect{
			Origin: corefoundation.CGPoint{X: 0, Y: (rect.Size.Height - labelHeight) / 2},
			Size:   corefoundation.CGSize{Width: rect.Size.Width, Height: labelHeight},
		})
		objc.Send[objc.ID](statusLabel.ID, objc.Sel("setAutoresizingMask:"), uint(2|8|16|32))
		view.NSView.AddSubview(&statusLabel.NSView)

		window = appkit.NewWindowWithContentRectStyleMaskBackingDefer(
			rect,
			appkit.NSWindowStyleMaskTitled|
				appkit.NSWindowStyleMaskClosable|
				appkit.NSWindowStyleMaskMiniaturizable|
				appkit.NSWindowStyleMaskResizable,
			appkit.NSBackingStoreBuffered,
			false,
		)
		window.SetTitleVisibility(appkit.NSWindowTitleVisible)
		window.SetTitle("Windows VM — " + name + " [waiting-for-agent]")
		window.SetReleasedWhenClosed(false)
		window.SetContentView(view.NSView)
		window.SetAcceptsMouseMovedEvents(true)
		restoredFrame, autosaveName := configureWindowFramePersistenceForVM(window, name, vmDir, "windows-vz")
		frameAutosaveName = autosaveName
		if !restoredFrame {
			window.Center()
		}
		windowDelegate = appkit.NewNSWindowDelegate(appkit.NSWindowDelegateConfig{
			ShouldClose: func(_ appkit.NSWindow) bool {
				input.release()
				closed.Store(true)
				return true
			},
			DidResignKey: func(foundation.NSNotification) { input.release() },
		})
		window.SetDelegate(windowDelegate)
		menuTarget = newVZDisplayMenuTarget(server, vmDir, &closed, &window)
		setupVZDisplayMainMenu(menuTarget)
		window.MakeKeyAndOrderFront(nil)
		window.OrderFrontRegardless()
		window.MakeKeyWindow()
		window.MakeFirstResponder(view.NSResponder)
		window.DisplayIfNeeded()
		app.Unhide(nil)
		app.Activate()
		running := appkit.NewRunningApplicationWithProcessIdentifier(int32(os.Getpid()))
		running.ActivateWithOptions(appkit.NSApplicationActivateIgnoringOtherApps)
		objc.Send[objc.ID](window.ID, objc.Sel("retain"))
	})
	_ = windowDelegate
	_ = menuTarget
	defer runOnUIThreadSync(func() {
		if window.ID != 0 {
			if frameAutosaveName != "" {
				window.SaveFrameUsingName(frameAutosaveName)
			}
			window.OrderOut(nil)
			objc.Send[struct{}](window.ID, objc.Sel("release"))
		}
	})

	var workers sync.WaitGroup
	workers.Go(func() {
		vzDisplayRefreshLoop(ctx, server, refresh, &closed, func(img *image.RGBA) {
			runOnUIThreadSync(func() {
				if closed.Load() || ctx.Err() != nil {
					return
				}
				presentVZDisplayImage(img, view.SetImage)
			})
		})
	})
	workers.Go(func() {
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		previous := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if closed.Load() {
				return
			}
			state := server.connectionState()
			if state == previous {
				continue
			}
			runOnUIThreadSync(func() {
				if closed.Load() || ctx.Err() != nil {
					return
				}
				if previous == "connected" && state != "connected" {
					input.release()
				}
				statusLabel.SetStringValue(vzDisplayStateMessage(state))
				statusLabel.NSView.SetHidden(state == "connected")
				window.SetTitle("Windows VM — " + name + " [" + state + "]")
			})
			previous = state
		}
	})

	runAppEventLoopUntil(app, func() bool { return closed.Load() || ctx.Err() != nil })
	cancel()
	finished := make(chan struct{})
	go func() {
		workers.Wait()
		close(finished)
	}()
	// Workers may still be waiting for a queued UI callback.
	runAppEventLoopUntil(app, func() bool {
		select {
		case <-finished:
			return true
		default:
			return false
		}
	})
	return nil
}

// The event loop drains queued UI work outside its autorelease pool.
// Drain AppKit's temporary image references after every frame replacement.
func presentVZDisplayImage(img *image.RGBA, setImage func(appkit.INSImage)) {
	objc.AutoreleasePool(func() {
		frame := vzDisplayImage(img)
		if frame.ID != 0 {
			defer frame.Release()
			setImage(frame)
		}
	})
}

// vzDisplayImage copies the snapshot into AppKit-owned storage. Re-encoding
// the entire desktop as JPEG on the main thread also blurs small tile updates.
func vzDisplayImage(img *image.RGBA) appkit.NSImage {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	if w == 0 || h == 0 {
		return appkit.NSImage{}
	}
	rep := appkit.NewBitmapImageRepWithBitmapDataPlanesPixelsWidePixelsHighBitsPerSampleSamplesPerPixelHasAlphaIsPlanarColorSpaceNameBytesPerRowBitsPerPixel(
		nil, w, h, 8, 4, true, false, appkit.DeviceRGBColorSpace, 4*w, 32)
	if rep.ID == 0 {
		return appkit.NSImage{}
	}
	defer rep.Release()
	var planes [5]*byte
	rep.GetBitmapDataPlanes(&planes[0])
	if planes[0] == nil {
		return appkit.NSImage{}
	}
	stride := rep.BytesPerRow()
	pixels := unsafe.Slice(planes[0], stride*h)
	if stride == img.Stride && stride == 4*w && img.Rect.Min == (image.Point{}) {
		copy(pixels, img.Pix[:stride*h])
	} else {
		for y := range h {
			copy(pixels[y*stride:][:4*w], img.Pix[y*img.Stride:][:4*w])
		}
	}
	frame := appkit.NewImageWithSize(corefoundation.CGSize{Width: float64(w), Height: float64(h)})
	frame.AddRepresentation(&rep.NSImageRep)
	return frame
}

// vzDisplayRefreshLoop pushes each newly arrived frame into the window. It runs
// off the UI thread and only marshals a frame when the count advances.
func vzDisplayRefreshLoop(ctx context.Context, server *vzDisplayServer, refresh time.Duration, closed *atomic.Bool, update func(*image.RGBA)) {
	if refresh <= 0 || refresh > 16*time.Millisecond {
		refresh = 16 * time.Millisecond
	}
	frameNotify := make(chan struct{}, 1)
	server.mu.Lock()
	server.onFrame = func() {
		select {
		case frameNotify <- struct{}{}:
		default:
		}
	}
	server.mu.Unlock()

	t := time.NewTicker(refresh)
	defer t.Stop()
	var lastFrames int64
	var reuse *image.RGBA
	for {
		select {
		case <-ctx.Done():
			return
		case <-frameNotify:
		case <-t.C:
		}
		if closed.Load() {
			return
		}
		start := time.Now()
		img, frames := server.snapshotInto(lastFrames, reuse)
		if img == nil || frames == lastFrames {
			continue
		}
		reuse = img
		lastFrames = frames
		update(img)
		server.metrics.recordPresent(time.Since(start))
	}
}

// vzDisplayPlaceholder returns a neutral frame shown until the guest connects.
func vzDisplayPlaceholder(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{0x1e, 0x1e, 0x24, 0xff}}, image.Point{}, draw.Src)
	return img
}

// vzDisplayInput translates AppKit events into guest input commands queued on
// the receiver. It reads the live frame size so pointer coordinates always
// match the frame the user is looking at.
type vzDisplayInput struct {
	server     *vzDisplayServer
	pressed    [128]bool
	markedText string
}

func (i *vzDisplayInput) sendPointer(self objc.ID, event appkit.NSEvent, flags int) {
	size := i.server.frameSize()
	if size.X <= 0 || size.Y <= 0 {
		return // no frame yet; nothing to map against
	}
	view := appkit.NSViewFromID(self)
	p := view.ConvertPointFromView(event.LocationInWindow(), appkit.NSView{})
	bounds := view.Bounds().Size
	// AppKit views are bottom-left origin; the guest expects top-left.
	x, y := vzMapPoint(p.X, bounds.Height-p.Y, bounds.Width, bounds.Height, size)
	i.server.enqueueCommand(vzPointerCommand(x, y, flags), event.Type() == appkit.NSEventTypeMouseMoved)
}

func (i *vzDisplayInput) sendWheel(event appkit.NSEvent) {
	delta := int(event.ScrollingDeltaY())
	if delta == 0 {
		delta = int(event.DeltaY() * 120)
	}
	if delta != 0 {
		i.server.enqueue(vzWheelCommand(delta))
	}
}

func (i *vzDisplayInput) sendKey(event appkit.NSEvent) {
	i.keyWithModifiers(event.KeyCode(), event.Characters(), event.ModifierFlags(), true)
}

// vzSpecialKey maps the non-text keys the guest needs as virtual-key codes.
// Printable keys are delivered as text so layout translation stays in the guest.
func vzSpecialKey(code uint16) (int, bool) {
	switch code {
	case 0x24, 0x4c: // Return, keypad Enter
		return 0x0D, true
	case 0x33: // Delete (Backspace)
		return 0x08, true
	case 0x75: // Forward Delete
		return 0x2E, true
	case 0x30: // Tab
		return 0x09, true
	case 0x35: // Escape
		return 0x1B, true
	case 0x7B: // Left
		return 0x25, true
	case 0x7C: // Right
		return 0x27, true
	case 0x7D: // Down
		return 0x28, true
	case 0x7E: // Up
		return 0x26, true
	}
	return 0, false
}

func newVZDisplayImageView(frame corefoundation.CGRect, input *vzDisplayInput) appkit.NSImageView {
	className := fmt.Sprintf("CoveVZDisplayImageView_%d", vzDisplayViewClassCounter.Add(1))
	methods := []objc.MethodDef{
		{Cmd: objc.RegisterName("acceptsFirstResponder"), Fn: func(objc.ID, objc.SEL) bool { return true }},
		{Cmd: objc.RegisterName("acceptsFirstMouse:"), Fn: func(objc.ID, objc.SEL, objc.ID) bool { return true }},
		{Cmd: objc.RegisterName("mouseMoved:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) {
			input.sendPointer(self, appkit.NSEventFromID(e), vzPointerMove)
		}},
		{Cmd: objc.RegisterName("mouseDragged:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) {
			input.sendPointer(self, appkit.NSEventFromID(e), vzPointerMove)
		}},
		{Cmd: objc.RegisterName("mouseDown:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) {
			input.sendPointer(self, appkit.NSEventFromID(e), vzPointerLeftDown)
		}},
		{Cmd: objc.RegisterName("mouseUp:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) {
			input.sendPointer(self, appkit.NSEventFromID(e), vzPointerLeftUp)
		}},
		{Cmd: objc.RegisterName("rightMouseDown:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) {
			input.sendPointer(self, appkit.NSEventFromID(e), vzPointerRightDown)
		}},
		{Cmd: objc.RegisterName("rightMouseUp:"), Fn: func(self objc.ID, _ objc.SEL, e objc.ID) {
			input.sendPointer(self, appkit.NSEventFromID(e), vzPointerRightUp)
		}},
		{Cmd: objc.RegisterName("scrollWheel:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) {
			input.sendWheel(appkit.NSEventFromID(e))
		}},
		{Cmd: objc.RegisterName("keyDown:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) {
			input.sendKey(appkit.NSEventFromID(e))
		}},
		{Cmd: objc.RegisterName("keyUp:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) {
			input.key(appkit.NSEventFromID(e).KeyCode(), "", false)
		}},
		{Cmd: objc.RegisterName("flagsChanged:"), Fn: func(_ objc.ID, _ objc.SEL, e objc.ID) {
			event := appkit.NSEventFromID(e)
			input.modifiers(event.KeyCode(), event.ModifierFlags())
		}},
		{Cmd: objc.RegisterName("insertText:replacementRange:"), Fn: func(_ objc.ID, _ objc.SEL, str objc.ID, _ foundation.NSRange) {
			if str == 0 {
				return
			}
			// NSTextInputClient passes either NSString or NSAttributedString.
			if objc.Send[bool](str, objc.Sel("respondsToSelector:"), objc.Sel("string")) {
				str = objc.Send[objc.ID](str, objc.Sel("string"))
			}
			input.insertText(foundation.NSStringFromID(str).String())
		}},
		{Cmd: objc.RegisterName("setMarkedText:selectedRange:replacementRange:"), Fn: func(_ objc.ID, _ objc.SEL, str objc.ID, _ foundation.NSRange, _ foundation.NSRange) {
			if str == 0 {
				input.unmarkText()
				return
			}
			if objc.Send[bool](str, objc.Sel("respondsToSelector:"), objc.Sel("string")) {
				str = objc.Send[objc.ID](str, objc.Sel("string"))
			}
			input.setMarkedText(foundation.NSStringFromID(str).String())
		}},
		{Cmd: objc.RegisterName("unmarkText"), Fn: func(objc.ID, objc.SEL) {
			input.unmarkText()
		}},
		{Cmd: objc.RegisterName("hasMarkedText"), Fn: func(objc.ID, objc.SEL) bool {
			return input.hasMarkedText()
		}},
		{Cmd: objc.RegisterName("markedRange"), Fn: func(objc.ID, objc.SEL) foundation.NSRange {
			if !input.hasMarkedText() {
				return foundation.NSRange{Location: ^uint(0), Length: 0}
			}
			return foundation.NSRange{Location: 0, Length: uint(len(input.markedText))}
		}},
		{Cmd: objc.RegisterName("selectedRange"), Fn: func(objc.ID, objc.SEL) foundation.NSRange {
			return foundation.NSRange{Location: 0, Length: 0}
		}},
		{Cmd: objc.RegisterName("validAttributesForMarkedText"), Fn: func(objc.ID, objc.SEL) objc.ID {
			return foundation.NewArray().ID
		}},
		{Cmd: objc.RegisterName("updateTrackingAreas"), Fn: func(self objc.ID, _ objc.SEL) {
			view := appkit.NSViewFromID(self)
			for _, area := range view.TrackingAreas() {
				view.RemoveTrackingArea(area)
			}
			area := appkit.NewTrackingAreaWithRectOptionsOwnerUserInfo(
				view.Bounds(),
				appkit.NSTrackingMouseMoved|appkit.NSTrackingActiveInKeyWindow|appkit.NSTrackingInVisibleRect,
				objectivec.ObjectFromID(self),
				nil,
			)
			view.AddTrackingArea(area)
		}},
	}
	cls, err := objc.RegisterClass(className, objc.GetClass("NSImageView"), nil, nil, methods)
	if err != nil {
		fmt.Fprintf(os.Stderr, "vz-display: register input view: %v\n", err)
		return appkit.NewImageViewWithFrame(frame)
	}
	alloc := objc.Send[objc.ID](objc.ID(cls), objc.Sel("alloc"))
	viewID := objc.Send[objc.ID](alloc, objc.Sel("initWithFrame:"), frame)
	view := appkit.NSImageViewFromID(viewID)
	view.NSView.UpdateTrackingAreas()
	return view
}

func newVZDisplayMenuTarget(server *vzDisplayServer, vmDir string, closed *atomic.Bool, window *appkit.NSWindow) objc.ID {
	className := fmt.Sprintf("CoveVZDisplayMenuTarget_%d", vzDisplayMenuClassCounter.Add(1))
	cls, err := objc.RegisterClass(className, objc.GetClass("NSObject"), nil, nil, []objc.MethodDef{
		{Cmd: objc.RegisterName("pasteVZClipboard:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			if err := server.pasteHostClipboard(); err != nil {
				showSelectorError("Paste into Windows", err)
			}
		}},
		{Cmd: objc.RegisterName("copyVZClipboard:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			if err := server.copyGuestClipboard(); err != nil {
				showSelectorError("Copy Windows Clipboard", err)
			}
		}},
		{Cmd: objc.RegisterName("closeVZDisplay:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			closed.Store(true)
			if window != nil && window.ID != 0 {
				window.Close()
			}
		}},
		{Cmd: objc.RegisterName("saveVZDisplayFrame:"), Fn: func(objc.ID, objc.SEL, objc.ID) {
			data := server.latestPNGBytes()
			if len(data) == 0 {
				fmt.Fprintln(os.Stderr, "vz-display: no frame received yet")
				return
			}
			path := filepath.Join(vmDir, fmt.Sprintf("vz-frame-%s.png", time.Now().UTC().Format("20060102T150405")))
			if err := os.WriteFile(path, data, 0o644); err != nil {
				fmt.Fprintf(os.Stderr, "vz-display: save frame: %v\n", err)
				return
			}
			fmt.Fprintf(os.Stderr, "vz-display: frame saved to %s\n", path)
		}},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "vz-display: register menu target: %v\n", err)
		return 0
	}
	target := objc.Send[objc.ID](objc.ID(cls), objc.Sel("alloc"))
	return objc.Send[objc.ID](target, objc.Sel("init"))
}

func setupVZDisplayMainMenu(target objc.ID) {
	app := getSharedApp()
	mainMenu := appkit.NewMenuWithTitle("")

	appMenu := appkit.NewMenuWithTitle("")
	addMainMenuItem(appMenu, "About cove", "orderFrontStandardAboutPanel:", "", 0)
	addMainMenuSeparator(appMenu)
	addMainMenuItem(appMenu, "Close Viewer", "closeVZDisplay:", "w", target)
	addMainMenuItem(appMenu, "Quit cove", "closeVZDisplay:", "q", target)
	appMenuItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("", 0, "")
	appMenuItem.SetSubmenu(&appMenu)
	mainMenu.AddItem(&appMenuItem)

	vmMenu := appkit.NewMenuWithTitle("VM")
	addMainMenuItem(vmMenu, "Paste Mac Clipboard into Windows", "pasteVZClipboard:", "", target)
	addMainMenuItem(vmMenu, "Copy Windows Clipboard to Mac", "copyVZClipboard:", "", target)
	addMainMenuSeparator(vmMenu)
	addMainMenuItem(vmMenu, "Save Frame", "saveVZDisplayFrame:", "", target)
	addMainMenuSeparator(vmMenu)
	addMainMenuItem(vmMenu, "Close Viewer", "closeVZDisplay:", "w", target)
	vmMenuItem := appkit.NewMenuItemWithTitleActionKeyEquivalent("VM", 0, "")
	vmMenuItem.SetSubmenu(&vmMenu)
	mainMenu.AddItem(&vmMenuItem)

	objc.Send[objc.ID](app.ID, objc.Sel("setMainMenu:"), mainMenu.ID)
}

// referenced to keep foundation import when the file is trimmed during review.
var _ = foundation.NewDataWithBytesLength
