package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"time"
)

func vzAudioPlayer() (func(context.Context, io.Reader) error, error) {
	path, err := exec.LookPath("ffplay")
	if err != nil {
		return nil, fmt.Errorf("-audio requires ffplay on PATH: %w", err)
	}
	return func(ctx context.Context, r io.Reader) error {
		cmd := exec.CommandContext(ctx, path, "-nodisp", "-autoexit", "-loglevel", "error",
			"-f", "s16le", "-ar", "48000", "-ch_layout", "stereo", "-i", "pipe:0")
		cmd.Stdin = r
		return cmd.Run()
	}, nil
}

func (s *vzDisplayServer) handleAudio(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.Header.Get("Content-Type") != "application/octet-stream" {
		http.Error(w, "expected PCM stream", http.StatusUnsupportedMediaType)
		return
	}
	if !s.audioActive.CompareAndSwap(false, true) {
		http.Error(w, "audio already active", http.StatusConflict)
		return
	}
	defer s.audioActive.Store(false)
	defer http.NewResponseController(w).SetReadDeadline(time.Time{})
	reader := &vzAudioReader{w: w, body: r.Body}
	if err := s.playAudio(r.Context(), reader); err != nil {
		http.Error(w, "audio playback failed", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type vzAudioReader struct {
	w       http.ResponseWriter
	body    io.Reader
	pending [4]byte
	nPend   int
}

// Read aligns output to 4-byte stereo s16le frame boundaries so partial TCP
// reads never swap left/right channels in the downstream player.
func (r *vzAudioReader) Read(p []byte) (int, error) {
	if len(p) < 4 {
		return 0, io.ErrShortBuffer
	}
	for {
		if r.w != nil {
			setVZReadDeadline(r.w, 5*time.Second)
		}
		if r.nPend > 0 {
			copy(p, r.pending[:r.nPend])
		}
		n, err := r.body.Read(p[r.nPend:])
		total := r.nPend + n
		aligned := total &^ 3
		rem := total - aligned
		if rem > 0 {
			copy(r.pending[:], p[aligned:total])
		}
		r.nPend = rem
		if aligned > 0 {
			return aligned, err
		}
		if err != nil {
			return 0, err
		}
	}
}
