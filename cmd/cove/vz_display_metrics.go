package main

import (
	"slices"
	"sync"
	"time"
)

const vzLatencyRingSize = 64

type vzLatencyStats struct {
	Count  uint64  `json:"count"`
	LastMS float64 `json:"last_ms"`
	P50MS  float64 `json:"p50_ms"`
	P95MS  float64 `json:"p95_ms"`
	MaxMS  float64 `json:"max_ms"`
}

type vzLatencyRing struct {
	samples [vzLatencyRingSize]float64
	idx     int
	filled  int
	count   uint64
	last    float64
	maxVal  float64
}

func (r *vzLatencyRing) record(d time.Duration) {
	if d < 0 {
		d = 0
	}
	ms := float64(d) / float64(time.Millisecond)
	r.samples[r.idx] = ms
	r.idx = (r.idx + 1) % len(r.samples)
	if r.filled < len(r.samples) {
		r.filled++
	}
	r.count++
	r.last = ms
	if ms > r.maxVal {
		r.maxVal = ms
	}
}

func (r *vzLatencyRing) stats() vzLatencyStats {
	if r.filled == 0 {
		return vzLatencyStats{}
	}
	var buf [vzLatencyRingSize]float64
	vals := buf[:r.filled]
	copy(vals, r.samples[:r.filled])
	slices.Sort(vals)
	p50 := vals[(len(vals)-1)*50/100]
	p95 := vals[(len(vals)-1)*95/100]
	return vzLatencyStats{
		Count:  r.count,
		LastMS: r.last,
		P50MS:  p50,
		P95MS:  p95,
		MaxMS:  r.maxVal,
	}
}

type vzDisplayMetricsSnapshot struct {
	TileFrames    uint64         `json:"tile_frames"`
	FullFrames    uint64         `json:"full_frames"`
	Heartbeats    uint64         `json:"heartbeats"`
	BytesReceived uint64         `json:"bytes_received"`
	RejectedPeers uint64         `json:"rejected_peers"`
	Reconnects    uint64         `json:"reconnects"`
	InputDelivery vzLatencyStats `json:"input_delivery"`
	FrameIngest   vzLatencyStats `json:"frame_ingest"`
	FramePresent  vzLatencyStats `json:"frame_present"`
}

type vzDisplayMetrics struct {
	mu            sync.Mutex
	tileFrames    uint64
	fullFrames    uint64
	heartbeats    uint64
	bytesReceived uint64
	rejectedPeers uint64
	lastRejectLog time.Time
	reconnects    uint64
	inputDelivery vzLatencyRing
	frameIngest   vzLatencyRing
	framePresent  vzLatencyRing
}

func (m *vzDisplayMetrics) recordFrame(kind string, bytes int, ingestDur time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bytes > 0 {
		m.bytesReceived += uint64(bytes)
	}
	switch kind {
	case "tiles":
		m.tileFrames++
		m.frameIngest.record(ingestDur)
	case "heartbeat":
		m.heartbeats++
	default:
		m.fullFrames++
		m.frameIngest.record(ingestDur)
	}
}

func (m *vzDisplayMetrics) recordReconnect() {
	m.mu.Lock()
	m.reconnects++
	m.mu.Unlock()
}

func (m *vzDisplayMetrics) recordInputDelivery(d time.Duration) {
	m.mu.Lock()
	m.inputDelivery.record(d)
	m.mu.Unlock()
}

func (m *vzDisplayMetrics) recordPresent(d time.Duration) {
	m.mu.Lock()
	m.framePresent.record(d)
	m.mu.Unlock()
}

func (m *vzDisplayMetrics) snapshot() vzDisplayMetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	return vzDisplayMetricsSnapshot{
		TileFrames:    m.tileFrames,
		FullFrames:    m.fullFrames,
		Heartbeats:    m.heartbeats,
		BytesReceived: m.bytesReceived,
		Reconnects:    m.reconnects,
		RejectedPeers: m.rejectedPeers,
		InputDelivery: m.inputDelivery.stats(),
		FrameIngest:   m.frameIngest.stats(),
		FramePresent:  m.framePresent.stats(),
	}
}

func (m *vzDisplayMetrics) recordRejectedPeer(now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rejectedPeers++
	if now.Sub(m.lastRejectLog) < 30*time.Second {
		return false
	}
	m.lastRejectLog = now
	return true
}
