//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

var (
	user           = syscall.NewLazyDLL("user32.dll")
	gdi            = syscall.NewLazyDLL("gdi32.dll")
	kernel         = syscall.NewLazyDLL("kernel32.dll")
	winmm          = syscall.NewLazyDLL("winmm.dll")
	session        = time.Now().UTC().Format("20060102T150405") + "-" + strconv.Itoa(os.Getpid())
	animateFrames  = 0
	pressedKeys    [256]bool
	pressedButtons mouseButtonState
	transferRoot   *os.Root
	clipboardMu    sync.Mutex

	procOpenClipboard              = user.NewProc("OpenClipboard")
	procCloseClipboard             = user.NewProc("CloseClipboard")
	procEmptyClipboard             = user.NewProc("EmptyClipboard")
	procGetClipboardData           = user.NewProc("GetClipboardData")
	procSetClipboardData           = user.NewProc("SetClipboardData")
	procIsClipboardFormat          = user.NewProc("IsClipboardFormatAvailable")
	procGetClipboardSequenceNumber = user.NewProc("GetClipboardSequenceNumber")
	procCreateWindowEx             = user.NewProc("CreateWindowExW")
	procDestroyWindow              = user.NewProc("DestroyWindow")
	procGlobalAlloc                = kernel.NewProc("GlobalAlloc")
	procGlobalLock                 = kernel.NewProc("GlobalLock")
	procGlobalUnlock               = kernel.NewProc("GlobalUnlock")
	procGlobalFree                 = kernel.NewProc("GlobalFree")
	procGlobalSize                 = kernel.NewProc("GlobalSize")
)

const (
	tileSize      = 64
	maxDirtyTiles = 96
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

type bitmapInfoHeader struct {
	Size                   uint32
	Width, Height          int32
	Planes, BitCount       uint16
	Compression, SizeImage uint32
	XPels, YPels           int32
	ClrUsed, ClrImportant  uint32
}

type gdiCapture struct {
	screenDC   uintptr
	memDC      uintptr
	bitmap     uintptr
	oldBitmap  uintptr
	width      int
	height     int
	curPixels  []byte
	prevPixels []byte
	header     bitmapInfoHeader
	isDIB      bool
}

func screenDimensions() (int, int, error) {
	w, _, _ := user.NewProc("GetSystemMetrics").Call(0)
	h, _, _ := user.NewProc("GetSystemMetrics").Call(1)
	if !validScreenDimensions(int(w), int(h)) {
		return 0, 0, fmt.Errorf("invalid screen dimensions %dx%d", w, h)
	}
	return int(w), int(h), nil
}

func newGDICapture() (*gdiCapture, error) {
	w, h, err := screenDimensions()
	if err != nil {
		return nil, err
	}

	screenDC, _, err := user.NewProc("GetDC").Call(0)
	if screenDC == 0 {
		return nil, fmt.Errorf("get screen dc: %w", err)
	}

	memDC, _, err := gdi.NewProc("CreateCompatibleDC").Call(screenDC)
	if memDC == 0 {
		user.NewProc("ReleaseDC").Call(0, screenDC)
		return nil, fmt.Errorf("create compatible dc: %w", err)
	}

	hdr := bitmapInfoHeader{
		Size:     40,
		Width:    int32(w),
		Height:   -int32(h), // top-down
		Planes:   1,
		BitCount: 32,
	}

	var ppvBits unsafe.Pointer
	bitmap, _, _ := gdi.NewProc("CreateDIBSection").Call(
		memDC,
		uintptr(unsafe.Pointer(&hdr)),
		0,
		uintptr(unsafe.Pointer(&ppvBits)),
		0,
		0,
	)

	var curPixels []byte
	isDIB := false
	if bitmap != 0 && ppvBits != nil {
		isDIB = true
		curPixels = unsafe.Slice((*byte)(ppvBits), int(w*h*4))
	} else {
		bitmap, _, err = gdi.NewProc("CreateCompatibleBitmap").Call(screenDC, uintptr(w), uintptr(h))
		if bitmap == 0 {
			gdi.NewProc("DeleteDC").Call(memDC)
			user.NewProc("ReleaseDC").Call(0, screenDC)
			return nil, fmt.Errorf("create compatible bitmap: %w", err)
		}
		curPixels = make([]byte, int(w*h*4))
	}

	oldBitmap, _, _ := gdi.NewProc("SelectObject").Call(memDC, bitmap)

	c := &gdiCapture{
		screenDC:   screenDC,
		memDC:      memDC,
		bitmap:     bitmap,
		oldBitmap:  oldBitmap,
		width:      int(w),
		height:     int(h),
		curPixels:  curPixels,
		prevPixels: make([]byte, int(w*h*4)),
		header:     hdr,
		isDIB:      isDIB,
	}
	return c, nil
}

func (c *gdiCapture) capture() error {
	if c.width <= 0 || c.height <= 0 || len(c.curPixels) < c.width*c.height*4 {
		return fmt.Errorf("invalid capture buffer for %dx%d", c.width, c.height)
	}
	ok, _, err := gdi.NewProc("BitBlt").Call(c.memDC, 0, 0, uintptr(c.width), uintptr(c.height), c.screenDC, 0, 0, 0x00cc0020)
	if ok == 0 {
		return fmt.Errorf("bitblt: %w", err)
	}
	if !c.isDIB {
		rows, _, err := gdi.NewProc("GetDIBits").Call(c.screenDC, c.bitmap, 0, uintptr(c.height),
			uintptr(unsafe.Pointer(&c.curPixels[0])), uintptr(unsafe.Pointer(&c.header)), 0)
		runtime.KeepAlive(c.curPixels)
		if int(rows) != c.height {
			return fmt.Errorf("getdibits: rows %d of %d: %w", rows, c.height, err)
		}
	}
	return nil
}

func (c *gdiCapture) close() {
	if c.oldBitmap != 0 {
		gdi.NewProc("SelectObject").Call(c.memDC, c.oldBitmap)
	}
	if c.bitmap != 0 {
		gdi.NewProc("DeleteObject").Call(c.bitmap)
	}
	if c.memDC != 0 {
		gdi.NewProc("DeleteDC").Call(c.memDC)
	}
	if c.screenDC != 0 {
		user.NewProc("ReleaseDC").Call(0, c.screenDC)
	}
}

type rect struct {
	x, y, w, h int
}

func (c *gdiCapture) findDirtyTiles() []rect {
	var dirty []rect
	w, h := c.width, c.height
	cols := (w + tileSize - 1) / tileSize
	rows := (h + tileSize - 1) / tileSize

	for r := 0; r < rows; r++ {
		y0 := r * tileSize
		y1 := y0 + tileSize
		if y1 > h {
			y1 = h
		}
		for col := 0; col < cols; col++ {
			x0 := col * tileSize
			x1 := x0 + tileSize
			if x1 > w {
				x1 = w
			}

			tileDirty := false
			for y := y0; y < y1; y++ {
				rowStart := (y*w + x0) * 4
				rowEnd := (y*w + x1) * 4
				p := rowStart
				for ; p+8 <= rowEnd; p += 8 {
					if *(*uint64)(unsafe.Pointer(&c.curPixels[p])) != *(*uint64)(unsafe.Pointer(&c.prevPixels[p])) {
						tileDirty = true
						break
					}
				}
				if tileDirty {
					break
				}
				for ; p < rowEnd; p++ {
					if c.curPixels[p] != c.prevPixels[p] {
						tileDirty = true
						break
					}
				}
				if tileDirty {
					break
				}
			}

			if tileDirty {
				dirty = append(dirty, rect{x: x0, y: y0, w: x1 - x0, h: y1 - y0})
			}
		}
	}
	return dirty
}

func (c *gdiCapture) commitTile(r rect) {
	w := c.width
	for y := r.y; y < r.y+r.h; y++ {
		start := (y*w + r.x) * 4
		end := start + r.w*4
		copy(c.prevPixels[start:end], c.curPixels[start:end])
	}
}

func (c *gdiCapture) commitAll() {
	copy(c.prevPixels, c.curPixels)
}

func (c *gdiCapture) toRGBAImage() *image.RGBA {
	w, h := c.width, c.height
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(c.curPixels); i += 4 {
		img.Pix[i] = c.curPixels[i+2]
		img.Pix[i+1] = c.curPixels[i+1]
		img.Pix[i+2] = c.curPixels[i]
		img.Pix[i+3] = 0xff
	}
	return img
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--install-service" {
		os.Exit(runInstallCaptureService(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "--service" {
		os.Exit(runCaptureService(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "--stage-agent" {
		os.Exit(runStageAgent(os.Args[2:]))
	}
	out, stopName, err := captureOptions(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	runtime.LockOSThread()
	if _, err := interactiveSessionID(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	stopEvent, err := openAgentStopEvent(stopName)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer stopEvent.close()
	hMutex, err := acquireAgentMutex("Local\\CoveScreenAgent")
	if err != nil {
		return
	}
	defer syscall.CloseHandle(hMutex)
	defer releaseInput()

	winmm.NewProc("timeBeginPeriod").Call(1)
	defer winmm.NewProc("timeEndPeriod").Call(1)

	logPath := filepath.Join(out, "screen-"+time.Now().UTC().Format("20060102T150405")+".log")
	log, err := os.Create(logPath)
	if err != nil {
		os.Exit(1)
	}
	defer log.Close()
	ctx, cancel := context.WithCancel(context.Background())
	stopping := func() bool {
		if ctx.Err() != nil {
			return true
		}
		requested, err := stopEvent.requested()
		if err != nil {
			fmt.Fprintln(log, err)
			cancel()
			return true
		}
		if requested {
			cancel()
		}
		return requested
	}
	stopEvent.watch(ctx, cancel, func(err error) {
		fmt.Fprintln(log, err)
	})
	rootPath, err := filepath.Abs(out)
	if err != nil {
		cancel()
		fmt.Fprintln(log, "resolve output root failed")
		return
	}
	outRoot, err := os.OpenRoot(rootPath)
	if err != nil {
		cancel()
		fmt.Fprintln(log, "open output root failed")
		return
	}
	defer outRoot.Close()

	transferRoot, err = openTransferRoot(rootPath)
	if err != nil {
		cancel()
		fmt.Fprintln(log, "open transfer root failed")
		return
	}
	defer transferRoot.Close()

	var wg sync.WaitGroup
	transfers := newTransferPool(ctx, maxConcurrentTransfers, maxQueuedTransfers)
	defer transfers.wait()
	defer wg.Wait()
	defer cancel()

	fmt.Fprintf(log, "cove-screen high-fps transport started systemroot=%s user=%s arch=%s\n",
		os.Getenv("SYSTEMROOT"), os.Getenv("USERNAME"), runtime.GOARCH)
	log.Sync()
	preventSleep()

	endpoint, err := readPushURL(outRoot)
	if err != nil {
		fmt.Fprintf(log, "read PUSH.URL: %v\n", err)
		return
	}

	transport := &http.Transport{
		MaxIdleConns:        10,
		MaxIdleConnsPerHost: 10,
		IdleConnTimeout:     90 * time.Second,
		DisableKeepAlives:   false,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   3 * time.Second,
	}

	commands := make(chan string, 64)
	wg.Add(2)
	go func() {
		defer wg.Done()
		pollInput(ctx, endpoint, commands)
	}()
	go func() {
		defer wg.Done()
		clipboardSyncLoop(ctx, client, endpoint)
	}()

	captureSession, err := newGDICapture()
	if err != nil {
		fmt.Fprintf(log, "init capture: %v\n", err)
		return
	}
	defer func() {
		if captureSession != nil {
			captureSession.close()
		}
	}()

	// Initial full frame with network wait
	for {
		if stopping() {
			return
		}
		if err := captureSession.capture(); err == nil {
			img := captureSession.toRGBAImage()
			var buf bytes.Buffer
			_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75})
			if _, err := uploadFrameContext(ctx, client, endpoint, session, buf.Bytes(), "image/jpeg"); err == nil {
				captureSession.commitAll()
				fmt.Fprintf(log, "initial frame uploaded (%d bytes)\n", buf.Len())
				log.Sync()
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}

	frameInterval := 16 * time.Millisecond // 60 Hz target
	ticker := time.NewTicker(frameInterval)
	defer ticker.Stop()
	keepAliveTicker := time.NewTicker(2 * time.Second)
	defer keepAliveTicker.Stop()

	var frameIdx int
	forceKeyframe := false
	apply := func(command string) {
		if stopping() {
			return
		}
		preventSleep()
		if command == "keyframe" {
			forceKeyframe = true
			return
		}
		if err := applyInput(ctx, client, endpoint, transfers, command); err != nil {
			// Errors can include clipboard text, paths, or endpoint credentials.
			fmt.Fprintln(log, "input command failed")
			log.Sync()
		}
	}

	for {
		if stopping() {
			return
		}
		remaining := 32
		if animateFrames > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(1 * time.Millisecond):
			}
		} else {
			select {
			case <-ctx.Done():
				return
			case <-keepAliveTicker.C:
				preventSleep()
				forceKeyframe = true
			case cmd := <-commands:
				apply(cmd)
				remaining--
			case <-ticker.C:
			}
		}
		drainScreenInput(commands, remaining, apply)
		if stopping() {
			return
		}
		if w, h, err := screenDimensions(); err == nil && (w != captureSession.width || h != captureSession.height) {
			if next, err := newGDICapture(); err == nil {
				captureSession.close()
				captureSession = next
				forceKeyframe = true
				fmt.Fprintf(log, "display resolution changed to %dx%d\n", w, h)
				log.Sync()
			}
		}
		if animateFrames == 0 {
			if err := captureSession.capture(); err != nil {
				continue
			}
		}

		if animateFrames > 0 {
			animateFrames--
			frameIdx++
			drawAnimateBox(captureSession.curPixels, captureSession.width, captureSession.height, frameIdx)
		}

		if forceKeyframe {
			img := captureSession.toRGBAImage()
			var buf bytes.Buffer
			_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70})
			needKeyframe, err := uploadFrameContext(ctx, client, endpoint, session, buf.Bytes(), "image/jpeg")
			if err == nil {
				captureSession.commitAll()
				forceKeyframe = needKeyframe
			}
			continue
		}

		dirty := captureSession.findDirtyTiles()
		if len(dirty) == 0 {
			continue // screen idle: zero bytes transmitted
		}

		if len(dirty) <= maxDirtyTiles {
			// Send dirty tiles via COVERECT binary protocol
			payload := buildCoverectPayload(captureSession, dirty)
			needKeyframe, err := uploadFrameContext(ctx, client, endpoint, session, payload, "application/x-cove-rect")
			if err == nil {
				for _, r := range dirty {
					captureSession.commitTile(r)
				}
				if needKeyframe {
					forceKeyframe = true
				}
			}
		} else {
			// Large update: encode full frame as JPEG
			img := captureSession.toRGBAImage()
			var buf bytes.Buffer
			_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70})
			needKeyframe, err := uploadFrameContext(ctx, client, endpoint, session, buf.Bytes(), "image/jpeg")
			if err == nil {
				captureSession.commitAll()
				if needKeyframe {
					forceKeyframe = true
				}
			}
		}
	}
}

func buildCoverectPayload(c *gdiCapture, dirty []rect) []byte {
	var buf bytes.Buffer
	buf.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], uint16(c.width))
	binary.BigEndian.PutUint16(hdr[2:4], uint16(c.height))
	binary.BigEndian.PutUint16(hdr[4:6], uint16(len(dirty)))
	buf.Write(hdr[:])

	w := c.width
	for _, r := range dirty {
		var rHdr [13]byte
		binary.BigEndian.PutUint16(rHdr[0:2], uint16(r.x))
		binary.BigEndian.PutUint16(rHdr[2:4], uint16(r.y))
		binary.BigEndian.PutUint16(rHdr[4:6], uint16(r.w))
		binary.BigEndian.PutUint16(rHdr[6:8], uint16(r.h))
		rHdr[8] = 3 // format 3 = raw BGRA
		tileLen := uint32(r.w * r.h * 4)
		binary.BigEndian.PutUint32(rHdr[9:13], tileLen)
		buf.Write(rHdr[:])

		for y := r.y; y < r.y+r.h; y++ {
			rowStart := (y*w + r.x) * 4
			rowEnd := rowStart + r.w*4
			buf.Write(c.curPixels[rowStart:rowEnd])
		}
	}
	return buf.Bytes()
}

func pollInput(ctx context.Context, endpoint string, commands chan<- string) {
	client := &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:        10,
			MaxIdleConnsPerHost: 10,
			DisableKeepAlives:   false,
		},
		Timeout: 5 * time.Second,
	}
	u := endpoint + "/control"
	for ctx.Err() == nil {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err == nil {
			req.Header.Set("X-Session", session)
			req.Header.Set("X-Control-Wait", "1")
			resp, err := client.Do(req)
			if err == nil {
				if resp.StatusCode == http.StatusOK {
					var cmds []string
					if err := json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&cmds); err == nil {
						for _, c := range cmds {
							select {
							case commands <- c:
							case <-ctx.Done():
								io.Copy(io.Discard, resp.Body)
								resp.Body.Close()
								return
							}
						}
						if len(cmds) > 0 {
							io.Copy(io.Discard, resp.Body)
							resp.Body.Close()
							continue
						}
					}
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Millisecond):
		}
	}
}

func applyInput(ctx context.Context, client *http.Client, endpoint string, transfers *transferPool, command string) error {
	switch {
	case command == "release":
		return releaseInput()
	case command == "clipboard:copy":
		text, err := getWindowsClipboardText()
		if err != nil {
			return err
		}
		return postGuestClipboard(ctx, client, endpoint, text)
	case strings.HasPrefix(command, "paste:"):
		want, err := strconv.ParseUint(strings.TrimPrefix(command, "paste:"), 10, 64)
		if err != nil {
			return fmt.Errorf("invalid clipboard sequence")
		}
		text, seq, err := fetchHostClipboard(ctx, client, endpoint)
		if err != nil {
			return err
		}
		if seq != want {
			return fmt.Errorf("clipboard changed before paste")
		}
		if err := setWindowsClipboardText(text); err != nil {
			return err
		}
		if err := releaseInput(); err != nil {
			return err
		}
		if err := keyEvent(0xA2, true); err != nil {
			return err
		}
		pressErr := pressKey(0x56)
		releaseErr := keyEvent(0xA2, false)
		if pressErr != nil {
			return pressErr
		}
		return releaseErr
	case strings.HasPrefix(command, "clip:"):
		b64 := strings.TrimPrefix(command, "clip:")
		data, err := base64.StdEncoding.DecodeString(b64)
		if err == nil {
			_ = setWindowsClipboardText(string(data))
		}
		return nil
	case strings.HasPrefix(command, "file:get:"):
		parts := strings.SplitN(command, ":", 4)
		if len(parts) == 4 {
			id, guestPath := parts[2], parts[3]
			if !transfers.submit(func(jobCtx context.Context) {
				downloadFileFromHost(jobCtx, client, endpoint, id, guestPath)
			}) {
				return fmt.Errorf("transfer queue full")
			}
		}
		return nil
	case strings.HasPrefix(command, "file:put:"):
		parts := strings.SplitN(command, ":", 4)
		if len(parts) == 4 {
			id, guestPath := parts[2], parts[3]
			if !transfers.submit(func(jobCtx context.Context) {
				uploadFileToHost(jobCtx, client, endpoint, id, guestPath)
			}) {
				return fmt.Errorf("transfer queue full")
			}
		}
		return nil
	case strings.HasPrefix(command, "animate:"):
		arg := strings.TrimPrefix(command, "animate:")
		if arg == "stop" || arg == "off" {
			animateFrames = 0
		} else if n, err := strconv.Atoi(arg); err == nil && n > 0 {
			animateFrames = n
		} else {
			animateFrames = 3600
		}
		return nil
	case strings.HasPrefix(command, "pointer:"):
		var x, y int
		var flags uint32
		if _, err := fmt.Sscanf(command, "pointer:%d,%d,%d", &x, &y, &flags); err != nil {
			return err
		}
		return pointer(x, y, flags)
	case strings.HasPrefix(command, "kbd:"):
		var key uint16
		var down int
		if _, err := fmt.Sscanf(command, "kbd:%d,%d", &key, &down); err != nil {
			return err
		}
		return keyEvent(key, down == 1)
	case strings.HasPrefix(command, "click:"):
		var x, y int
		if _, err := fmt.Sscanf(command, "click:%d,%d", &x, &y); err != nil {
			return err
		}
		return click(x, y)
	case strings.HasPrefix(command, "key:"):
		key, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(command, "key:")), 0, 16)
		if err != nil {
			return err
		}
		return pressKey(uint16(key))
	case strings.HasPrefix(command, "text:"):
		return typeText(strings.TrimPrefix(command, "text:"))
	case strings.HasPrefix(command, "wheel:"):
		val, err := strconv.ParseInt(strings.TrimPrefix(command, "wheel:"), 10, 32)
		if err != nil {
			return err
		}
		return mouseEvent(0, 0, uint32(int32(val)), 0x800)
	}
	return nil
}

func getWindowsClipboardSeq() uint32 {
	r, _, _ := procGetClipboardSequenceNumber.Call()
	return uint32(r)
}

func toUnsafePointer(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func openClipboard(hwnd uintptr) error {
	var err error
	for i := 0; i < 10; i++ {
		var ok uintptr
		ok, _, err = procOpenClipboard.Call(hwnd)
		if ok != 0 {
			return nil
		}
		if i < 9 {
			time.Sleep(15 * time.Millisecond)
		}
	}
	return fmt.Errorf("open clipboard: %w", err)
}

func getWindowsClipboardText() (string, error) {
	clipboardMu.Lock()
	defer clipboardMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := openClipboard(0); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()
	if ok, _, _ := procIsClipboardFormat.Call(cfUnicodeText); ok == 0 {
		return "", nil
	}

	hMem, _, err := procGetClipboardData.Call(cfUnicodeText)
	if hMem == 0 {
		return "", fmt.Errorf("get clipboard data: %w", err)
	}
	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		return "", fmt.Errorf("global lock: %w", err)
	}
	defer procGlobalUnlock.Call(hMem)

	sz, _, _ := procGlobalSize.Call(hMem)
	if sz < 2 {
		return "", nil
	}
	u16 := unsafe.Slice((*uint16)(toUnsafePointer(ptr)), sz/2)
	for i, c := range u16 {
		if c == 0 {
			u16 = u16[:i]
			break
		}
	}
	return syscall.UTF16ToString(u16), nil
}

func setWindowsClipboardText(text string) error {
	encoded, err := syscall.UTF16FromString(text)
	if err != nil {
		return fmt.Errorf("encode clipboard text: %w", err)
	}
	clipboardMu.Lock()
	defer clipboardMu.Unlock()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// EmptyClipboard requires a window owner for SetClipboardData to succeed.
	class := [...]uint16{'S', 'T', 'A', 'T', 'I', 'C', 0}
	hwnd, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(&class[0])), 0, 0,
		0, 0, 0, 0, ^uintptr(2), 0, 0, 0) // HWND_MESSAGE = -3
	if hwnd == 0 {
		return fmt.Errorf("create clipboard window: %w", err)
	}
	defer procDestroyWindow.Call(hwnd)

	size := uintptr(len(encoded) * 2)
	hMem, _, err := procGlobalAlloc.Call(gmemMoveable, size)
	if hMem == 0 {
		return fmt.Errorf("global alloc: %w", err)
	}

	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("global lock: %w", err)
	}
	copy(unsafe.Slice((*uint16)(toUnsafePointer(ptr)), len(encoded)), encoded)
	procGlobalUnlock.Call(hMem)

	if err := openClipboard(hwnd); err != nil {
		procGlobalFree.Call(hMem)
		return err
	}
	defer procCloseClipboard.Call()

	if ok, _, err := procEmptyClipboard.Call(); ok == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("empty clipboard: %w", err)
	}
	if ok, _, err := procSetClipboardData.Call(cfUnicodeText, hMem); ok == 0 {
		procGlobalFree.Call(hMem)
		return fmt.Errorf("set clipboard: %w", err)
	}
	return nil
}

func clipboardSyncLoop(ctx context.Context, client *http.Client, endpoint string) {
	var lastWinSeq uint32
	var lastHostSeq uint64
	var lastSyncedText string

	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		// 1. Check if guest Windows clipboard changed
		seq := getWindowsClipboardSeq()
		if seq != lastWinSeq {
			text, err := getWindowsClipboardText()
			if err == nil {
				lastWinSeq = seq
				if text != "" && text != lastSyncedText {
					lastSyncedText = text
					_ = postGuestClipboard(ctx, client, endpoint, text)
				}
			}
		}

		if ctx.Err() != nil {
			return
		}

		// 2. Check if host clipboard changed
		hostText, hostSeq, err := fetchHostClipboard(ctx, client, endpoint)
		if err == nil && hostSeq != lastHostSeq && hostText != lastSyncedText {
			lastHostSeq = hostSeq
			lastSyncedText = hostText
			_ = setWindowsClipboardText(hostText)
			lastWinSeq = getWindowsClipboardSeq()
		}
	}
}

func fetchHostClipboard(ctx context.Context, client *http.Client, endpoint string) (string, uint64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/clipboard", nil)
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("X-Session", session)
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", 0, fmt.Errorf("status: %d", resp.StatusCode)
	}
	seqStr := resp.Header.Get("X-Clipboard-Seq")
	seq, err := strconv.ParseUint(seqStr, 10, 64)
	if err != nil {
		return "", 0, fmt.Errorf("invalid clipboard sequence")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, (10<<20)+1))
	if err != nil {
		return "", 0, err
	}
	if len(body) > 10<<20 {
		return "", 0, fmt.Errorf("clipboard exceeds size limit")
	}
	return string(body), seq, nil
}

func postGuestClipboard(ctx context.Context, client *http.Client, endpoint, text string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/clipboard", strings.NewReader(text))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("X-Session", session)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("clipboard upload status: %d", resp.StatusCode)
	}
	return nil
}

func downloadFileFromHost(ctx context.Context, client *http.Client, endpoint, transferID, guestPath string) {
	name, err := transferName(transferRoot, guestPath)
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-path", "")
		return
	}
	fileClient := &http.Client{
		Transport: client.Transport,
		Timeout:   60 * time.Second,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/file/data?id="+url.QueryEscape(transferID), nil)
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-req", "")
		return
	}
	req.Header.Set("X-Session", session)
	resp, err := fileClient.Do(req)
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-download", "")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		reportFileStatus(ctx, client, endpoint, transferID, "err-download", "")
		return
	}
	sum, err := receiveFile(transferRoot, name, resp.Body, resp.Header.Get("X-File-SHA256"))
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-receive", "")
		return
	}
	reportFileStatus(ctx, client, endpoint, transferID, "ok", sum)
}

func uploadFileToHost(ctx context.Context, client *http.Client, endpoint, transferID, guestPath string) {
	name, err := transferName(transferRoot, guestPath)
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-path", "")
		return
	}
	fileClient := &http.Client{
		Transport: client.Transport,
		Timeout:   60 * time.Second,
	}
	f, err := transferRoot.Open(name)
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-open", "")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxReceivedFile {
		reportFileStatus(ctx, client, endpoint, transferID, "err-file", "")
		return
	}

	hasher := sha256.New()
	if size, err := io.Copy(hasher, io.LimitReader(f, maxReceivedFile+1)); err != nil || size > maxReceivedFile {
		reportFileStatus(ctx, client, endpoint, transferID, "err-read", "")
		return
	}
	sum := hex.EncodeToString(hasher.Sum(nil))
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-seek", "")
		return
	}

	u := endpoint + "/file/data?id=" + url.QueryEscape(transferID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, io.LimitReader(f, maxReceivedFile+1))
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-req", "")
		return
	}
	req.Header.Set("X-Session", session)
	req.Header.Set("X-File-SHA256", sum)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := fileClient.Do(req)
	if err != nil {
		reportFileStatus(ctx, client, endpoint, transferID, "err-upload", "")
		return
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
}

func reportFileStatus(ctx context.Context, client *http.Client, endpoint, transferID, status, sha256Val string) {
	if ctx.Err() != nil {
		return
	}
	u := fmt.Sprintf("%s/file/status?id=%s&status=%s&sha256=%s",
		endpoint, url.QueryEscape(transferID), url.QueryEscape(status), url.QueryEscape(sha256Val))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, nil)
	if err != nil {
		return
	}
	req.Header.Set("X-Session", session)
	resp, err := client.Do(req)
	if err == nil {
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
}

type inputEvent struct {
	Type, Pad         uint32
	X, Y              int32
	Data, Flags, Time uint32
	Extra             uintptr
}

func pointer(x, y int, flags uint32) error {
	w, _, _ := user.NewProc("GetSystemMetrics").Call(0)
	h, _, _ := user.NewProc("GetSystemMetrics").Call(1)
	if x < 0 || y < 0 || x >= int(w) || y >= int(h) || w < 2 || h < 2 {
		return fmt.Errorf("pointer out of bounds")
	}
	return mouseEvent(int32(x*65535/int(w-1)), int32(y*65535/int(h-1)), 0, flags|0x8001)
}

func mouseEvent(x, y int32, data, flags uint32) error {
	ev := inputEvent{X: x, Y: y, Data: data, Flags: flags}
	n, _, err := user.NewProc("SendInput").Call(1, uintptr(unsafe.Pointer(&ev)), unsafe.Sizeof(ev))
	runtime.KeepAlive(ev)
	if n != 1 {
		return fmt.Errorf("sendinput mouse: %w", err)
	}
	pressedButtons.applied(flags)
	return nil
}

func click(x, y int) error {
	if err := pointer(x, y, 2); err != nil {
		return err
	}
	return mouseEvent(0, 0, 0, 4)
}

type keyInput struct {
	Type, Pad   uint32
	Key, Scan   uint16
	Flags, Time uint32
	Extra       uintptr
	Tail        [8]byte
}

func keyEvent(key uint16, down bool) error {
	if key == 0 || key > 254 {
		return fmt.Errorf("invalid virtual key %d", key)
	}
	ev := keyInput{Type: 1, Key: key}
	switch key {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2D, 0x2E, 0x5B, 0x5C, 0xA3, 0xA5:
		ev.Flags = 1
	}
	if !down {
		ev.Flags |= 2
	}
	n, _, err := user.NewProc("SendInput").Call(1, uintptr(unsafe.Pointer(&ev)), unsafe.Sizeof(ev))
	runtime.KeepAlive(ev)
	if n != 1 {
		return fmt.Errorf("sendinput key: %w", err)
	}
	pressedKeys[key] = down
	return nil
}

func releaseInput() error {
	var first error
	for key, down := range pressedKeys {
		if down {
			if err := keyEvent(uint16(key), false); err != nil && first == nil {
				first = err
			}
		}
	}
	if flags := pressedButtons.releases(); flags != 0 {
		if err := mouseEvent(0, 0, 0, flags); err != nil && first == nil {
			first = err
		}
	}
	return first
}

func pressKey(key uint16) error {
	if err := keyEvent(key, true); err != nil {
		return err
	}
	return keyEvent(key, false)
}

func typeText(text string) error {
	for _, c := range utf16.Encode([]rune(text)) {
		events := [2]keyInput{{Type: 1, Scan: c, Flags: 4}, {Type: 1, Scan: c, Flags: 6}}
		n, _, err := user.NewProc("SendInput").Call(2, uintptr(unsafe.Pointer(&events[0])), unsafe.Sizeof(events[0]))
		runtime.KeepAlive(events)
		if n != 2 {
			return fmt.Errorf("sendinput unicode: inserted %d of 2: %w", n, err)
		}
	}
	return nil
}

func preventSleep() {
	// ES_CONTINUOUS (0x80000000) | ES_SYSTEM_REQUIRED (0x00000001) | ES_DISPLAY_REQUIRED (0x00000002)
	kernel.NewProc("SetThreadExecutionState").Call(0x80000000 | 0x00000001 | 0x00000002)
}
