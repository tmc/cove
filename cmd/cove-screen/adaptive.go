package main

import (
	"bytes"
	"time"
)

const (
	adaptiveRawTileMax   = 16
	adaptiveMinQuality   = 55
	adaptiveDefaultQual  = 75
	adaptiveMaxQuality   = 85
	adaptiveTargetBudget = 33 * time.Millisecond // 30 FPS active-content budget
	adaptiveFastBudget   = 16 * time.Millisecond
	adaptiveHeartbeat    = 3 * time.Second
)

type encodedFrameKind int

const (
	encodedNone encodedFrameKind = iota
	encodedHeartbeat
	encodedRawTiles
	encodedJPEGTiles
	encodedFullJPEG
	encodedSettleJPEG
)

type encodedFrame struct {
	kind        encodedFrameKind
	contentType string
	payload     []byte
	dirty       []rect
	quality     int
}

type adaptiveEncoder struct {
	quality     int
	needsSettle bool
	lastSent    time.Time
	payloadBuf  bytes.Buffer
	tileBuf     bytes.Buffer
}

func newAdaptiveEncoder() *adaptiveEncoder {
	return &adaptiveEncoder{quality: adaptiveDefaultQual}
}

func (e *adaptiveEncoder) encode(f *screenFrame, now time.Time, forceKeyframe bool) (encodedFrame, error) {
	if forceKeyframe {
		data, err := f.encodeFullJPEGInto(e.quality, &e.payloadBuf)
		if err != nil {
			return encodedFrame{}, err
		}
		e.needsSettle = e.quality < adaptiveMaxQuality
		return encodedFrame{
			kind:        encodedFullJPEG,
			contentType: "image/jpeg",
			payload:     data,
			quality:     e.quality,
		}, nil
	}

	dirty := f.findDirtyTiles()
	if len(dirty) == 0 {
		if e.needsSettle {
			data, err := f.encodeFullJPEGInto(adaptiveMaxQuality, &e.payloadBuf)
			if err != nil {
				return encodedFrame{}, err
			}
			e.needsSettle = false
			return encodedFrame{
				kind:        encodedSettleJPEG,
				contentType: "image/jpeg",
				payload:     data,
				quality:     adaptiveMaxQuality,
			}, nil
		}
		if !e.lastSent.IsZero() && now.Sub(e.lastSent) >= adaptiveHeartbeat {
			data := f.buildCoverectHeartbeatInto(&e.payloadBuf)
			return encodedFrame{
				kind:        encodedHeartbeat,
				contentType: "application/x-cove-rect",
				payload:     data,
			}, nil
		}
		return encodedFrame{kind: encodedNone}, nil
	}

	if len(dirty) <= adaptiveRawTileMax {
		data := f.buildCoverectPayloadInto(dirty, &e.payloadBuf)
		return encodedFrame{
			kind:        encodedRawTiles,
			contentType: "application/x-cove-rect",
			payload:     data,
			dirty:       dirty,
		}, nil
	}

	if len(dirty) <= maxDirtyTiles {
		data, err := f.buildCoverectJPEGPayloadInto(dirty, e.quality, &e.payloadBuf, &e.tileBuf)
		if err != nil {
			return encodedFrame{}, err
		}
		if e.quality < adaptiveMaxQuality {
			e.needsSettle = true
		}
		return encodedFrame{
			kind:        encodedJPEGTiles,
			contentType: "application/x-cove-rect",
			payload:     data,
			dirty:       dirty,
			quality:     e.quality,
		}, nil
	}

	data, err := f.encodeFullJPEGInto(e.quality, &e.payloadBuf)
	if err != nil {
		return encodedFrame{}, err
	}
	e.needsSettle = e.quality < adaptiveMaxQuality
	return encodedFrame{
		kind:        encodedFullJPEG,
		contentType: "image/jpeg",
		payload:     data,
		quality:     e.quality,
	}, nil
}

func (e *adaptiveEncoder) recordDelivery(now time.Time, elapsed time.Duration, kind encodedFrameKind) {
	e.lastSent = now
	if kind != encodedJPEGTiles && kind != encodedFullJPEG {
		return
	}
	switch {
	case elapsed > adaptiveTargetBudget:
		e.quality = max(adaptiveMinQuality, e.quality-5)
	case elapsed < adaptiveFastBudget:
		e.quality = min(adaptiveMaxQuality, e.quality+3)
	}
}

type reconnectBackoff struct {
	minDelay     time.Duration
	maxDelay     time.Duration
	current      time.Duration
	disconnected bool
	failures     int
}

func newReconnectBackoff() *reconnectBackoff {
	return &reconnectBackoff{
		minDelay: 100 * time.Millisecond,
		maxDelay: 1 * time.Second,
	}
}

func (b *reconnectBackoff) onFailure() time.Duration {
	b.disconnected = true
	b.failures++
	if b.current <= 0 {
		b.current = b.minDelay
	} else {
		b.current = min(b.current*2, b.maxDelay)
	}
	return b.current
}

func (b *reconnectBackoff) onSuccess() (reconnected bool) {
	reconnected = b.disconnected
	b.disconnected = false
	b.failures = 0
	b.current = 0
	return reconnected
}
