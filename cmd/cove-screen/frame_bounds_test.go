package main

import "testing"

func TestValidScreenDimensions(t *testing.T) {
	for _, tt := range []struct {
		name string
		w, h int
		want bool
	}{
		{"zero", 0, 0, false},
		{"negative", -1, 100, false},
		{"tiny", 1, 1, true},
		{"small", 100, 80, true},
		{"hd", 1920, 1080, true},
		{"max", maxScreenDim, maxScreenDim, true},
		{"too wide", maxScreenDim + 1, 1080, false},
		{"too tall", 1920, maxScreenDim + 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := validScreenDimensions(tt.w, tt.h); got != tt.want {
				t.Fatalf("validScreenDimensions(%d, %d) = %v, want %v", tt.w, tt.h, got, tt.want)
			}
		})
	}
}

func TestDrawAnimateBoxBounds(t *testing.T) {
	for _, tt := range []struct {
		name      string
		w, h      int
		bufLen    int
		frameIdx  int
		wantWrite bool
	}{
		{"zero dimensions", 0, 0, 0, 1, false},
		{"negative dimensions", -10, 10, 0, 1, false},
		{"short buffer", 100, 100, 100, 1, false},
		{"1x1", 1, 1, 4, 5, true},
		{"narrow 80x200", 80, 200, 80 * 200 * 4, 7, true},
		{"short 320x60", 320, 60, 320 * 60 * 4, 8, true},
		{"smaller than 160x120", 120, 90, 120 * 90 * 4, 13, true},
		{"exact 160x120", 160, 120, 160 * 120 * 4, 2, true},
		{"1920x1080", 1920, 1080, 1920 * 1080 * 4, 99, true},
		{"negative frame index", 100, 80, 100 * 80 * 4, -3, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			buf := make([]byte, tt.bufLen)
			drawAnimateBox(buf, tt.w, tt.h, tt.frameIdx)
			wrote := false
			for _, b := range buf {
				if b != 0 {
					wrote = true
					break
				}
			}
			if wrote != tt.wantWrite {
				t.Fatalf("wrote = %v, want %v", wrote, tt.wantWrite)
			}
		})
	}
}
