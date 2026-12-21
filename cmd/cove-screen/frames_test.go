package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func newTestFrame(w, h int) *screenFrame {
	return &screenFrame{width: w, height: h, curPixels: make([]byte, w*h*4), prevPixels: make([]byte, w*h*4)}
}

func BenchmarkScreenFrame(b *testing.B) {
	for _, tt := range []struct {
		name  string
		tiles int
	}{
		{"idle", 0}, {"pointer", 4}, {"scroll", 96}, {"full", 510},
	} {
		b.Run(tt.name, func(b *testing.B) {
			c := newTestFrame(1920, 1080)
			for i := 0; i < tt.tiles; i++ {
				x, y := i%30*tileSize, i/30*tileSize
				c.curPixels[(y*c.width+x)*4] = 1
			}
			b.ReportAllocs()
			for b.Loop() {
				dirty := c.findDirtyTiles()
				if len(dirty) > 0 && len(dirty) <= maxDirtyTiles {
					c.buildCoverectPayload(dirty)
				}
			}
		})
	}
}

func TestScreenFrameEdges(t *testing.T) {
	c := newTestFrame(65, 65)
	if got := c.findDirtyTiles(); len(got) != 0 {
		t.Fatalf("idle tiles = %v", got)
	}
	pixel := []byte{3, 2, 1, 0}
	copy(c.curPixels[len(c.curPixels)-4:], pixel)
	dirty := c.findDirtyTiles()
	if len(dirty) != 1 || dirty[0] != (rect{64, 64, 1, 1}) {
		t.Fatalf("dirty tiles = %v", dirty)
	}
	got := c.buildCoverectPayload(dirty)
	want := []byte("COVERECT")
	for _, v := range []uint16{65, 65, 1, 64, 64, 1, 1} {
		want = binary.BigEndian.AppendUint16(want, v)
	}
	want = append(want, 3, 0, 0, 0, 4)
	want = append(want, pixel...)
	if !bytes.Equal(got, want) {
		t.Fatalf("payload = %x, want %x", got, want)
	}
	c.commitTile(dirty[0])
	if got := c.findDirtyTiles(); len(got) != 0 {
		t.Fatalf("committed tiles = %v", got)
	}
}

func TestScreenFrameKeyframe(t *testing.T) {
	c := newTestFrame(1920, 1080)
	for i := range c.curPixels {
		c.curPixels[i] = byte(i)
	}
	if got := len(c.findDirtyTiles()); got != maxDirtyTiles+1 {
		t.Fatalf("dirty tile count = %d", got)
	}
	c.commitAll()
	if got := len(c.findDirtyTiles()); got != 0 {
		t.Fatalf("dirty tile count after commit = %d", got)
	}
	img := c.toRGBAImage()
	if !bytes.Equal(img.Pix[:4], []byte{2, 1, 0, 255}) {
		t.Fatalf("pixel = %x", img.Pix[:4])
	}
	c.curPixels[0] = 10
	if got := c.toRGBAImage().Pix[2]; got != 10 {
		t.Fatalf("updated blue = %d", got)
	}
}
