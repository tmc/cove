package main

import (
	"bytes"
	"encoding/binary"
	"image/jpeg"
	"testing"
	"time"
)

func TestAdaptiveEncoderSelection(t *testing.T) {
	now := time.Unix(1000, 0)
	tests := []struct {
		name      string
		dirtyN    int
		keyframe  bool
		wantKind  encodedFrameKind
		wantCType string
	}{
		{"idle", 0, false, encodedNone, ""},
		{"small raw tiles", 4, false, encodedRawTiles, "application/x-cove-rect"},
		{"raw threshold", adaptiveRawTileMax, false, encodedRawTiles, "application/x-cove-rect"},
		{"medium jpeg tiles", adaptiveRawTileMax + 1, false, encodedJPEGTiles, "application/x-cove-rect"},
		{"large full jpeg", maxDirtyTiles + 1, false, encodedFullJPEG, "image/jpeg"},
		{"forced keyframe", 1, true, encodedFullJPEG, "image/jpeg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newTestFrame(1920, 1080)
			for i := 0; i < tt.dirtyN; i++ {
				x, y := (i%30)*tileSize, (i/30)*tileSize
				f.curPixels[(y*f.width+x)*4] = 0xaa
			}
			enc := newAdaptiveEncoder()
			got, err := enc.encode(f, now, tt.keyframe)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if got.kind != tt.wantKind {
				t.Fatalf("kind = %v, want %v", got.kind, tt.wantKind)
			}
			if got.contentType != tt.wantCType {
				t.Fatalf("contentType = %q, want %q", got.contentType, tt.wantCType)
			}
			if got.kind == encodedJPEGTiles {
				if !bytes.HasPrefix(got.payload, []byte("COVERECT")) {
					t.Fatalf("missing COVERECT magic")
				}
				count := int(binary.BigEndian.Uint16(got.payload[12:14]))
				if count != tt.dirtyN {
					t.Fatalf("tile count = %d, want %d", count, tt.dirtyN)
				}
				if got.payload[22] != 1 {
					t.Fatalf("tile format = %d, want 1 (JPEG)", got.payload[22])
				}
				tileLen := int(binary.BigEndian.Uint32(got.payload[23:27]))
				if _, err := jpeg.Decode(bytes.NewReader(got.payload[27 : 27+tileLen])); err != nil {
					t.Fatalf("decode first jpeg tile: %v", err)
				}
			}
		})
	}
}

func TestAdaptiveEncoderSettleAndHeartbeat(t *testing.T) {
	f := newTestFrame(256, 256)
	enc := newAdaptiveEncoder()
	t0 := time.Unix(1000, 0)

	// Trigger a low-quality full frame so settle becomes pending.
	enc.quality = adaptiveMinQuality
	frame, err := enc.encode(f, t0, true)
	if err != nil || frame.kind != encodedFullJPEG {
		t.Fatalf("keyframe: kind=%v err=%v", frame.kind, err)
	}
	f.commitAll()
	enc.recordDelivery(t0, 40*time.Millisecond, frame.kind)

	// Next idle frame should emit a crisp settle frame.
	settle, err := enc.encode(f, t0.Add(50*time.Millisecond), false)
	if err != nil || settle.kind != encodedSettleJPEG || settle.quality != adaptiveMaxQuality {
		t.Fatalf("settle: kind=%v quality=%d err=%v", settle.kind, settle.quality, err)
	}
	enc.recordDelivery(t0.Add(50*time.Millisecond), 10*time.Millisecond, settle.kind)

	// Immediately after settle, idle produces nothing.
	idle, err := enc.encode(f, t0.Add(100*time.Millisecond), false)
	if err != nil || idle.kind != encodedNone {
		t.Fatalf("idle: kind=%v err=%v", idle.kind, err)
	}

	// After heartbeat interval, emits 14-byte 0-rect COVERECT heartbeat.
	hb, err := enc.encode(f, t0.Add(adaptiveHeartbeat+100*time.Millisecond), false)
	if err != nil || hb.kind != encodedHeartbeat {
		t.Fatalf("heartbeat: kind=%v err=%v", hb.kind, err)
	}
	if len(hb.payload) != 14 || string(hb.payload[:8]) != "COVERECT" || binary.BigEndian.Uint16(hb.payload[12:14]) != 0 {
		t.Fatalf("unexpected heartbeat payload: %x", hb.payload)
	}
}

func TestAdaptiveEncoderQualityControl(t *testing.T) {
	enc := newAdaptiveEncoder()
	t0 := time.Unix(1000, 0)
	for i := 0; i < 10; i++ {
		enc.recordDelivery(t0, 50*time.Millisecond, encodedFullJPEG)
	}
	if enc.quality != adaptiveMinQuality {
		t.Fatalf("slow quality = %d, want %d", enc.quality, adaptiveMinQuality)
	}
	for i := 0; i < 15; i++ {
		enc.recordDelivery(t0, 5*time.Millisecond, encodedJPEGTiles)
	}
	if enc.quality != adaptiveMaxQuality {
		t.Fatalf("fast quality = %d, want %d", enc.quality, adaptiveMaxQuality)
	}
}

func TestReconnectBackoff(t *testing.T) {
	b := newReconnectBackoff()
	if b.onSuccess() {
		t.Fatal("initial success should not report reconnect")
	}
	want := []time.Duration{
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1 * time.Second,
		1 * time.Second,
	}
	for i, w := range want {
		if got := b.onFailure(); got != w {
			t.Fatalf("failure %d: delay = %v, want %v", i+1, got, w)
		}
	}
	if !b.onSuccess() {
		t.Fatal("success after failures must report reconnected")
	}
	if b.onSuccess() {
		t.Fatal("second success must not report reconnected")
	}
	if got := b.onFailure(); got != 100*time.Millisecond {
		t.Fatalf("delay after reset = %v, want 100ms", got)
	}
}

func BenchmarkAdaptiveEncode1080p(b *testing.B) {
	for _, tt := range []struct {
		name  string
		tiles int
	}{
		{"pointer_4tiles_raw", 4},
		{"scroll_48tiles_jpeg", 48},
		{"active_96tiles_jpeg", 96},
		{"full_1080p_jpeg", 510},
	} {
		b.Run(tt.name, func(b *testing.B) {
			f := newTestFrame(1920, 1080)
			for i := 0; i < tt.tiles; i++ {
				x, y := (i%30)*tileSize, (i/30)*tileSize
				for dy := 0; dy < 8 && y+dy < f.height; dy++ {
					off := ((y+dy)*f.width + x) * 4
					f.curPixels[off] = byte(i + dy)
					f.curPixels[off+1] = byte(i*3 + dy)
					f.curPixels[off+2] = byte(i*7 + dy)
				}
			}
			enc := newAdaptiveEncoder()
			now := time.Unix(1000, 0)
			b.ReportAllocs()
			for b.Loop() {
				res, err := enc.encode(f, now, false)
				if err != nil {
					b.Fatal(err)
				}
				if len(res.payload) == 0 {
					b.Fatal("empty payload")
				}
			}
		})
	}
}
