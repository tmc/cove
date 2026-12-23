package main

import (
	"image"
	"image/color"
	"testing"
)

func TestVerifyWindowsDisplayPattern(t *testing.T) {
	t.Run("clean 1920x1080", func(t *testing.T) {
		img := generateWindowsDisplayPattern(1920, 1080)
		rep := verifyWindowsDisplayPattern(img, 1920, 1080)
		if !rep.OK || !rep.ColorOK || !rep.GeometryOK || rep.StripingDetected || rep.FallbackRecommended {
			t.Fatalf("clean pattern failed: %+v", rep)
		}
	})

	t.Run("clean resize 1280x720", func(t *testing.T) {
		img := generateWindowsDisplayPattern(1280, 720)
		rep := verifyWindowsDisplayPattern(img, 1280, 720)
		if !rep.OK {
			t.Fatalf("resized pattern failed: %+v", rep)
		}
	})

	t.Run("dimension mismatch", func(t *testing.T) {
		img := generateWindowsDisplayPattern(1024, 768)
		rep := verifyWindowsDisplayPattern(img, 1920, 1080)
		if rep.OK || rep.DimensionsOK || !rep.FallbackRecommended {
			t.Fatalf("dimension mismatch not flagged: %+v", rep)
		}
	})

	t.Run("red blue channel swap", func(t *testing.T) {
		img := generateWindowsDisplayPattern(320, 240)
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+2] = img.Pix[i+2], img.Pix[i]
		}
		rep := verifyWindowsDisplayPattern(img, 320, 240)
		if rep.OK || !rep.ChannelSwapped {
			t.Fatalf("channel swap not detected: %+v", rep)
		}
	})

	t.Run("virtio stride mismatch striping", func(t *testing.T) {
		// Simulate a 1920x1080 buffer read with a mismatched stride, reproducing
		// the diagonal/vertical striping seen with viogpudo 0.1.285 on Apple VZ
		// (upstream virtio-win/kvm-guest-drivers-windows Issue #1720, where
		// RESOURCE_UNREF refusal leaves the 1024px boot-resource stride stuck
		// after switching to 1920x1080).
		src := generateWindowsDisplayPattern(1920, 1080)
		sheared := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
		const wrongStridePx = 2048
		flat := src.Pix
		for y := range 1080 {
			for x := range 1920 {
				srcIdx := (y*wrongStridePx + x) * 4
				if srcIdx+4 <= len(flat) {
					dstIdx := sheared.PixOffset(x, y)
					copy(sheared.Pix[dstIdx:dstIdx+4], flat[srcIdx:srcIdx+4])
				} else {
					sheared.SetRGBA(x, y, color.RGBA{0, 0, 0, 255})
				}
			}
		}
		rep := verifyWindowsDisplayPattern(sheared, 1920, 1080)
		if rep.OK || !rep.StripingDetected || !rep.FallbackRecommended {
			t.Fatalf("stride striping not detected: %+v", rep)
		}
	})
}

func TestValidateVirtIODisplaySize(t *testing.T) {
	tests := []struct {
		w, h    int
		wantErr bool
	}{
		{1920, 1080, false},
		{1024, 768, false},
		{1921, 1080, true},
		{320, 240, true},
		{8000, 4320, true},
	}
	for _, tt := range tests {
		if err := validateVirtIODisplaySize(tt.w, tt.h); (err != nil) != tt.wantErr {
			t.Errorf("validateVirtIODisplaySize(%d, %d) err = %v, wantErr = %v", tt.w, tt.h, err, tt.wantErr)
		}
	}
}

func TestNeedsDisplayReconfigure(t *testing.T) {
	if needsDisplayReconfigure(1920, 1080, 1920, 1080) {
		t.Fatal("matching dimensions should not trigger reconfigure")
	}
	if !needsDisplayReconfigure(1024, 768, 1920, 1080) {
		t.Fatal("mismatched dimensions should trigger reconfigure")
	}
}
