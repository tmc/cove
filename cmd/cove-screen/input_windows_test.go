package main

import (
	"os"
	"runtime"
	"testing"
	"time"
)

func requireDesktopTest(t *testing.T) {
	t.Helper()
	if os.Getenv("COVE_TEST_DESKTOP") != "1" {
		t.Skip("set COVE_TEST_DESKTOP=1 in a disposable interactive Windows session")
	}
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
}

func TestDesktopCapture(t *testing.T) {
	requireDesktopTest(t)
	c, err := newGDICapture()
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if err := c.capture(); err != nil {
		t.Fatal(err)
	}
	img := c.toRGBAImage()
	if img.Bounds().Dx() != c.width || img.Bounds().Dy() != c.height {
		t.Fatalf("capture dimensions %v, want %dx%d", img.Bounds(), c.width, c.height)
	}
	t.Logf("captured desktop %dx%d", c.width, c.height)
}

func TestDesktopReleaseHeldKey(t *testing.T) {
	requireDesktopTest(t)
	defer releaseInput()
	const shift = 0xA0
	if err := keyEvent(shift, true); err != nil {
		t.Fatal(err)
	}
	waitKey := func(down bool) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for {
			state, _, _ := user.NewProc("GetAsyncKeyState").Call(shift)
			if (state&0x8000 != 0) == down {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("shift down = %v, want %v", state&0x8000 != 0, down)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitKey(true)
	if err := releaseInput(); err != nil {
		t.Fatal(err)
	}
	waitKey(false)
}
