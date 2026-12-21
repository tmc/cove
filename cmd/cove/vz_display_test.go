package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func vzTestFrame(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{1, 2, 3, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test frame: %v", err)
	}
	return buf.Bytes()
}

// TestVZDisplayRoundTrip exercises the guest-facing protocol end to end over
// HTTP: a frame POST is accepted with an empty reply (X-Control-Poll:1), a
// queued command is delivered once via /control, and a second poll drains empty.
func TestVZDisplayRoundTrip(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	ts := httptest.NewServer(server.handler())
	defer ts.Close()
	frame := vzTestFrame(t, 64, 48)

	req, _ := vzTestHTTPRequest(http.MethodPost, ts.URL+"/", bytes.NewReader(frame))
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set("X-Control-Poll", "1")
	req.Header.Set("X-Session", "sess-1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("frame POST: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("frame POST status = %d", resp.StatusCode)
	}
	if len(body) != 0 {
		t.Fatalf("frame reply = %q, want empty (control-poll guest)", body)
	}
	if got := server.frameSize(); got != (image.Point{X: 64, Y: 48}) {
		t.Fatalf("frameSize = %v, want 64x48", got)
	}

	server.enqueue(vzPointerCommand(10, 20, vzPointerLeftDown))
	if cmds := vzGetControl(t, ts.URL, "sess-1"); len(cmds) != 1 || cmds[0] != "pointer:10,20,2" {
		t.Fatalf("control = %v, want [pointer:10,20,2]", cmds)
	}
	if cmds := vzGetControl(t, ts.URL, "sess-1"); len(cmds) != 0 {
		t.Fatalf("second control = %v, want empty", cmds)
	}
}

func vzGetControl(t *testing.T, base, session string) []string {
	t.Helper()
	req, _ := vzTestHTTPRequest(http.MethodGet, base+"/control", nil)
	req.Header.Set("X-Session", session)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("control GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("control status = %d", resp.StatusCode)
	}
	var cmds []string
	if err := json.NewDecoder(resp.Body).Decode(&cmds); err != nil {
		t.Fatalf("decode control: %v", err)
	}
	return cmds
}

func TestVZDisplayRejectsNonPNG(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	if err := server.ingestFrame("s", []byte("not a png at all")); err == nil {
		t.Fatal("ingestFrame accepted non-PNG body")
	}
	if err := server.ingestFrame("s", nil); err == nil {
		t.Fatal("ingestFrame accepted empty body")
	}
}

// TestVZDisplaySessionChangeClearsQueue verifies that a fresh guest session
// (e.g. after a warm restart) discards input queued for the previous session.
func TestVZDisplaySessionChangeClearsQueue(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	frame := vzTestFrame(t, 8, 8)
	if err := server.ingestFrame("old", frame); err != nil {
		t.Fatalf("ingest old: %v", err)
	}
	server.enqueue(vzTextCommand("hello"))
	if err := server.ingestFrame("new", frame); err != nil {
		t.Fatalf("ingest new: %v", err)
	}
	if cmds := server.drainControl("new"); len(cmds) != 0 {
		t.Fatalf("queue not cleared on session change: %v", cmds)
	}
}

func TestVZDisplayControlSessionMismatch(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	if err := server.ingestFrame("live", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	server.enqueue(vzKeyCommand(13))
	if cmds := server.drainControl("stranger"); len(cmds) != 0 {
		t.Fatalf("delivered input to mismatched session: %v", cmds)
	}
	// The correct session still gets it.
	if cmds := server.drainControl("live"); len(cmds) != 1 {
		t.Fatalf("matched session control = %v, want one command", cmds)
	}
}

func TestVZDisplayControlStaleFrame(t *testing.T) {
	now := time.Unix(1_000, 0)
	server := newVZDisplayServer(testVZDisplayToken)
	server.now = func() time.Time { return now }
	if err := server.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	server.enqueue(vzWheelCommand(3))
	now = now.Add(vzDisplayStale + time.Second)
	if cmds := server.drainControl("s"); len(cmds) != 0 {
		t.Fatalf("delivered input for stale frame: %v", cmds)
	}
}

func TestVZDisplayQueueBounded(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	if err := server.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	for i := 0; i < vzDisplayQueueMax*2; i++ {
		server.enqueue(vzKeyCommand(i))
	}
	cmds := server.drainControl("s")
	if len(cmds) == 0 || len(cmds) > vzDisplayQueueMax || cmds[0] != "release" {
		t.Fatalf("overflow queue must be bounded and start with release: %v", cmds)
	}
	if cmds[len(cmds)-1] != vzKeyCommand(vzDisplayQueueMax*2-1) {
		t.Fatalf("newest command not retained: %v", cmds[len(cmds)-1])
	}
}

func TestVZDisplayControlPollGuestGetsInlineReply(t *testing.T) {
	// A guest that does NOT set X-Control-Poll receives one queued command in
	// the frame POST response body.
	server := newVZDisplayServer(testVZDisplayToken)
	ts := httptest.NewServer(server.handler())
	defer ts.Close()
	if err := server.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	server.enqueue(vzTextCommand("hi"))

	req, _ := vzTestHTTPRequest(http.MethodPost, ts.URL+"/", bytes.NewReader(vzTestFrame(t, 8, 8)))
	req.Header.Set("X-Session", "s")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("frame POST: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "text:hi" {
		t.Fatalf("inline reply = %q, want text:hi", body)
	}
}

func TestVZPointerCommandEncoding(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{"move", vzPointerCommand(0, 0, vzPointerMove), "pointer:0,0,1"},
		{"left-down", vzPointerCommand(100, 200, vzPointerLeftDown), "pointer:100,200,2"},
		{"left-up", vzPointerCommand(100, 200, vzPointerLeftUp), "pointer:100,200,4"},
		{"right-down", vzPointerCommand(5, 6, vzPointerRightDown), "pointer:5,6,8"},
		{"right-up", vzPointerCommand(5, 6, vzPointerRightUp), "pointer:5,6,16"},
		{"wheel", vzWheelCommand(-3), "wheel:-3"},
		{"text", vzTextCommand("aB c"), "text:aB c"},
		{"key", vzKeyCommand(13), "key:13"},
	}
	for _, tc := range tests {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestVZMapPoint(t *testing.T) {
	size := image.Point{X: 1920, Y: 1200}
	tests := []struct {
		name           string
		px, py, vw, vh float64
		wantX, wantY   int
	}{
		{"origin", 0, 0, 960, 600, 0, 0},
		{"center", 480, 300, 960, 600, 960, 600},
		{"bottom-right clamps", 960, 600, 960, 600, 1919, 1199},
		{"zero view falls back to size", 0, 0, 0, 0, 0, 0},
	}
	for _, tc := range tests {
		x, y := vzMapPoint(tc.px, tc.py, tc.vw, tc.vh, size)
		if x != tc.wantX || y != tc.wantY {
			t.Errorf("%s: got (%d,%d), want (%d,%d)", tc.name, x, y, tc.wantX, tc.wantY)
		}
	}
}

func TestVZSpecialKey(t *testing.T) {
	tests := []struct {
		code uint16
		vk   int
		ok   bool
	}{
		{0x24, 0x0D, true}, // Return
		{0x33, 0x08, true}, // Backspace
		{0x35, 0x1B, true}, // Escape
		{0x7E, 0x26, true}, // Up
		{0x00, 0, false},   // 'a' -> not special, delivered as text
	}
	for _, tc := range tests {
		vk, ok := vzSpecialKey(tc.code)
		if ok != tc.ok || (ok && vk != tc.vk) {
			t.Errorf("vzSpecialKey(%#x) = (%#x,%v), want (%#x,%v)", tc.code, vk, ok, tc.vk, tc.ok)
		}
	}
}

func TestResolveVZDisplayToken(t *testing.T) {
	// Explicit flag token wins and is validated.
	validTok := "0123456789abcdef0123456789abcdef"
	if tok, err := resolveVZDisplayToken(t.TempDir(), validTok); err != nil || tok != validTok {
		t.Fatalf("flag token = %q, %v; want %s", tok, err, validTok)
	}
	for _, bad := range []string{
		"",
		"abc123",
		strings.Repeat("a", 31),
		strings.Repeat("g", 32),
		"0123456789abcdef/123456789abcdef",
	} {
		if bad != "" {
			if _, err := resolveVZDisplayToken(t.TempDir(), bad); err == nil {
				t.Fatalf("accepted invalid flag token %q", bad)
			}
		}
		if err := validateVZDisplayToken(bad); err == nil {
			t.Fatalf("validateVZDisplayToken(%q) = nil, want error", bad)
		}
	}
	if err := validateVZDisplayToken(strings.ToUpper(validTok)); err != nil {
		t.Fatalf("validateVZDisplayToken(upper) = %v", err)
	}

	// A pre-baked <vmDir>/token is read (matches cove-02's disk).
	dir := t.TempDir()
	baked := "98bbf6e758c8597989b2c508e2dced010d9a6f149623b1c0"
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(baked+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, err := resolveVZDisplayToken(dir, ""); err != nil || tok != baked {
		t.Fatalf("baked token = %q, %v; want %s", tok, err, baked)
	}

	// Absent token is minted and persisted, then reused on the next call.
	fresh := t.TempDir()
	tok, err := resolveVZDisplayToken(fresh, "")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if err := validateVZDisplayToken(tok); err != nil {
		t.Fatalf("minted token invalid: %v", err)
	}
	again, err := resolveVZDisplayToken(fresh, "")
	if err != nil || again != tok {
		t.Fatalf("persisted token not reused: %q vs %q (%v)", again, tok, err)
	}
}

func TestResolveVZDisplayDir(t *testing.T) {
	dir := t.TempDir()
	got, name, err := resolveVZDisplayDir("", dir)
	if err != nil || got != dir || name != filepath.Base(dir) {
		t.Fatalf("vm-dir path = (%q,%q,%v)", got, name, err)
	}
	if _, _, err := resolveVZDisplayDir("", filepath.Join(dir, "nope")); err == nil {
		t.Fatal("accepted missing vm-dir")
	}
	if _, _, err := resolveVZDisplayDir("", ""); err == nil {
		t.Fatal("accepted neither -vm nor -vm-dir")
	}
}

func TestNewVZDisplayTokenUnique(t *testing.T) {
	a, err := newVZDisplayToken()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := newVZDisplayToken()
	if a == b || len(a) != 48 || strings.ContainsAny(a, "/ ") {
		t.Fatalf("weak token: %q vs %q", a, b)
	}
}

func TestVZDisplayManagementEndpoints(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	ts := httptest.NewServer(server.handler())
	defer ts.Close()

	// Initially no frame -> /frame returns 404
	res, err := vzTestGet(ts.URL + "/frame")
	if err != nil || res.StatusCode != http.StatusNotFound {
		t.Fatalf("initial /frame = %v, %v; want 404", res.StatusCode, err)
	}

	// Status before frames
	res, err = vzTestGet(ts.URL + "/status")
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("/status = %v, %v; want 200", res.StatusCode, err)
	}
	var stat map[string]any
	json.NewDecoder(res.Body).Decode(&stat)
	if stat["frames"].(float64) != 0 {
		t.Fatalf("frames = %v, want 0", stat["frames"])
	}

	// Ingest a frame
	img := image.NewRGBA(image.Rect(0, 0, 10, 10))
	var buf bytes.Buffer
	png.Encode(&buf, img)
	req, _ := vzTestHTTPRequest(http.MethodPost, ts.URL+"/", &buf)
	req.Header.Set("X-Session", "sess-1")
	req.Header.Set("X-Control-Poll", "1")
	res, err = http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("post frame: %v, %v", res.StatusCode, err)
	}

	// Frame endpoint returns PNG
	res, err = vzTestGet(ts.URL + "/frame")
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("/frame = %v, %v; want 200", res.StatusCode, err)
	}
	data, _ := io.ReadAll(res.Body)
	if !strings.HasPrefix(string(data), "\x89PNG\r\n\x1a\n") {
		t.Fatalf("/frame not png: %q", data[:min(8, len(data))])
	}

	// Post input via management endpoint
	res, err = vzTestPost(ts.URL+"/input", "text/plain", strings.NewReader("text:hello"))
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("/input = %v, %v; want 200", res.StatusCode, err)
	}

	// Check status has frame and queued input
	res, err = vzTestGet(ts.URL + "/status")
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("/status = %v, %v; want 200", res.StatusCode, err)
	}
	json.NewDecoder(res.Body).Decode(&stat)
	if stat["frames"].(float64) != 1 || stat["queued"].(float64) != 1 || stat["session"] != "sess-1" {
		t.Fatalf("status = %v; want frames:1, queued:1, session:sess-1", stat)
	}

	// Control drains the input for the matching session
	req, _ = vzTestHTTPRequest(http.MethodGet, ts.URL+"/control", nil)
	req.Header.Set("X-Session", "sess-1")
	res, err = http.DefaultClient.Do(req)
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("/control = %v, %v", res.StatusCode, err)
	}
	var cmds []string
	json.NewDecoder(res.Body).Decode(&cmds)
	if len(cmds) != 1 || cmds[0] != "text:hello" {
		t.Fatalf("drained cmds = %v, want [text:hello]", cmds)
	}
}

func TestVZDisplayFallbackAddr(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"gateway default", "192.168.64.1:49191", ":49191"},
		{"gateway ephemeral", "192.168.64.1:0", ":0"},
		{"already all interfaces", ":49191", ""},
		{"explicit zero host", "0.0.0.0:49191", ""},
		{"loopback", "127.0.0.1:8080", ""},
		{"missing port", "192.168.64.1", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := vzDisplayFallbackAddr(tt.in); got != tt.want {
				t.Errorf("vzDisplayFallbackAddr(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestVZDisplayListenBinds(t *testing.T) {
	// A directly bindable address returns a listener without falling back.
	l, err := new(vzDisplayServer).listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("vzDisplayListen: %v", err)
	}
	defer l.Close()
	if l.Addr().Network() != "tcp" {
		t.Errorf("listener network = %q, want tcp", l.Addr().Network())
	}
}

func TestVZDisplayListenPortInUse(t *testing.T) {
	existing, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen existing: %v", err)
	}
	defer existing.Close()

	_, err = new(vzDisplayServer).listen(existing.Addr().String())
	if err == nil {
		t.Fatal("expected error on port collision, got nil")
	}
	if !strings.Contains(err.Error(), "port already in use") || !strings.Contains(err.Error(), "another cove vz-display server") {
		t.Fatalf("unexpected error message on collision: %v", err)
	}
}

func TestVZDisplayAcceptsJPEG(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	img := image.NewRGBA(image.Rect(0, 0, 100, 80))
	img.Set(10, 10, color.RGBA{255, 0, 0, 255})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}

	if err := server.ingestFrame("sess-jpg", buf.Bytes()); err != nil {
		t.Fatalf("ingestFrame JPEG: %v", err)
	}
	if server.frames != 1 {
		t.Fatalf("frames = %d, want 1", server.frames)
	}
	if server.latestFormat != "jpeg" {
		t.Fatalf("format = %q, want jpeg", server.latestFormat)
	}
	if server.size != (image.Point{X: 100, Y: 80}) {
		t.Fatalf("size = %v, want 100x80", server.size)
	}

	pngBytes := server.latestPNGBytes()
	if len(pngBytes) == 0 {
		t.Fatal("latestPNGBytes returned empty")
	}
	decoded, err := png.Decode(bytes.NewReader(pngBytes))
	if err != nil {
		t.Fatalf("decode lazy PNG: %v", err)
	}
	if decoded.Bounds().Size() != (image.Point{X: 100, Y: 80}) {
		t.Fatalf("lazy PNG size = %v, want 100x80", decoded.Bounds().Size())
	}
}

func TestVZDisplayAcceptsDirtyTiles(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	if err := server.ingestFrame("sess-tiles", vzTestFrame(t, 100, 80)); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	buf.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], 100)
	binary.BigEndian.PutUint16(hdr[2:4], 80)
	binary.BigEndian.PutUint16(hdr[4:6], 1)
	buf.Write(hdr[:])

	var rHdr [13]byte
	binary.BigEndian.PutUint16(rHdr[0:2], 10)
	binary.BigEndian.PutUint16(rHdr[2:4], 20)
	binary.BigEndian.PutUint16(rHdr[4:6], 2)
	binary.BigEndian.PutUint16(rHdr[6:8], 2)
	rHdr[8] = 3
	binary.BigEndian.PutUint32(rHdr[9:13], 16)
	buf.Write(rHdr[:])

	tileBytes := []byte{
		0, 0, 255, 255, 0, 0, 255, 255,
		0, 0, 255, 255, 0, 0, 255, 255,
	}
	buf.Write(tileBytes)

	if err := server.ingestFrame("sess-tiles", buf.Bytes()); err != nil {
		t.Fatalf("ingestFrame dirty tiles: %v", err)
	}
	if server.frames != 2 {
		t.Fatalf("frames = %d, want 2", server.frames)
	}
	if server.latestFormat != "tiles" {
		t.Fatalf("format = %q, want tiles", server.latestFormat)
	}
	if server.size != (image.Point{X: 100, Y: 80}) {
		t.Fatalf("size = %v, want 100x80", server.size)
	}

	r, g, b, _ := server.latestImg.At(10, 20).RGBA()
	if r>>8 < 200 || g>>8 > 50 || b>>8 > 50 {
		t.Fatalf("pixel at (10, 20) = RGBA(%d,%d,%d), want red", r>>8, g>>8, b>>8)
	}
}

func TestVZDisplayFPSCalculation(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	baseTime := time.Date(2026, 9, 11, 12, 0, 0, 0, time.UTC)
	currTime := baseTime
	server.now = func() time.Time { return currTime }

	frame := vzTestFrame(t, 16, 16)
	for i := 0; i < 30; i++ {
		currTime = baseTime.Add(time.Duration(i) * 33 * time.Millisecond)
		if err := server.ingestFrame("sess-fps", frame); err != nil {
			t.Fatal(err)
		}
	}

	if server.fps < 25.0 || server.fps > 35.0 {
		t.Fatalf("fps = %f, want ~30.0", server.fps)
	}
}

func TestVZDisplayClipboard(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	server.allowClipboard = true
	var hostMockClipboard string
	server.getHostClipboard = func() (string, error) { return hostMockClipboard, nil }
	server.setHostClipboard = func(s string) error {
		hostMockClipboard = s
		return nil
	}

	handler := server.handler()

	// 1. Initial GET /tok/clipboard should be empty
	req := vzTestRequest(http.MethodGet, "/clipboard", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("initial GET clipboard code = %d", rr.Code)
	}
	if rr.Body.String() != "" {
		t.Fatalf("initial GET clipboard body = %q, want empty", rr.Body.String())
	}

	// 2. Host POST /tok/clipboard updates text and enqueues clip: command
	req = vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("hello-from-host"))
	req.RemoteAddr = "127.0.0.1:12345"
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("host POST clipboard code = %d", rr.Code)
	}
	if hostMockClipboard != "hello-from-host" {
		t.Fatalf("hostMockClipboard = %q, want hello-from-host", hostMockClipboard)
	}
	if q := server.queuedCommands(); len(q) != 1 || !strings.HasPrefix(q[0], "clip:") {
		t.Fatalf("server.queuedCommands() = %v, want [clip:...]", q)
	}

	// 3. Guest GET /tok/clipboard receives text
	req = vzTestRequest(http.MethodGet, "/clipboard", nil)
	req.RemoteAddr = "192.168.64.2:54321"
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("guest GET clipboard code = %d", rr.Code)
	}
	if rr.Body.String() != "hello-from-host" {
		t.Fatalf("guest GET clipboard = %q, want hello-from-host", rr.Body.String())
	}

	// 4. Guest POST /tok/clipboard updates host
	server.allowGuestClipboardHost = true
	req = vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("hello-from-guest"))
	req.RemoteAddr = "192.168.64.2:54321"
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("guest POST clipboard code = %d", rr.Code)
	}
	if hostMockClipboard != "hello-from-guest" {
		t.Fatalf("hostMockClipboard = %q, want hello-from-guest", hostMockClipboard)
	}
}

func TestVZDisplayFilePushPull(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	server.session = "sess-file"
	server.frameTime = time.Now()
	server.now = time.Now

	handler := server.handler()

	// Test 1: Push from host to guest
	payload := bytes.Repeat([]byte("0123456789abcdef"), 65536) // 1MB payload
	hasher := sha256.New()
	hasher.Write(payload)
	expectedSHA := hex.EncodeToString(hasher.Sum(nil))

	pushDone := make(chan struct{})
	var pushCode int
	var pushResp string

	go func() {
		defer close(pushDone)
		req := vzTestRequest(http.MethodPost, "/file/push?path=C:\\Cove\\files\\data.bin", bytes.NewReader(payload))
		req.RemoteAddr = "127.0.0.1:12345"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		pushCode = rr.Code
		pushResp = rr.Body.String()
	}()

	// Wait for command in queue
	var cmd string
	for i := 0; i < 50; i++ {
		cmds := server.drainControl("sess-file")
		if len(cmds) > 0 {
			cmd = cmds[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(cmd, "file:get:") {
		t.Fatalf("expected file:get command, got %q", cmd)
	}
	parts := strings.SplitN(cmd, ":", 4)
	transferID := parts[2]
	guestPath := parts[3]
	if guestPath != "C:\\Cove\\files\\data.bin" {
		t.Fatalf("guestPath = %q, want C:\\Cove\\files\\data.bin", guestPath)
	}

	// Guest downloads the staged file
	reqData := vzTestRequest(http.MethodGet, "/file/data?id="+transferID, nil)
	reqData.RemoteAddr = "192.168.64.2:54321"
	reqData.Header.Set("X-Session", "sess-file")
	rrData := httptest.NewRecorder()
	handler.ServeHTTP(rrData, reqData)
	if rrData.Code != http.StatusOK {
		t.Fatalf("GET file/data code = %d", rrData.Code)
	}
	if rrData.Body.Len() != len(payload) {
		t.Fatalf("downloaded len = %d, want %d", rrData.Body.Len(), len(payload))
	}

	// Guest reports status ok
	reqStatus := vzTestRequest(http.MethodPost, "/file/status?id="+transferID+"&status=ok&sha256="+expectedSHA, nil)
	reqStatus.RemoteAddr = "192.168.64.2:54321"
	reqStatus.Header.Set("X-Session", "sess-file")
	rrStatus := httptest.NewRecorder()
	handler.ServeHTTP(rrStatus, reqStatus)
	if rrStatus.Code != http.StatusOK {
		t.Fatalf("POST file/status code = %d", rrStatus.Code)
	}

	<-pushDone
	if pushCode != http.StatusOK {
		t.Fatalf("pushCode = %d, resp = %s", pushCode, pushResp)
	}
	if !strings.Contains(pushResp, expectedSHA) {
		t.Fatalf("pushResp missing sha: %s", pushResp)
	}

	// Test 2: Pull from guest to host
	pullDone := make(chan struct{})
	var pullCode int
	var pullBody []byte
	var pullHeaderSHA string

	go func() {
		defer close(pullDone)
		req := vzTestRequest(http.MethodGet, "/file/pull?path=C:\\Cove\\files\\guest.bin", nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		pullCode = rr.Code
		pullBody = rr.Body.Bytes()
		pullHeaderSHA = rr.Header().Get("X-File-SHA256")
	}()

	// Wait for file:put command in queue
	cmd = ""
	for i := 0; i < 50; i++ {
		cmds := server.drainControl("sess-file")
		if len(cmds) > 0 {
			cmd = cmds[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(cmd, "file:put:") {
		t.Fatalf("expected file:put command, got %q", cmd)
	}
	parts = strings.SplitN(cmd, ":", 4)
	transferID = parts[2]

	// Guest uploads file to /tok/file/data
	reqUpload := vzTestRequest(http.MethodPost, "/file/data?id="+transferID, bytes.NewReader(payload))
	reqUpload.RemoteAddr = "192.168.64.2:54321"
	reqUpload.Header.Set("X-Session", "sess-file")
	reqUpload.Header.Set("X-File-SHA256", expectedSHA)
	rrUpload := httptest.NewRecorder()
	handler.ServeHTTP(rrUpload, reqUpload)
	if rrUpload.Code != http.StatusOK {
		t.Fatalf("POST file/data upload code = %d", rrUpload.Code)
	}

	<-pullDone
	if pullCode != http.StatusOK {
		t.Fatalf("pullCode = %d", pullCode)
	}
	if len(pullBody) != len(payload) {
		t.Fatalf("pulled body length = %d, want %d", len(pullBody), len(payload))
	}
	if pullHeaderSHA != expectedSHA {
		t.Fatalf("pullHeaderSHA = %q, want %q", pullHeaderSHA, expectedSHA)
	}
}

func TestVZDisplayLoopbackGuarded(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	handler := server.handler()

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/file/push?path=test"},
		{http.MethodGet, "/file/pull?path=test"},
		{http.MethodGet, "/status"},
		{http.MethodGet, "/frame"},
		{http.MethodPost, "/input"},
	}

	for _, ep := range endpoints {
		req := vzTestRequest(ep.method, ep.path, strings.NewReader("test"))
		req.RemoteAddr = "192.168.64.2:54321" // untrusted guest NAT IP
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("%s %s from untrusted IP got code %d, want 403 Forbidden", ep.method, ep.path, rr.Code)
		}
	}
}

func TestVZDisplayKeyframeOnAttach(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	handler := server.handler()

	// 1. Initial dirty rect frame to a fresh server without keyframe
	var buf bytes.Buffer
	buf.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], 100)
	binary.BigEndian.PutUint16(hdr[2:4], 80)
	binary.BigEndian.PutUint16(hdr[4:6], 1)
	buf.Write(hdr[:])

	var rHdr [13]byte
	binary.BigEndian.PutUint16(rHdr[0:2], 10)
	binary.BigEndian.PutUint16(rHdr[2:4], 20)
	binary.BigEndian.PutUint16(rHdr[4:6], 2)
	binary.BigEndian.PutUint16(rHdr[6:8], 2)
	rHdr[8] = 3 // format 3 = raw BGRA
	binary.BigEndian.PutUint32(rHdr[9:13], 16)
	buf.Write(rHdr[:])
	tileBytes := []byte{
		0, 0, 255, 255, 0, 0, 255, 255,
		0, 0, 255, 255, 0, 0, 255, 255,
	}
	buf.Write(tileBytes)

	req := vzTestRequest(http.MethodPost, "/", bytes.NewReader(buf.Bytes()))
	req.RemoteAddr = "192.168.64.2:54321"
	req.Header.Set("Content-Type", "application/x-cove-rect")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Server should request keyframe because no full frame has been received yet
	if rr.Header().Get("X-Need-Keyframe") != "1" {
		t.Fatalf("expected X-Need-Keyframe: 1, got %q", rr.Header().Get("X-Need-Keyframe"))
	}

	// 2. Ingest full-frame JPEG (wallpaper/background)
	img := image.NewRGBA(image.Rect(0, 0, 100, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.RGBA{50, 100, 150, 255}) // wallpaper blue
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	req = vzTestRequest(http.MethodPost, "/", bytes.NewReader(jpgBuf.Bytes()))
	req.RemoteAddr = "192.168.64.2:54321"
	req.Header.Set("Content-Type", "image/jpeg")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Now keyframe was received, so X-Need-Keyframe should NOT be set
	if rr.Header().Get("X-Need-Keyframe") == "1" {
		t.Fatalf("expected X-Need-Keyframe cleared after full JPEG, got %q", rr.Header().Get("X-Need-Keyframe"))
	}

	// 3. Send dirty tile at (10, 20)
	req = vzTestRequest(http.MethodPost, "/", bytes.NewReader(buf.Bytes()))
	req.RemoteAddr = "192.168.64.2:54321"
	req.Header.Set("Content-Type", "application/x-cove-rect")
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// 4. Verify that untouched region (e.g. at 50, 50) is wallpaper blue, NOT transparent black!
	r, g, b, a := server.latestImg.At(50, 50).RGBA()
	if a == 0 || (r == 0 && g == 0 && b == 0) {
		t.Fatalf("untouched region (50, 50) is black/transparent RGBA(%d,%d,%d,%d), want wallpaper", r>>8, g>>8, b>>8, a>>8)
	}
}

func TestVZDisplayIngestDirtyRectsValidation(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	handler := server.handler()

	// Seed with an initial full JPEG so server has an initial valid canvas
	img := image.NewRGBA(image.Rect(0, 0, 100, 80))
	for y := 0; y < 80; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.RGBA{10, 20, 30, 255})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatal(err)
	}
	req := vzTestRequest(http.MethodPost, "/", bytes.NewReader(jpgBuf.Bytes()))
	req.RemoteAddr = "192.168.64.2:54321"
	req.Header.Set("Content-Type", "image/jpeg")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("seed jpeg code = %d", rr.Code)
	}
	initialFrames := server.frames
	initR, initG, initB, _ := server.latestImg.At(0, 0).RGBA()

	// Helper to build COVERECT packet
	buildPacket := func(w, h uint16, rects []struct {
		rx, ry, rw, rh uint16
		format         byte
		data           []byte
	}) []byte {
		var buf bytes.Buffer
		buf.WriteString("COVERECT")
		var hdr [6]byte
		binary.BigEndian.PutUint16(hdr[0:2], w)
		binary.BigEndian.PutUint16(hdr[2:4], h)
		binary.BigEndian.PutUint16(hdr[4:6], uint16(len(rects)))
		buf.Write(hdr[:])

		for _, r := range rects {
			var rHdr [13]byte
			binary.BigEndian.PutUint16(rHdr[0:2], r.rx)
			binary.BigEndian.PutUint16(rHdr[2:4], r.ry)
			binary.BigEndian.PutUint16(rHdr[4:6], r.rw)
			binary.BigEndian.PutUint16(rHdr[6:8], r.rh)
			rHdr[8] = r.format
			binary.BigEndian.PutUint32(rHdr[9:13], uint32(len(r.data)))
			buf.Write(rHdr[:])
			buf.Write(r.data)
		}
		return buf.Bytes()
	}

	tests := []struct {
		name    string
		payload []byte
	}{
		{
			name: "truncated header",
			payload: func() []byte {
				pkt := buildPacket(100, 80, nil)
				return pkt[:10] // too short for 14-byte header
			}(),
		},
		{
			name: "truncated rect data",
			payload: func() []byte {
				pkt := buildPacket(100, 80, []struct {
					rx, ry, rw, rh uint16
					format         byte
					data           []byte
				}{
					{0, 0, 10, 10, 3, make([]byte, 400)}, // 10*10*4 = 400 bytes
				})
				return pkt[:len(pkt)-50] // truncate rect data
			}(),
		},
		{
			name: "out of bounds rect",
			payload: buildPacket(100, 80, []struct {
				rx, ry, rw, rh uint16
				format         byte
				data           []byte
			}{
				{95, 0, 10, 10, 3, make([]byte, 400)}, // rx+rw = 105 > 100
			}),
		},
		{
			name: "raw tile length mismatch",
			payload: buildPacket(100, 80, []struct {
				rx, ry, rw, rh uint16
				format         byte
				data           []byte
			}{
				{0, 0, 10, 10, 3, make([]byte, 200)}, // want 400, got 200
			}),
		},
		{
			name: "unknown tile format",
			payload: buildPacket(100, 80, []struct {
				rx, ry, rw, rh uint16
				format         byte
				data           []byte
			}{
				{0, 0, 10, 10, 99, make([]byte, 400)},
			}),
		},
		{
			name: "corrupt jpeg tile",
			payload: buildPacket(100, 80, []struct {
				rx, ry, rw, rh uint16
				format         byte
				data           []byte
			}{
				{0, 0, 10, 10, 1, []byte("not-a-jpeg-stream")},
			}),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := vzTestRequest(http.MethodPost, "/", bytes.NewReader(tc.payload))
			req.RemoteAddr = "192.168.64.2:54321"
			req.Header.Set("Content-Type", "application/x-cove-rect")
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code == http.StatusOK {
				t.Fatalf("expected failure for %s, got 200 OK", tc.name)
			}
			if server.frames != initialFrames {
				t.Fatalf("frames incremented on error for %s: got %d, want %d", tc.name, server.frames, initialFrames)
			}

			// Verify canvas untouched
			r, g, b, _ := server.latestImg.At(0, 0).RGBA()
			if r != initR || g != initG || b != initB {
				t.Fatalf("canvas mutated on error for %s: got (%d,%d,%d), want (%d,%d,%d)", tc.name, r, g, b, initR, initG, initB)
			}
		})
	}
}

func TestVZDisplayFileStatusEmptySHARejected(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	handler := server.handler()

	t1 := &vzFileTransfer{
		id:        "t1",
		mode:      "push",
		guestPath: "C:\\test\\file.bin",
		sha256:    "abcdef1234567890",
		done:      make(chan error, 1),
	}
	server.transfersMu.Lock()
	server.transfers["t1"] = t1
	server.transfersMu.Unlock()

	// 1. Status=ok with empty sha256 must be rejected with 400 Bad Request
	req := vzTestRequest(http.MethodPost, "/file/status?id=t1&status=ok", nil)
	req.RemoteAddr = "192.168.64.2:54321"
	req.Header.Set("X-Session", "s1")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("empty sha256 code = %d, want 400 Bad Request", rr.Code)
	}
	select {
	case err := <-t1.done:
		if err == nil {
			t.Fatal("expected error on empty sha256, got nil")
		}
	default:
		t.Fatal("expected t.done to have error")
	}

	// 2. Duplicate status call must not hang or deadlock
	reqDup := vzTestRequest(http.MethodPost, "/file/status?id=t1&status=ok", nil)
	reqDup.RemoteAddr = "192.168.64.2:54321"
	reqDup.Header.Set("X-Session", "s1")
	rrDup := httptest.NewRecorder()
	handler.ServeHTTP(rrDup, reqDup)
	if rrDup.Code != http.StatusBadRequest {
		t.Fatalf("duplicate empty sha256 code = %d, want 400", rrDup.Code)
	}

	// 3. Status=ok with matching sha256 succeeds
	t2 := &vzFileTransfer{
		id:        "t2",
		mode:      "push",
		guestPath: "C:\\test\\file2.bin",
		sha256:    "correcthash123",
		done:      make(chan error, 1),
	}
	server.transfersMu.Lock()
	server.transfers["t2"] = t2
	server.transfersMu.Unlock()

	reqOK := vzTestRequest(http.MethodPost, "/file/status?id=t2&status=ok&sha256=correcthash123", nil)
	reqOK.RemoteAddr = "192.168.64.2:54321"
	reqOK.Header.Set("X-Session", "s1")
	rrOK := httptest.NewRecorder()
	handler.ServeHTTP(rrOK, reqOK)
	if rrOK.Code != http.StatusOK {
		t.Fatalf("matching sha256 code = %d, want 200 OK", rrOK.Code)
	}
	select {
	case err := <-t2.done:
		if err != nil {
			t.Fatalf("expected nil error on matching sha256, got %v", err)
		}
	default:
		t.Fatal("expected t2.done to receive nil")
	}
}

func TestVZDisplayClipboardSecurity(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	server.allowClipboard = true
	now := time.Unix(1000, 0)
	server.now = func() time.Time { return now }
	var copied []string
	server.setHostClipboard = func(text string) error {
		copied = append(copied, text)
		return nil
	}
	var getHostCalled bool
	server.getHostClipboard = func() (string, error) {
		getHostCalled = true
		return "secret-host-data", nil
	}
	handler := server.handler()

	// 1. Guest request over NAT (non-loopback) must NOT invoke getHostClipboard (pbpaste)
	reqGuest := vzTestRequest(http.MethodGet, "/clipboard", nil)
	reqGuest.RemoteAddr = "192.168.64.2:54321"
	rrGuest := httptest.NewRecorder()
	handler.ServeHTTP(rrGuest, reqGuest)
	if rrGuest.Code != http.StatusOK {
		t.Fatalf("guest GET clipboard code = %d", rrGuest.Code)
	}
	if getHostCalled {
		t.Fatal("guest GET clipboard invoked getHostClipboard (leaking host secrets!)")
	}
	if rrGuest.Body.String() == "secret-host-data" {
		t.Fatal("guest GET clipboard returned secret-host-data")
	}

	// 2. Loopback request (127.0.0.1) can invoke getHostClipboard
	reqHost := vzTestRequest(http.MethodGet, "/clipboard", nil)
	reqHost.RemoteAddr = "127.0.0.1:12345"
	rrHost := httptest.NewRecorder()
	handler.ServeHTTP(rrHost, reqHost)
	if !getHostCalled {
		t.Fatal("host loopback GET clipboard did not invoke getHostClipboard")
	}
	if rrHost.Body.String() != "secret-host-data" {
		t.Fatalf("host loopback GET clipboard = %q, want secret-host-data", rrHost.Body.String())
	}

	// 3. POST /clipboard with body > 10 MiB returns 413 Payload Too Large
	reqLarge := vzTestRequest(http.MethodPost, "/clipboard", io.LimitReader(bytes.NewReader(make([]byte, 11<<20)), 11<<20))
	reqLarge.RemoteAddr = "127.0.0.1:12345"
	reqLarge.ContentLength = 11 << 20
	rrLarge := httptest.NewRecorder()
	handler.ServeHTTP(rrLarge, reqLarge)
	if rrLarge.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large clipboard body code = %d, want 413", rrLarge.Code)
	}

	// 4. Guest POST rate limit (opted-in)
	server.allowGuestClipboardHost = true
	reqPostGuest1 := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("clip1"))
	reqPostGuest1.RemoteAddr = "192.168.64.2:54321"
	rrPostGuest1 := httptest.NewRecorder()
	handler.ServeHTTP(rrPostGuest1, reqPostGuest1)
	if rrPostGuest1.Code != http.StatusOK {
		t.Fatalf("guest post 1 code = %d", rrPostGuest1.Code)
	}

	reqPostGuest2 := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("clip2"))
	reqPostGuest2.RemoteAddr = "192.168.64.2:54321"
	rrPostGuest2 := httptest.NewRecorder()
	handler.ServeHTTP(rrPostGuest2, reqPostGuest2)
	if rrPostGuest2.Code != http.StatusTooManyRequests {
		t.Fatalf("rapid guest post 2 code = %d, want 429 Too Many Requests", rrPostGuest2.Code)
	}

	if len(copied) != 1 || copied[0] != "clip1" {
		t.Fatalf("copied clipboard = %q, want [clip1]", copied)
	}

	now = now.Add(time.Second)
	reqPostGuest3 := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("clip3"))
	reqPostGuest3.RemoteAddr = "192.168.64.2:54321"
	rrPostGuest3 := httptest.NewRecorder()
	handler.ServeHTTP(rrPostGuest3, reqPostGuest3)
	if rrPostGuest3.Code != http.StatusOK {
		t.Fatalf("guest post after interval code = %d, want 200", rrPostGuest3.Code)
	}
	if len(copied) != 2 || copied[1] != "clip3" {
		t.Fatalf("copied clipboard after interval = %q, want [clip1 clip3]", copied)
	}
}

func TestVZDisplayFilePullExportDirConstraint(t *testing.T) {
	tmpDir := t.TempDir()
	exportDir := filepath.Join(tmpDir, "export")
	if err := os.MkdirAll(exportDir, 0o755); err != nil {
		t.Fatal(err)
	}

	server := newVZDisplayServer(testVZDisplayToken)
	server.exportDir = exportDir
	handler := server.handler()

	// 1. dest outside exportDir is rejected with 403 Forbidden
	reqOutAbs := vzTestRequest(http.MethodGet, "/file/pull?path=C:\\Cove\\files\\foo.txt&dest="+url.QueryEscape(filepath.Join(tmpDir, "evil.txt")), nil)
	reqOutAbs.RemoteAddr = "127.0.0.1:12345"
	rrOutAbs := httptest.NewRecorder()
	handler.ServeHTTP(rrOutAbs, reqOutAbs)
	if rrOutAbs.Code != http.StatusForbidden {
		t.Fatalf("pull with dest outside exportDir got code %d, want 403 Forbidden", rrOutAbs.Code)
	}

	// 2. dest with directory traversal is rejected with 403 Forbidden
	reqOutRel := vzTestRequest(http.MethodGet, "/file/pull?path=C:\\Cove\\files\\foo.txt&dest=../evil.txt", nil)
	reqOutRel.RemoteAddr = "127.0.0.1:12345"
	rrOutRel := httptest.NewRecorder()
	handler.ServeHTTP(rrOutRel, reqOutRel)
	if rrOutRel.Code != http.StatusForbidden {
		t.Fatalf("pull with traversal dest got code %d, want 403 Forbidden", rrOutRel.Code)
	}

	// 3. dest targeting the export directory itself is rejected with 403 Forbidden
	reqDirSelf := vzTestRequest(http.MethodGet, "/file/pull?path=C:\\Cove\\files\\foo.txt&dest=.", nil)
	reqDirSelf.RemoteAddr = "127.0.0.1:12345"
	rrDirSelf := httptest.NewRecorder()
	handler.ServeHTTP(rrDirSelf, reqDirSelf)
	if rrDirSelf.Code != http.StatusForbidden {
		t.Fatalf("pull with dest='.' got code %d, want 403 Forbidden", rrDirSelf.Code)
	}

	// 4. Valid relative dest inside exportDir is accepted and installed
	server.session = "sess-pull"
	server.frameTime = time.Now()
	pullDone := make(chan struct{})
	var pullCode int
	go func() {
		defer close(pullDone)
		reqValid := vzTestRequest(http.MethodGet, "/file/pull?path=C:\\Cove\\files\\safe.txt&dest=subdir/safe.txt", nil)
		reqValid.RemoteAddr = "127.0.0.1:12345"
		rrValid := httptest.NewRecorder()
		handler.ServeHTTP(rrValid, reqValid)
		pullCode = rrValid.Code
	}()

	var cmd string
	for i := 0; i < 50; i++ {
		cmds := server.drainControl("sess-pull")
		if len(cmds) > 0 {
			cmd = cmds[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(cmd, "file:put:") {
		t.Fatalf("expected file:put command, got %q", cmd)
	}
	parts := strings.SplitN(cmd, ":", 4)
	transferID := parts[2]

	data := []byte("safe export content")
	sum := sha256.Sum256(data)
	sumHex := hex.EncodeToString(sum[:])

	reqData := vzTestRequest(http.MethodPost, "/file/data?id="+transferID, bytes.NewReader(data))
	reqData.RemoteAddr = "192.168.64.2:54321"
	reqData.Header.Set("X-Session", "sess-pull")
	reqData.Header.Set("X-File-SHA256", sumHex)
	rrData := httptest.NewRecorder()
	handler.ServeHTTP(rrData, reqData)
	if rrData.Code != http.StatusOK {
		t.Fatalf("upload code = %d", rrData.Code)
	}

	<-pullDone
	if pullCode != http.StatusOK {
		t.Fatalf("pullCode = %d, want 200", pullCode)
	}

	installedPath := filepath.Join(exportDir, "subdir", "safe.txt")
	gotData, err := os.ReadFile(installedPath)
	if err != nil {
		t.Fatalf("read installed export file: %v", err)
	}
	if !bytes.Equal(gotData, data) {
		t.Fatalf("installed content mismatch: got %q, want %q", gotData, data)
	}
}

func TestVZDisplayFilePushGuestRootConstraint(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	server.guestRoot = `C:\Cove`
	handler := server.handler()

	badPaths := []string{
		`C:\Windows\System32\cmd.exe`,
		`C:\Covert\hack.dll`,
		`C:\Cove\..\Windows\System32\malware.exe`,
		`D:\Cove\data.bin`,
		`\\server\share\file.txt`,
	}

	for _, p := range badPaths {
		req := vzTestRequest(http.MethodPost, "/file/push?path="+url.QueryEscape(p), strings.NewReader("bad"))
		req.RemoteAddr = "127.0.0.1:12345"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("push to path %q outside guestRoot got code %d, want 403 Forbidden", p, rr.Code)
		}
	}

	// Valid path inside C:\Cove begins transfer
	server.session = "sess-push-ok"
	server.frameTime = time.Now()
	goodPayload := []byte("good")
	goodSum := sha256.Sum256(goodPayload)
	goodHex := hex.EncodeToString(goodSum[:])

	pushDone := make(chan struct{})
	var pushCode int
	go func() {
		defer close(pushDone)
		reqGood := vzTestRequest(http.MethodPost, "/file/push?path="+url.QueryEscape(`C:\Cove\files\allowed.txt`), bytes.NewReader(goodPayload))
		reqGood.RemoteAddr = "127.0.0.1:12345"
		rrGood := httptest.NewRecorder()
		handler.ServeHTTP(rrGood, reqGood)
		pushCode = rrGood.Code
	}()

	var cmd string
	for i := 0; i < 50; i++ {
		cmds := server.drainControl("sess-push-ok")
		if len(cmds) > 0 {
			cmd = cmds[0]
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(cmd, "file:get:") {
		t.Fatalf("expected file:get command for allowed path, got %q", cmd)
	}
	parts := strings.SplitN(cmd, ":", 4)
	transferID := parts[2]
	reqStatus := vzTestRequest(http.MethodPost, "/file/status?id="+transferID+"&status=ok&sha256="+goodHex, nil)
	reqStatus.RemoteAddr = "192.168.64.2:54321"
	reqStatus.Header.Set("X-Session", "sess-push-ok")
	rrStatus := httptest.NewRecorder()
	handler.ServeHTTP(rrStatus, reqStatus)
	<-pushDone
	if pushCode != http.StatusOK {
		t.Fatalf("pushCode = %d, want 200", pushCode)
	}
}

func TestVZDisplayGuestClipboardGateOptIn(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	handler := server.handler()

	// 1. By default, all clipboard sharing is disabled.
	if server.allowClipboard || server.allowGuestClipboardHost {
		t.Fatal("expected allowClipboard and allowGuestClipboardHost to be false by default")
	}

	// 2. Both GET and POST /clipboard return 403 when disabled.
	reqGetDisabled := vzTestRequest(http.MethodGet, "/clipboard", nil)
	reqGetDisabled.RemoteAddr = "192.168.64.2:54321"
	rrGetDisabled := httptest.NewRecorder()
	handler.ServeHTTP(rrGetDisabled, reqGetDisabled)
	if rrGetDisabled.Code != http.StatusForbidden {
		t.Fatalf("guest GET clipboard when disabled got code %d, want 403", rrGetDisabled.Code)
	}

	reqHostDisabled := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("host clip"))
	reqHostDisabled.RemoteAddr = "127.0.0.1:12345"
	rrHostDisabled := httptest.NewRecorder()
	handler.ServeHTTP(rrHostDisabled, reqHostDisabled)
	if rrHostDisabled.Code != http.StatusForbidden {
		t.Fatalf("host POST clipboard when disabled got code %d, want 403", rrHostDisabled.Code)
	}

	// 3. Opting into -clipboard allows host loopback POST while keeping guest->host blocked.
	server.allowClipboard = true
	reqGuest := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("guest clip"))
	reqGuest.RemoteAddr = "192.168.64.2:54321"
	rrGuest := httptest.NewRecorder()
	handler.ServeHTTP(rrGuest, reqGuest)
	if rrGuest.Code != http.StatusForbidden {
		t.Fatalf("guest POST clipboard when guest->host disabled got code %d, want 403", rrGuest.Code)
	}

	reqHost := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("host clip"))
	reqHost.RemoteAddr = "127.0.0.1:12345"
	rrHost := httptest.NewRecorder()
	handler.ServeHTTP(rrHost, reqHost)
	if rrHost.Code != http.StatusOK {
		t.Fatalf("host POST clipboard got code %d, want 200", rrHost.Code)
	}

	// 4. Opt in via allowGuestClipboardHost = true allows guest POST.
	server.allowGuestClipboardHost = true
	reqGuestOptIn := vzTestRequest(http.MethodPost, "/clipboard", strings.NewReader("guest clip opt in"))
	reqGuestOptIn.RemoteAddr = "192.168.64.2:54321"
	rrGuestOptIn := httptest.NewRecorder()
	handler.ServeHTTP(rrGuestOptIn, reqGuestOptIn)
	if rrGuestOptIn.Code != http.StatusOK {
		t.Fatalf("guest POST clipboard when enabled got code %d, want 200", rrGuestOptIn.Code)
	}
}

func TestVZDisplayClipboardGetCapped(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	server.allowClipboard = true
	oversized := make([]byte, vzMaxClipboard+4096)
	for i := range oversized {
		oversized[i] = 'A'
	}
	server.clipboardText = string(oversized)
	handler := server.handler()

	req := vzTestRequest(http.MethodGet, "/clipboard", nil)
	req.RemoteAddr = "192.168.64.2:54321"
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("GET /clipboard got code %d, want 200", rr.Code)
	}
	if rr.Body.Len() != vzMaxClipboard {
		t.Fatalf("GET /clipboard returned body len %d, want capped at %d", rr.Body.Len(), vzMaxClipboard)
	}
}

func TestVZDisplayControlWaitAdaptive(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	server.session = "sess-wait"
	server.needKeyframe.Store(false)
	handler := server.handler()

	// 1. Without X-Control-Wait, empty queue returns immediately (< 20ms)
	t0 := time.Now()
	reqNoWait := vzTestRequest(http.MethodGet, "/control", nil)
	reqNoWait.RemoteAddr = "192.168.64.2:54321"
	reqNoWait.Header.Set("X-Session", "sess-wait")
	rrNoWait := httptest.NewRecorder()
	handler.ServeHTTP(rrNoWait, reqNoWait)
	elapsedNoWait := time.Since(t0)
	if rrNoWait.Code != http.StatusOK {
		t.Fatalf("no wait code = %d", rrNoWait.Code)
	}
	if elapsedNoWait > 20*time.Millisecond {
		t.Fatalf("no wait request took %v, want immediate", elapsedNoWait)
	}

	// 2. With X-Control-Wait: 1, waits on empty queue and unblocks as soon as enqueue occurs
	done := make(chan struct{})
	var elapsedWait time.Duration
	var respBody string
	go func() {
		defer close(done)
		reqWait := vzTestRequest(http.MethodGet, "/control", nil)
		reqWait.RemoteAddr = "192.168.64.2:54321"
		reqWait.Header.Set("X-Session", "sess-wait")
		reqWait.Header.Set("X-Control-Wait", "1")
		rrWait := httptest.NewRecorder()
		tWait0 := time.Now()
		handler.ServeHTTP(rrWait, reqWait)
		elapsedWait = time.Since(tWait0)
		respBody = rrWait.Body.String()
	}()

	// Enqueue after 10ms
	time.Sleep(10 * time.Millisecond)
	server.enqueue("pointer:100,200,1")

	select {
	case <-done:
		if !strings.Contains(respBody, "pointer:100,200,1") {
			t.Fatalf("expected command in body, got %q", respBody)
		}
		if elapsedWait < 8*time.Millisecond || elapsedWait > 45*time.Millisecond {
			t.Fatalf("adaptive wait unblocked in %v, expected ~10-25ms", elapsedWait)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("adaptive wait timed out without unblocking")
	}
}

func TestVZDisplayHelp(t *testing.T) {
	for _, flagArg := range []string{"-h", "--help"} {
		t.Run(flagArg, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			env := commandEnv{Stdout: &stdout, Stderr: &stderr}
			if code := runVZDisplayCommand(env, "vz-display", []string{flagArg}); code != 0 {
				t.Fatalf("runVZDisplayCommand(%s) = %d, want 0", flagArg, code)
			}
			if stderr.Len() != 0 {
				t.Fatalf("stderr = %q, want empty", stderr.String())
			}
			if !strings.Contains(stdout.String(), "Usage: cove vz-display") {
				t.Fatalf("stdout = %q, want usage header", stdout.String())
			}
		})
	}
	t.Run("bad flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		env := commandEnv{Stdout: &stdout, Stderr: &stderr}
		if code := runVZDisplayCommand(env, "vz-display", []string{"-bogus"}); code != 2 {
			t.Fatalf("runVZDisplayCommand(-bogus) = %d, want 2", code)
		}
		if stdout.Len() != 0 {
			t.Fatalf("stdout = %q, want empty", stdout.String())
		}
		if !strings.Contains(stderr.String(), "Usage: cove vz-display") {
			t.Fatalf("stderr = %q, want usage header", stderr.String())
		}
	})
	t.Run("help topic", func(t *testing.T) {
		out := captureStdout(t, func() error {
			handled, code := handleEarlyCLI([]string{"help", "vz-display"})
			if !handled || code != 0 {
				t.Fatalf("handleEarlyCLI(help vz-display) = %v, %d", handled, code)
			}
			return nil
		})
		if !strings.Contains(out, "Usage: cove vz-display") {
			t.Fatalf("help vz-display output = %q, want usage header", out)
		}
	})
}

func TestVZDisplayPeerPolicy(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	handler := server.handler()

	for _, tt := range []struct {
		name string
		addr string
		want bool
	}{
		{"ipv4 loopback", "127.0.0.1:1234", true},
		{"ipv6 loopback", "[::1]:1234", true},
		{"mapped loopback", "[::ffff:127.0.0.1]:1234", true},
		{"vz gateway", "192.168.64.1:1234", true},
		{"vz guest", "192.168.64.2:1234", true},
		{"vz subnet end", "192.168.64.254:1234", true},
		{"mapped vz guest", "[::ffff:192.168.64.2]:1234", true},
		{"adjacent subnet", "192.168.65.1:1234", false},
		{"link local", "[fe80::1]:1234", false},
		{"lan peer", "192.168.1.50:1234", false},
		{"rfc1918 other", "10.0.0.5:1234", false},
		{"public ip", "8.8.8.8:1234", false},
		{"test-net", "192.0.2.1:1234", false},
		{"empty", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := vzTestRequest(http.MethodGet, "/control", nil)
			req.RemoteAddr = tt.addr
			req.Header.Set("X-Session", "s")
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			got := rr.Code != http.StatusForbidden
			if got != tt.want {
				t.Fatalf("peer %q allowed=%v (status=%d), want %v", tt.addr, got, rr.Code, tt.want)
			}
		})
	}
}

type fakeVZConn struct {
	net.Conn
	remote net.Addr
	closed bool
}

func (c *fakeVZConn) RemoteAddr() net.Addr { return c.remote }
func (c *fakeVZConn) Close() error         { c.closed = true; return nil }

type fakeVZListener struct {
	addr  net.Addr
	conns []*fakeVZConn
	idx   int
}

func (l *fakeVZListener) Accept() (net.Conn, error) {
	if l.idx >= len(l.conns) {
		return nil, net.ErrClosed
	}
	c := l.conns[l.idx]
	l.idx++
	return c, nil
}
func (l *fakeVZListener) Close() error   { return nil }
func (l *fakeVZListener) Addr() net.Addr { return l.addr }

func TestVZDisplayListenStartupOrdering(t *testing.T) {
	t.Run("vm before viewer binds gateway directly", func(t *testing.T) {
		var attempts []string
		fake := &fakeVZListener{addr: &net.TCPAddr{IP: net.ParseIP("192.168.64.1"), Port: 49191}}
		l, err := vzDisplayListenWith("192.168.64.1:49191", func(_, addr string) (net.Listener, error) {
			attempts = append(attempts, addr)
			return fake, nil
		}, 3, 0, vzAllowedPeerIP)
		if err != nil {
			t.Fatalf("vzDisplayListenWith: %v", err)
		}
		defer l.Close()
		if len(attempts) != 1 || attempts[0] != "192.168.64.1:49191" {
			t.Fatalf("attempts = %v, want [192.168.64.1:49191]", attempts)
		}
	})

	t.Run("vm starts during bounded retry", func(t *testing.T) {
		var attempts []string
		fake := &fakeVZListener{addr: &net.TCPAddr{IP: net.ParseIP("192.168.64.1"), Port: 49191}}
		l, err := vzDisplayListenWith("192.168.64.1:49191", func(_, addr string) (net.Listener, error) {
			attempts = append(attempts, addr)
			if len(attempts) < 3 {
				return nil, syscall.EADDRNOTAVAIL
			}
			return fake, nil
		}, 3, 0, vzAllowedPeerIP)
		if err != nil {
			t.Fatalf("vzDisplayListenWith: %v", err)
		}
		defer l.Close()
		if len(attempts) != 3 || attempts[2] != "192.168.64.1:49191" {
			t.Fatalf("attempts = %v, want 3 gateway attempts", attempts)
		}
	})

	t.Run("viewer before vm uses peer-filtered fallback", func(t *testing.T) {
		var attempts []string
		badConn := &fakeVZConn{remote: &net.TCPAddr{IP: net.ParseIP("192.168.1.50"), Port: 5555}}
		goodConn := &fakeVZConn{remote: &net.TCPAddr{IP: net.ParseIP("192.168.64.2"), Port: 5556}}
		fake := &fakeVZListener{
			addr:  &net.TCPAddr{Port: 49191},
			conns: []*fakeVZConn{badConn, goodConn},
		}
		l, err := vzDisplayListenWith("192.168.64.1:49191", func(network, addr string) (net.Listener, error) {
			attempts = append(attempts, addr)
			if addr == "192.168.64.1:49191" {
				return nil, syscall.EADDRNOTAVAIL
			}
			if network != "tcp4" {
				t.Errorf("gateway fallback network = %q, want tcp4", network)
			}
			return fake, nil
		}, 2, 0, func(ip netip.Addr) bool {
			return ip.IsLoopback() || vzDefaultNATPrefix.Contains(ip)
		})
		if err != nil {
			t.Fatalf("vzDisplayListenWith: %v", err)
		}
		defer l.Close()
		if len(attempts) != 4 || attempts[3] != ":49191" {
			t.Fatalf("attempts = %v, want 3 gateway attempts + :49191 fallback", attempts)
		}
		got, err := l.Accept()
		if err != nil {
			t.Fatalf("Accept: %v", err)
		}
		if got != goodConn {
			t.Fatalf("accepted conn = %v, want goodConn", got.RemoteAddr())
		}
		if !badConn.closed {
			t.Fatal("disallowed peer connection was not closed")
		}
	})

	t.Run("fallback failure returns actionable error", func(t *testing.T) {
		_, err := vzDisplayListenWith("192.168.64.1:49191", func(_, addr string) (net.Listener, error) {
			if addr == "192.168.64.1:49191" {
				return nil, syscall.EADDRNOTAVAIL
			}
			return nil, syscall.EACCES
		}, 1, 0, vzAllowedPeerIP)
		if err == nil {
			t.Fatal("expected error")
		}
		if !strings.Contains(err.Error(), "192.168.64.1:49191") || !strings.Contains(err.Error(), "-listen") {
			t.Fatalf("error not actionable: %v", err)
		}
	})
}

func TestVZDisplayHTTPServerTimeouts(t *testing.T) {
	srv := newVZDisplayHTTPServer(newVZDisplayServer(testVZDisplayToken).handler())
	if srv.ReadHeaderTimeout <= 0 {
		t.Fatalf("ReadHeaderTimeout = %v, want > 0", srv.ReadHeaderTimeout)
	}
	if srv.IdleTimeout <= 0 {
		t.Fatalf("IdleTimeout = %v, want > 0", srv.IdleTimeout)
	}
	if srv.WriteTimeout != 0 {
		t.Fatalf("WriteTimeout = %v, want 0 (no blanket write timeout)", srv.WriteTimeout)
	}
}

func TestVZDisplayTransferOwnershipAndSingleUpload(t *testing.T) {
	t.Run("at most one accepted upload per pull transfer", func(t *testing.T) {
		server := newVZDisplayServer(testVZDisplayToken)
		defer server.close()
		stagingDir := t.TempDir()
		server.stagingDir = stagingDir
		server.session = "sess-own"
		server.frameTime = time.Now()
		handler := server.handler()

		pullDone := make(chan int, 1)
		go func() {
			req := vzTestRequest(http.MethodGet, "/file/pull?path="+url.QueryEscape(`C:\Cove\files\one.bin`), nil)
			req.RemoteAddr = "127.0.0.1:12345"
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			pullDone <- rr.Code
		}()

		var transferID string
		for i := 0; i < 50; i++ {
			if cmds := server.drainControl("sess-own"); len(cmds) > 0 {
				transferID = strings.SplitN(cmds[0], ":", 4)[2]
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if transferID == "" {
			t.Fatal("missing file:put command")
		}

		payload := []byte("single-upload-payload")
		sum := sha256.Sum256(payload)
		sumHex := hex.EncodeToString(sum[:])

		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				req := vzTestRequest(http.MethodPost, "/file/data?id="+transferID, bytes.NewReader(payload))
				req.RemoteAddr = "192.168.64.2:54321"
				req.Header.Set("X-Session", "sess-own")
				req.Header.Set("X-File-SHA256", sumHex)
				rr := httptest.NewRecorder()
				handler.ServeHTTP(rr, req)
				codes[idx] = rr.Code
			}(i)
		}
		wg.Wait()
		if code := <-pullDone; code != http.StatusOK {
			t.Fatalf("pull code = %d, want 200", code)
		}
		okCount := 0
		for _, c := range codes {
			if c == http.StatusOK {
				okCount++
			}
		}
		if okCount != 1 {
			t.Fatalf("upload codes = %v, want exactly one 200", codes)
		}
		if entries, _ := os.ReadDir(stagingDir); len(entries) != 0 {
			t.Fatalf("leaked staging files: %d", len(entries))
		}
		server.transfersMu.Lock()
		staged := server.stagedBytes
		server.transfersMu.Unlock()
		if staged != 0 {
			t.Fatalf("stagedBytes = %d, want 0", staged)
		}
	})

	t.Run("cancelled pull while upload in flight cleans up without race or leak", func(t *testing.T) {
		server := newVZDisplayServer(testVZDisplayToken)
		defer server.close()
		stagingDir := t.TempDir()
		server.stagingDir = stagingDir
		server.session = "sess-cancel"
		server.frameTime = time.Now()
		handler := server.handler()

		ctx, cancel := context.WithCancel(context.Background())
		pullDone := make(chan int, 1)
		go func() {
			req := vzTestRequest(http.MethodGet, "/file/pull?path="+url.QueryEscape(`C:\Cove\files\cancel.bin`), nil).WithContext(ctx)
			req.RemoteAddr = "127.0.0.1:12345"
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			pullDone <- rr.Code
		}()

		var transferID string
		for i := 0; i < 50; i++ {
			if cmds := server.drainControl("sess-cancel"); len(cmds) > 0 {
				transferID = strings.SplitN(cmds[0], ":", 4)[2]
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if transferID == "" {
			t.Fatal("missing file:put command")
		}

		pr, pw := io.Pipe()
		payload := []byte("delayed-upload-data")
		sum := sha256.Sum256(payload)
		sumHex := hex.EncodeToString(sum[:])

		uploadDone := make(chan int, 1)
		go func() {
			req := vzTestRequest(http.MethodPost, "/file/data?id="+transferID, pr)
			req.RemoteAddr = "192.168.64.2:54321"
			req.Header.Set("X-Session", "sess-cancel")
			req.Header.Set("X-File-SHA256", sumHex)
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			uploadDone <- rr.Code
		}()

		// Write first chunk so upload is actively in flight, then cancel pull caller.
		_, _ = pw.Write(payload[:5])
		time.Sleep(20 * time.Millisecond)
		cancel()
		<-pullDone
		_, _ = pw.Write(payload[5:])
		_ = pw.Close()

		if code := <-uploadDone; code != http.StatusGone {
			t.Fatalf("upload after pull cancel code = %d, want 410 Gone", code)
		}
		if entries, _ := os.ReadDir(stagingDir); len(entries) != 0 {
			t.Fatalf("leaked staging files after cancel: %d", len(entries))
		}
		server.transfersMu.Lock()
		staged := server.stagedBytes
		server.transfersMu.Unlock()
		if staged != 0 {
			t.Fatalf("stagedBytes after cancel = %d, want 0", staged)
		}
	})
}

func TestVZDisplayTransferBoundsAndStagingCleanup(t *testing.T) {
	t.Run("crypto rand transfer id", func(t *testing.T) {
		a, err := newVZTransferID()
		if err != nil {
			t.Fatal(err)
		}
		b, err := newVZTransferID()
		if err != nil {
			t.Fatal(err)
		}
		if a == b || len(a) != 32 {
			t.Fatalf("weak transfer IDs: %q vs %q", a, b)
		}
		if _, err := hex.DecodeString(a); err != nil {
			t.Fatalf("transfer ID not hex: %q", a)
		}
	})

	t.Run("staging dir crash cleanup and permissions", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "staging")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		stale := filepath.Join(dir, "cove-file-pull-stale")
		if err := os.WriteFile(stale, []byte("orphan"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := newVZDisplayServer(testVZDisplayToken)
		defer s.close()
		if err := s.prepareStaging(filepath.Dir(dir)); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Fatalf("stale file not removed: %v", err)
		}
		if err := os.WriteFile(stale, []byte("active"), 0600); err != nil {
			t.Fatal(err)
		}
		other := newVZDisplayServer(testVZDisplayToken)
		defer other.close()
		if err := other.prepareStaging(filepath.Dir(dir)); err == nil {
			t.Fatal("second receiver acquired active staging directory")
		}
		if _, err := os.Stat(stale); err != nil {
			t.Fatal(err)
		}
		s.close()
		if err := other.prepareStaging(filepath.Dir(dir)); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o700 {
			t.Fatalf("staging dir perm = %o, want 0700", info.Mode().Perm())
		}
	})

	t.Run("concurrent transfer cap", func(t *testing.T) {
		server := newVZDisplayServer(testVZDisplayToken)
		defer server.close()
		server.maxConcurrentTransfers = 1
		server.session = "sess-cap"
		server.frameTime = time.Now()
		handler := server.handler()

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			req := vzTestRequest(http.MethodGet, "/file/pull?path="+url.QueryEscape(`C:\Cove\files\a.bin`), nil).WithContext(ctx)
			req.RemoteAddr = "127.0.0.1:12345"
			handler.ServeHTTP(httptest.NewRecorder(), req)
		}()
		for i := 0; i < 50; i++ {
			if cmds := server.drainControl("sess-cap"); len(cmds) > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}

		req2 := vzTestRequest(http.MethodGet, "/file/pull?path="+url.QueryEscape(`C:\Cove\files\b.bin`), nil)
		req2.RemoteAddr = "127.0.0.1:12345"
		rr2 := httptest.NewRecorder()
		handler.ServeHTTP(rr2, req2)
		if rr2.Code != http.StatusTooManyRequests {
			t.Fatalf("second concurrent transfer code = %d, want 429", rr2.Code)
		}
		cancel()
		<-firstDone
	})

	t.Run("aggregate staging bytes cap", func(t *testing.T) {
		server := newVZDisplayServer(testVZDisplayToken)
		defer server.close()
		stagingDir := t.TempDir()
		server.stagingDir = stagingDir
		server.maxStagingBytes = 64
		server.session = "sess-budget"
		server.frameTime = time.Now()
		handler := server.handler()

		req := vzTestRequest(http.MethodPost, "/file/push?path="+url.QueryEscape(`C:\Cove\files\big.bin`), bytes.NewReader(bytes.Repeat([]byte("A"), 128)))
		req.RemoteAddr = "127.0.0.1:12345"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusInsufficientStorage {
			t.Fatalf("over-budget push code = %d, want 507", rr.Code)
		}
		if entries, _ := os.ReadDir(stagingDir); len(entries) != 0 {
			t.Fatalf("leaked over-budget staging files: %d", len(entries))
		}
		server.transfersMu.Lock()
		staged := server.stagedBytes
		server.transfersMu.Unlock()
		if staged != 0 {
			t.Fatalf("stagedBytes = %d, want 0", staged)
		}
	})
}

func TestVZDisplayEndpointMethodModeSessionChecks(t *testing.T) {
	server := newVZDisplayServer(testVZDisplayToken)
	defer server.close()
	server.session = "sess-active"
	server.frameTime = time.Now()
	server.needKeyframe.Store(true)
	handler := server.handler()

	// handleControl: bad method, missing X-Session, mismatched X-Session
	for _, tt := range []struct {
		name    string
		method  string
		session string
		want    int
	}{
		{"control PUT rejected", http.MethodPut, "sess-active", http.StatusMethodNotAllowed},
		{"control missing session", http.MethodGet, "", http.StatusBadRequest},
		{"control wrong session", http.MethodGet, "sess-wrong", http.StatusForbidden},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := vzTestRequest(tt.method, "/control", nil)
			req.RemoteAddr = "192.168.64.2:54321"
			if tt.session != "" {
				req.Header.Set("X-Session", tt.session)
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.want {
				t.Fatalf("code = %d, want %d", rr.Code, tt.want)
			}
		})
	}
	if !server.needKeyframe.Load() {
		t.Fatal("mismatched session consumed needKeyframe")
	}

	// Register one push and one pull transfer for mode/method/session checks.
	pushT := &vzFileTransfer{id: "push1", mode: "push", session: "sess-active", sha256: "abc", done: make(chan error, 1)}
	pullT := &vzFileTransfer{id: "pull1", mode: "pull", session: "sess-active", done: make(chan error, 1)}
	server.transfersMu.Lock()
	server.transfers[pushT.id] = pushT
	server.transfers[pullT.id] = pullT
	server.transfersMu.Unlock()

	for _, tt := range []struct {
		name    string
		method  string
		url     string
		session string
		want    int
	}{
		{"file/data PUT rejected", http.MethodPut, "/file/data?id=push1", "sess-active", http.StatusMethodNotAllowed},
		{"file/data missing session", http.MethodGet, "/file/data?id=push1", "", http.StatusForbidden},
		{"file/data wrong session", http.MethodGet, "/file/data?id=push1", "sess-other", http.StatusForbidden},
		{"file/data GET on pull transfer", http.MethodGet, "/file/data?id=pull1", "sess-active", http.StatusBadRequest},
		{"file/data POST on push transfer", http.MethodPost, "/file/data?id=push1", "sess-active", http.StatusBadRequest},
		{"file/status GET rejected", http.MethodGet, "/file/status?id=push1&status=ok&sha256=abc", "sess-active", http.StatusMethodNotAllowed},
		{"file/status missing session", http.MethodPost, "/file/status?id=push1&status=ok&sha256=abc", "", http.StatusForbidden},
		{"file/status wrong session", http.MethodPost, "/file/status?id=push1&status=ok&sha256=abc", "sess-other", http.StatusForbidden},
		{"file/status ok on pull transfer rejected", http.MethodPost, "/file/status?id=pull1&status=ok&sha256=abc", "sess-active", http.StatusBadRequest},
		{"file/status ok on push transfer", http.MethodPost, "/file/status?id=push1&status=ok&sha256=abc", "sess-active", http.StatusOK},
		{"file/status duplicate ok conflict", http.MethodPost, "/file/status?id=push1&status=ok&sha256=abc", "sess-active", http.StatusConflict},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := vzTestRequest(tt.method, tt.url, nil)
			req.RemoteAddr = "192.168.64.2:54321"
			if tt.session != "" {
				req.Header.Set("X-Session", tt.session)
			}
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)
			if rr.Code != tt.want {
				t.Fatalf("code = %d, want %d (%s)", rr.Code, tt.want, rr.Body.String())
			}
		})
	}
}

func TestVZDisplayGuestPathHardening(t *testing.T) {
	const root = `C:\Cove`
	tests := []struct {
		name string
		path string
		want bool
	}{
		{"valid file", `C:\Cove\data.bin`, true},
		{"valid nested case insensitive", `c:\cove\sub\file.txt`, true},
		{"valid com0", `C:\Cove\COM0.txt`, true},
		{"root itself", `C:\Cove`, false},
		{"root trailing slash", `C:\Cove\`, false},
		{"outside root", `C:\Windows\System32\cmd.exe`, false},
		{"prefix confusion", `C:\Covert\hack.dll`, false},
		{"traversal", `C:\Cove\..\Windows\cmd.exe`, false},
		{"nested traversal", `C:\Cove\sub\..\a.txt`, false},
		{"unc path", `\\server\share\file.txt`, false},
		{"extended prefix", `\\?\C:\Cove\file.txt`, false},
		{"windows ads", `C:\Cove\foo.txt:Zone.Identifier`, false},
		{"windows ads bare", `C:\Cove\foo:bar`, false},
		{"trailing dot", `C:\Cove\foo.`, false},
		{"trailing space", `C:\Cove\foo `, false},
		{"dir trailing dot", `C:\Cove\sub.\a.txt`, false},
		{"dir trailing space", `C:\Cove\sub \a.txt`, false},
		{"reserved CON", `C:\Cove\CON`, false},
		{"reserved nul with ext", `C:\Cove\nul.txt`, false},
		{"reserved COM1", `C:\Cove\COM1.log`, false},
		{"reserved LPT9", `C:\Cove\sub\LPT9`, false},
		{"reserved CONIN$", `C:\Cove\CONIN$`, false},
		{"reserved spaced", `C:\Cove\con .txt`, false},
		{"reserved superscript", `C:\Cove\com¹.txt`, false},
		{"reserved nested", `C:\Cove\sub\LPT²`, false},
		{"valid com10", `C:\Cove\COM10.txt`, true},
		{"double separator", `C:\Cove\sub\\file`, false},
		{"dot component", `C:\Cove\sub\.\file`, false},
		{"control character", "C:/Cove/line\nbreak", false},
		{"wildcard", `C:\Cove\a?b`, false},
		{"invalid UTF-8", "C:/Cove/a\xff", false},
		{"nul byte", "C:\\Cove\\a\x00b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAllowedGuestPath(tt.path, root); got != tt.want {
				t.Fatalf("isAllowedGuestPath(%q, %q) = %v, want %v", tt.path, root, got, tt.want)
			}
		})
	}

	// Verify handleFilePull enforces isAllowedGuestPath on host side.
	server := newVZDisplayServer(testVZDisplayToken)
	defer server.close()
	server.guestRoot = root
	handler := server.handler()
	for _, bad := range []string{
		`C:\Windows\win.ini`,
		`C:\Cove\secret.txt:ads`,
		`C:\Cove\CON.txt`,
		`C:\Cove\trailing.`,
		`C:\Cove\trailing `,
	} {
		req := vzTestRequest(http.MethodGet, "/file/pull?path="+url.QueryEscape(bad), nil)
		req.RemoteAddr = "127.0.0.1:12345"
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusForbidden {
			t.Errorf("handleFilePull(%q) code = %d, want 403", bad, rr.Code)
		}
	}
}

func vzTestRequest(method, target string, body io.Reader) *http.Request {
	req := httptest.NewRequest(method, target, body)
	req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
	return req
}

func vzTestHTTPRequest(method, target string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+testVZDisplayToken)
	return req, nil
}

func vzTestGet(target string) (*http.Response, error) {
	req, err := vzTestHTTPRequest(http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(req)
}

func vzTestPost(target, contentType string, body io.Reader) (*http.Response, error) {
	req, err := vzTestHTTPRequest(http.MethodPost, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)
	return http.DefaultClient.Do(req)
}

func TestVZDisplayPeerRejection(t *testing.T) {
	var m vzDisplayMetrics
	now := time.Now()
	if !m.recordRejectedPeer(now) || m.recordRejectedPeer(now.Add(time.Second)) || !m.recordRejectedPeer(now.Add(30*time.Second)) {
		t.Error("rejection log rate limit")
	}
	if n := m.snapshot().RejectedPeers; n != 3 {
		t.Errorf("rejected peers = %d, want 3", n)
	}
}
