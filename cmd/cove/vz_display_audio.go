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
	if err := s.playAudio(r.Context(), vzAudioReader{w, r.Body}); err != nil {
		http.Error(w, "audio playback failed", http.StatusBadGateway)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type vzAudioReader struct {
	w    http.ResponseWriter
	body io.Reader
}

func (r vzAudioReader) Read(p []byte) (int, error) {
	setVZReadDeadline(r.w, 5*time.Second)
	return r.body.Read(p)
}
