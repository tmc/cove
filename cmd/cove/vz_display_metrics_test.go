package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"runtime"
	"testing"
	"time"

	"github.com/tmc/apple/objc"
)

func TestVZLatencyRing(t *testing.T) {
	var r vzLatencyRing
	if s := r.stats(); s.Count != 0 || s.P50MS != 0 || s.P95MS != 0 {
		t.Fatalf("empty stats = %+v", s)
	}
	for i := 1; i <= 100; i++ {
		r.record(time.Duration(i) * time.Millisecond)
	}
	s := r.stats()
	if s.Count != 100 || s.LastMS != 100 || s.MaxMS != 100 {
		t.Fatalf("stats = %+v, want count=100 last=100 max=100", s)
	}
	// Ring holds 37..100 (64 samples).
	if s.P50MS < 67 || s.P50MS > 69 {
		t.Fatalf("p50 = %v, want ~68", s.P50MS)
	}
	if s.P95MS < 96 || s.P95MS > 98 {
		t.Fatalf("p95 = %v, want ~97", s.P95MS)
	}
}

func TestVZDisplayHeartbeatAndMetrics(t *testing.T) {
	now := time.Unix(1000, 0)
	s := newVZDisplayServer("tok")
	defer s.close()
	s.now = func() time.Time { return now }

	if err := s.ingestFrame("s1", vzTestFrame(t, 16, 16)); err != nil {
		t.Fatal(err)
	}
	framesBefore := s.frames

	// Advance clock by 4 seconds and send a 0-rect COVERECT heartbeat.
	now = now.Add(4 * time.Second)
	hb := make([]byte, 14)
	copy(hb, "COVERECT")
	binary.BigEndian.PutUint16(hb[8:10], 16)
	binary.BigEndian.PutUint16(hb[10:12], 16)
	binary.BigEndian.PutUint16(hb[12:14], 0)
	if err := s.ingestFrame("s1", hb); err != nil {
		t.Fatalf("heartbeat ingest: %v", err)
	}
	if s.frames != framesBefore {
		t.Fatalf("heartbeat incremented frames: got %d, want %d", s.frames, framesBefore)
	}
	if got := s.connectionState(); got != "connected" {
		t.Fatalf("state after heartbeat = %q, want connected", got)
	}

	// Queue input, advance 12ms, drain, and verify input delivery latency recorded.
	s.enqueue("kbd:65,1")
	now = now.Add(12 * time.Millisecond)
	cmds := s.drainControl("s1")
	if len(cmds) != 1 || cmds[0] != "kbd:65,1" {
		t.Fatalf("cmds = %q", cmds)
	}

	// New session counts as a reconnect.
	if err := s.ingestFrame("s2", vzTestFrame(t, 16, 16)); err != nil {
		t.Fatal(err)
	}

	snap := s.metrics.snapshot()
	if snap.FullFrames != 2 || snap.Heartbeats != 1 || snap.Reconnects != 1 {
		t.Fatalf("metrics = %+v", snap)
	}
	if snap.InputDelivery.Count != 1 || snap.InputDelivery.LastMS != 12 {
		t.Fatalf("input delivery = %+v, want count=1 last=12", snap.InputDelivery)
	}
}

func TestVZDisplaySnapshotIntoReuse(t *testing.T) {
	s := newVZDisplayServer("tok")
	defer s.close()
	if err := s.ingestFrame("s1", vzTestFrame(t, 64, 64)); err != nil {
		t.Fatal(err)
	}
	buf, gen := s.snapshotInto(-1, nil)
	if buf == nil || gen != 1 {
		t.Fatalf("first snapshot: buf=%v gen=%d", buf != nil, gen)
	}
	ptr := &buf.Pix[0]
	delta := nativeTestTile(64, 64, 1, 1, 2, []byte{10, 20, 30, 255})
	if err := s.ingestFrame("s1", delta); err != nil {
		t.Fatal(err)
	}
	buf2, gen2 := s.snapshotInto(gen, buf)
	if buf2 != buf || &buf2.Pix[0] != ptr || gen2 != 2 {
		t.Fatal("snapshotInto did not reuse backing buffer")
	}
	if buf2.Pix[0] != 10 || buf2.Pix[1] != 20 || buf2.Pix[2] != 30 {
		t.Fatalf("pixel = %v", buf2.Pix[:4])
	}
}

func BenchmarkVZDisplayActive30FPS(b *testing.B) {
	s := newVZDisplayServer("tok")
	defer s.close()

	base := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	var baseJPG bytes.Buffer
	if err := jpeg.Encode(&baseJPG, base, &jpeg.Options{Quality: 75}); err != nil {
		b.Fatal(err)
	}
	if err := s.ingestFrame("bench", baseJPG.Bytes()); err != nil {
		b.Fatal(err)
	}

	// Build a 16-tile dirty update (typical active typing/UI frame).
	tile := make([]byte, 64*64*4)
	for i := range tile {
		tile[i] = byte(i)
	}
	var payload bytes.Buffer
	payload.WriteString("COVERECT")
	var hdr [6]byte
	binary.BigEndian.PutUint16(hdr[0:2], 1920)
	binary.BigEndian.PutUint16(hdr[2:4], 1080)
	binary.BigEndian.PutUint16(hdr[4:6], 16)
	payload.Write(hdr[:])
	for i := 0; i < 16; i++ {
		var rHdr [13]byte
		binary.BigEndian.PutUint16(rHdr[0:2], uint16(i*64))
		binary.BigEndian.PutUint16(rHdr[2:4], 0)
		binary.BigEndian.PutUint16(rHdr[4:6], 64)
		binary.BigEndian.PutUint16(rHdr[6:8], 64)
		rHdr[8] = 3
		binary.BigEndian.PutUint32(rHdr[9:13], uint32(len(tile)))
		payload.Write(rHdr[:])
		payload.Write(tile)
	}
	delta := payload.Bytes()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var reuse *image.RGBA
	var lastGen int64
	b.ReportAllocs()
	for b.Loop() {
		if err := s.ingestFrame("bench", delta); err != nil {
			b.Fatal(err)
		}
		reuse, lastGen = s.snapshotInto(lastGen, reuse)
		objc.AutoreleasePool(func() {
			frame := vzDisplayImage(reuse)
			frame.Release()
		})
	}
}
