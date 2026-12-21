package main

import (
	"fmt"
	"image"
	"runtime"
	"unsafe"

	"github.com/tmc/apple/corefoundation"
	"github.com/tmc/apple/coregraphics"
)

func screenshotGoImage(src coregraphics.CGImageRef) (*image.RGBA, error) {
	if src == 0 {
		return nil, fmt.Errorf("nil screenshot image")
	}
	w, h := coregraphics.CGImageGetWidth(src), coregraphics.CGImageGetHeight(src)
	if w == 0 || h == 0 || w > 16384 || h > 16384 || w*h > 64<<20 {
		return nil, fmt.Errorf("invalid screenshot dimensions: %dx%d", w, h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, int(w), int(h)))
	space := coregraphics.CGColorSpaceCreateDeviceRGB()
	if space == 0 {
		return nil, fmt.Errorf("create screenshot color space")
	}
	defer coregraphics.CGColorSpaceRelease(space)
	// CGImages can use either RGBA or BGRA; let CoreGraphics convert to Go's RGBA layout.
	info := coregraphics.CGBitmapInfo(coregraphics.KCGImageAlphaPremultipliedLast) | coregraphics.KCGBitmapByteOrder32Big
	ctx := coregraphics.CGBitmapContextCreate(unsafe.Pointer(&dst.Pix[0]), w, h, 8, uintptr(dst.Stride), space, info)
	if ctx == 0 {
		return nil, fmt.Errorf("create screenshot bitmap context")
	}
	coregraphics.CGContextDrawImage(ctx, corefoundation.CGRect{Size: corefoundation.CGSize{Width: float64(w), Height: float64(h)}}, src)
	coregraphics.CGContextRelease(ctx)
	runtime.KeepAlive(dst)
	return dst, nil
}
