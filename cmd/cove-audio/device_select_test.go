package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmc/cove/internal/wintransport"
)

func TestSelectAudioDevice(t *testing.T) {
	virtio := audioDevice{Index: 0, Name: "VirtIO Sound Capture", Channels: 2}
	stereoMix := audioDevice{Index: 1, Name: "Stereo Mix (High Definition Aud", Channels: 2}
	cable := audioDevice{Index: 2, Name: "CABLE Output (VB-Audio Virtual ", Channels: 2}
	monoMic := audioDevice{Index: 3, Name: "USB Microphone", Channels: 1}
	otherStereo := audioDevice{Index: 4, Name: "Line In (USB Audio)", Channels: 2}

	tests := []struct {
		name     string
		devices  []audioDevice
		selector string
		wantIdx  int
		wantErr  bool
	}{
		{"empty list", nil, "auto", 0, true},
		{"auto prefers virtio over stereo mix and cable", []audioDevice{cable, stereoMix, virtio}, "auto", 0, false},
		{"auto prefers stereo mix when no virtio", []audioDevice{cable, stereoMix}, "", 1, false},
		{"auto uses optional vb-cable", []audioDevice{monoMic, cable}, "auto", 2, false},
		{"auto falls back to sole stereo device", []audioDevice{monoMic, otherStereo}, "auto", 4, false},
		{"auto rejects ambiguous stereo fallback", []audioDevice{otherStereo, {Index: 5, Name: "Headset", Channels: 2}}, "auto", 0, true},
		{"auto rejects mono only", []audioDevice{monoMic}, "auto", 0, true},
		{"explicit index", []audioDevice{virtio, cable}, "2", 2, false},
		{"explicit index rejects mono", []audioDevice{monoMic}, "3", 0, true},
		{"explicit substring", []audioDevice{virtio, cable}, "cable", 2, false},
		{"explicit missing", []audioDevice{virtio}, "missing", 0, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := selectAudioDevice(tt.devices, tt.selector)
			if (err != nil) != tt.wantErr {
				t.Fatalf("err = %v, wantErr = %v", err, tt.wantErr)
			}
			if !tt.wantErr && got.Index != tt.wantIdx {
				t.Fatalf("selected index = %d (%q), want %d", got.Index, got.Name, tt.wantIdx)
			}
		})
	}
}

func TestStreamWithReconnect(t *testing.T) {
	token, err := wintransport.GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	certPEM, keyPEM, pin, err := wintransport.GenerateSelfSignedCert("cove-audio-reconnect", []string{"127.0.0.1"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	srvTLS, err := wintransport.ServerTLSConfig(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}

	var attempts atomic.Int32
	srv := httptest.NewUnstartedServer(wintransport.RequireBearerAuth(token, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})))
	srv.TLS = srvTLS
	srv.StartTLS()
	defer srv.Close()

	cfg := wintransport.EndpointConfig{
		Version:    1,
		URL:        srv.URL,
		Token:      token,
		CertSHA256: pin,
		Generation: 1,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err = streamWithReconnect(ctx, cfg, func(ctx context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "12345678")
		return err
	}, 10*time.Millisecond, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("streamWithReconnect: %v", err)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("attempts = %d, want 3", got)
	}
}

func TestVerifyStereoPCM(t *testing.T) {
	const (
		rate    = 48000
		leftHz  = 997.0
		rightHz = 1501.0
		amp     = 8000.0
	)
	pcm := generateStereoTestPCM(rate, 100*time.Millisecond, leftHz, rightHz, amp)
	rep, err := verifyStereoPCM(pcm, rate, leftHz, rightHz)
	if err != nil {
		t.Fatalf("verifyStereoPCM: %v", err)
	}
	if rep.LeftPrimary < 7900 || rep.RightPrimary < 7900 {
		t.Fatalf("primary amplitudes too low: %+v", rep)
	}
	if rep.LeftSepDB < 40 || rep.RightSepDB < 40 {
		t.Fatalf("channel separation < 40 dB: %+v", rep)
	}

	// Swapped channels must fail separation check (negative dB).
	swapped := generateStereoTestPCM(rate, 100*time.Millisecond, rightHz, leftHz, amp)
	repSwap, err := verifyStereoPCM(swapped, rate, leftHz, rightHz)
	if err != nil {
		t.Fatalf("verifyStereoPCM swapped: %v", err)
	}
	if repSwap.LeftSepDB > 0 || repSwap.RightSepDB > 0 {
		t.Fatalf("swapped channels unexpectedly passed: %+v", repSwap)
	}

	// Unaligned byte length must error.
	if _, err := verifyStereoPCM(pcm[:len(pcm)-1], rate, leftHz, rightHz); err == nil {
		t.Fatal("expected error for unaligned stereo PCM")
	}
}
