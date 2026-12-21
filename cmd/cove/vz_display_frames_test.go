package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"sync"
	"testing"
)

func nativeTestTile(w, h, tw, th int, format byte, data []byte) []byte {
	b := make([]byte, 27, 27+len(data))
	copy(b, "COVERECT")
	binary.BigEndian.PutUint16(b[8:10], uint16(w))
	binary.BigEndian.PutUint16(b[10:12], uint16(h))
	binary.BigEndian.PutUint16(b[12:14], 1)
	binary.BigEndian.PutUint16(b[18:20], uint16(tw))
	binary.BigEndian.PutUint16(b[20:22], uint16(th))
	b[22] = format
	binary.BigEndian.PutUint32(b[23:27], uint32(len(data)))
	return append(b, data...)
}

func TestVZDisplayRequiresFullBaseline(t *testing.T) {
	for _, tt := range []struct {
		name, initialSession, nextSession string
		width                             int
	}{
		{"first frame", "", "new", 8},
		{"new session", "old", "new", 8},
		{"resize", "same", "same", 16},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newVZDisplayServer("tok")
			if tt.initialSession != "" {
				if err := s.ingestFrame(tt.initialSession, vzTestFrame(t, 8, 8)); err != nil {
					t.Fatal(err)
				}
			}
			before, frames := s.snapshot(-1)
			delta := nativeTestTile(tt.width, 8, 1, 1, 2, []byte{255, 0, 0, 255})
			if err := s.ingestFrame(tt.nextSession, delta); err != nil {
				t.Fatal(err)
			}
			if s.frames != frames || !s.needKeyframe.Load() {
				t.Fatal("delta published without a matching baseline")
			}
			if before != nil && before.At(0, 0) != s.latestImg.At(0, 0) {
				t.Fatal("unseeded delta changed the previous frame")
			}
			if err := s.ingestFrame(tt.nextSession, vzTestFrame(t, tt.width, 8)); err != nil {
				t.Fatal(err)
			}
			if err := s.ingestFrame(tt.nextSession, delta); err != nil {
				t.Fatal(err)
			}
			if s.frames != frames+2 || s.needKeyframe.Load() {
				t.Fatal("full baseline did not restore delta delivery")
			}
		})
	}
}

func TestVZDisplayRejectsDecodeDimensions(t *testing.T) {
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name  string
		input []byte
	}{
		{"large full frame", vzTestFrame(t, 8193, 1)},
		{"jpeg tile shape", nativeTestTile(8, 8, 1, 1, 1, jpg.Bytes())},
		{"trailing data", append(nativeTestTile(8, 8, 1, 1, 2, []byte{0, 0, 0, 255}), 0)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := newVZDisplayServer("tok")
			if err := s.ingestFrame("s", tt.input); err == nil {
				t.Fatal("invalid frame accepted")
			}
			if s.frames != 0 || s.latestRGBA != nil {
				t.Fatal("invalid frame changed display state")
			}
		})
	}
}

func TestVZDisplaySnapshotOwnership(t *testing.T) {
	s := newVZDisplayServer("tok")
	if err := s.ingestFrame("s", vzTestFrame(t, 8, 8)); err != nil {
		t.Fatal(err)
	}
	img, frames := s.snapshot(-1)
	want := img.At(0, 0)
	if unchanged, got := s.snapshot(frames); unchanged != nil || got != frames {
		t.Fatal("unchanged snapshot should not copy pixels")
	}
	delta := nativeTestTile(8, 8, 1, 1, 2, []byte{255, 0, 0, 255})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			if err := s.ingestFrame("s", delta); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for i := 0; i < 100; i++ {
		if img.At(0, 0) != want {
			t.Error("published snapshot changed during ingestion")
			break
		}
		next, _ := s.snapshot(-1)
		_ = next.At(0, 0)
	}
	wg.Wait()
	if img.At(0, 0) != want {
		t.Fatal("retained snapshot changed after ingestion")
	}
}

func TestVZValidFrameSize(t *testing.T) {
	tests := []struct {
		name string
		w, h int
		want bool
	}{
		{"zero width", 0, 100, false},
		{"zero height", 100, 0, false},
		{"negative", -1, 100, false},
		{"typical desktop", 1920, 1200, true},
		{"4k desktop", 3840, 2160, true},
		{"pixel budget exceeded", 3840, 2161, false},
		{"dimension clamp width", 8193, 1, false},
		{"dimension clamp height", 1, 8193, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := vzValidFrameSize(tt.w, tt.h); got != tt.want {
				t.Errorf("vzValidFrameSize(%d, %d) = %v, want %v", tt.w, tt.h, got, tt.want)
			}
		})
	}
}

func TestVZDisplayLatestPNGOutsideLockAndGenerationCache(t *testing.T) {
	s := newVZDisplayServer("tok")
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(0, 0, color.RGBA{10, 20, 30, 255})
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	if err := s.ingestFrame("s", jpg.Bytes()); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	release := make(chan struct{})
	var encodeCalls int
	s.encodePNG = func(w io.Writer, m image.Image) error {
		encodeCalls++
		if encodeCalls == 1 {
			close(started)
			<-release
		}
		return png.Encode(w, m)
	}

	firstPNGCh := make(chan []byte, 1)
	go func() {
		firstPNGCh <- s.latestPNGBytes()
	}()

	<-started
	// Ingest a newer dirty tile while png.Encode is running; this would deadlock if s.mu were held.
	delta := nativeTestTile(8, 8, 1, 1, 2, []byte{255, 0, 0, 255})
	if err := s.ingestFrame("s", delta); err != nil {
		t.Fatal(err)
	}
	close(release)

	firstPNG := <-firstPNGCh
	if len(firstPNG) == 0 {
		t.Fatal("first latestPNGBytes returned empty")
	}
	// Stale encoding must NOT have been cached for the newer generation.
	secondPNG := s.latestPNGBytes()
	decoded, err := png.Decode(bytes.NewReader(secondPNG))
	if err != nil {
		t.Fatalf("decode second PNG: %v", err)
	}
	r, g, b, _ := decoded.At(0, 0).RGBA()
	if r>>8 < 200 || g>>8 > 20 || b>>8 > 20 {
		t.Fatalf("second PNG pixel = (%d,%d,%d), want updated red tile (stale cache poisoned!)", r>>8, g>>8, b>>8)
	}

	// Concurrent ingest + latestPNGBytes must be race-free.
	s.encodePNG = png.Encode
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = s.ingestFrame("s", delta)
		}
	}()
	for i := 0; i < 50; i++ {
		if b := s.latestPNGBytes(); len(b) == 0 {
			t.Error("concurrent latestPNGBytes returned empty")
			break
		}
	}
	wg.Wait()
}
