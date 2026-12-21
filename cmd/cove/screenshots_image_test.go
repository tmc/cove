package main

import (
	"bytes"
	"runtime"
	"testing"
	"unsafe"

	"github.com/tmc/apple/coregraphics"
)

func TestScreenshotGoImageColors(t *testing.T) {
	want := []byte{255, 0, 0, 255, 0, 0, 255, 255, 0, 128, 0, 128, 255, 255, 255, 255}
	for _, tt := range []struct {
		name   string
		info   coregraphics.CGBitmapInfo
		pixels []byte
	}{
		{"RGBA", coregraphics.CGBitmapInfo(coregraphics.KCGImageAlphaPremultipliedLast) | coregraphics.KCGBitmapByteOrder32Big, want},
		{"BGRA", coregraphics.CGBitmapInfo(coregraphics.KCGImageAlphaPremultipliedFirst) | coregraphics.KCGBitmapByteOrder32Little, []byte{0, 0, 255, 255, 255, 0, 0, 255, 0, 128, 0, 128, 255, 255, 255, 255}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			space := coregraphics.CGColorSpaceCreateDeviceRGB()
			defer coregraphics.CGColorSpaceRelease(space)
			ctx := coregraphics.CGBitmapContextCreate(unsafe.Pointer(&tt.pixels[0]), 2, 2, 8, 8, space, tt.info)
			if ctx == 0 {
				t.Fatal("create source context")
			}
			defer coregraphics.CGContextRelease(ctx)
			src := coregraphics.CGBitmapContextCreateImage(ctx)
			if src == 0 {
				t.Fatal("create source image")
			}
			defer coregraphics.CGImageRelease(src)
			got, err := screenshotGoImage(src)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Pix, want) {
				t.Fatalf("pixels = %v, want %v", got.Pix, want)
			}
			runtime.KeepAlive(tt.pixels)
		})
	}
}

func TestScreenshotGoImageNil(t *testing.T) {
	if _, err := screenshotGoImage(0); err == nil {
		t.Fatal("nil image accepted")
	}
}
