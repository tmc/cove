//go:build darwin

// screenshots_framebuffer_darwin.go - Windowless screenshot capture via the
// private VZGraphicsDisplay screenshot API (x/vzkit/framebuffer).
//
// This backend is opt-in via COVE_SCREENSHOT_BACKEND=framebuffer. It obtains
// the VM's primary VZGraphicsDisplay on the VM dispatch queue and delegates to
// framebuffer.Display.CaptureImage, which drives
// -[VZGraphicsDisplay _takeScreenshotWithCompletionHandler:] with the real
// (CGImageRef, NSError*) ABI — no NSWindow or CGWindowList involved, so it
// works fully headless.

package main

import (
	"context"
	"fmt"
	"image"
	"time"

	vz "github.com/tmc/apple/virtualization"
	"github.com/tmc/apple/x/vzkit/framebuffer"
	vmruntime "github.com/tmc/apple/x/vzkit/vm"
)

// captureVZFramebuffer captures the current guest frame directly from the
// VM's primary VZGraphicsDisplay via x/vzkit/framebuffer.Display.CaptureImage.
// It returns the image or a reason string; on any failure the caller falls back
// to the existing capture paths.
func (s *ControlServer) captureVZFramebuffer() (image.Image, string) {
	s.mu.Lock()
	vm := s.vm
	queue := s.vmQueue
	s.mu.Unlock()

	if vm.ID == 0 || queue.Handle() == 0 {
		return nil, "vm not set"
	}

	var disp vz.VZGraphicsDisplay
	vmruntime.WrapQueue(queue).Sync(func() {
		for _, dev := range vm.GraphicsDevices() {
			displays := dev.Displays()
			if len(displays) > 0 {
				disp = displays[0]
				disp.Retain()
				break
			}
		}
	})
	if disp.ID == 0 {
		return nil, "vz graphics display not located"
	}
	defer disp.Release()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	img, err := framebuffer.FromGraphicsDisplayID(disp).CaptureImage(ctx)
	if err != nil {
		return nil, fmt.Sprintf("framebuffer capture: %v", err)
	}
	if verbose {
		fmt.Printf("[screenshot] framebuffer backend captured %dx%d\n", img.Bounds().Dx(), img.Bounds().Dy())
	}
	return img, ""
}
