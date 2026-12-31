package main

import (
	"image"
	"image/color"
	"runtime"
	"testing"
	"unsafe"

	"github.com/tmc/apple/appkit"
	"github.com/tmc/apple/foundation"
	"github.com/tmc/apple/objc"
	"github.com/tmc/apple/objectivec"
)

func TestVZDisplayImage(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	objc.AutoreleasePool(func() {
		src := image.NewRGBA(image.Rect(0, 0, 8, 4)).SubImage(image.Rect(2, 1, 5, 3)).(*image.RGBA)
		want := color.RGBA{17, 32, 64, 128}
		src.SetRGBA(4, 2, want)
		frame := vzDisplayImage(src)
		if frame.ID == 0 {
			t.Fatal("missing frame")
		}
		defer frame.Release()
		clear(src.Pix)
		reps := frame.Representations()
		if len(reps) != 1 {
			t.Fatalf("got %d representations", len(reps))
		}
		rep := appkit.NSBitmapImageRepFromID(reps[0].ID)
		var planes [5]*byte
		rep.GetBitmapDataPlanes(&planes[0])
		stride := rep.BytesPerRow()
		got := (*color.RGBA)(unsafe.Add(unsafe.Pointer(planes[0]), stride+8))
		if *got != want {
			t.Errorf("pixel = %v, want %v", *got, want)
		}
	})
}

func TestPresentVZDisplayImageDrainsPool(t *testing.T) {
	objc.AutoreleasePool(func() {
		frames := foundation.GetNSHashTableClass().WeakObjectsHashTable()
		src := image.NewRGBA(image.Rect(0, 0, 8, 4))
		for i := range 3 {
			presented := false
			presentVZDisplayImage(src, func(frame appkit.INSImage) {
				presented = true
				frames.AddObject(frame)
				// Model a temporary reference held during setImage:.
				obj := objectivec.Object{ID: frame.GetID()}
				obj.Retain()
				obj.Autorelease()
			})
			if !presented || frames.AnyObject().GetID() != 0 {
				t.Fatalf("frame %d: presented = %v, expected image to be released before next frame", i, presented)
			}
		}
	})
}

func BenchmarkVZDisplayImage(b *testing.B) {
	src := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	for i := 3; i < len(src.Pix); i += 4 {
		src.Pix[i] = 255
	}
	for _, name := range []string{"jpeg", "bitmap"} {
		b.Run(name, func(b *testing.B) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			for b.Loop() {
				objc.AutoreleasePool(func() {
					var frame appkit.NSImage
					if name == "jpeg" {
						frame = nsImageFromImage(src)
					} else {
						frame = vzDisplayImage(src)
					}
					frame.Release()
				})
			}
		})
	}
}
