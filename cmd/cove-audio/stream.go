package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/tmc/cove/internal/wintransport"
)

func cableOutput(name string) bool {
	const full = "CABLE Output (VB-Audio Virtual Cable)"
	// WAVEINCAPSW reserves one of its 32 UTF-16 units for the terminator.
	return name == full || name == full[:31] || name == strings.TrimSpace(full[:31])
}

func loadAudioEndpoint(path string) (wintransport.EndpointConfig, error) {
	cfg, err := wintransport.ReadEndpointConfig(path)
	if err != nil {
		return wintransport.EndpointConfig{}, wintransport.RedactError(err)
	}
	return cfg, nil
}

func stream(ctx context.Context, cfg wintransport.EndpointConfig, capture func(context.Context, io.Writer) error) error {
	client, err := cfg.NewHTTPClient(nil)
	if err != nil {
		return fmt.Errorf("invalid audio endpoint: %w", wintransport.RedactError(err))
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.BaseURL()+"/audio", r)
	if err != nil {
		return fmt.Errorf("invalid audio endpoint")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	done := make(chan error, 1)
	go func() {
		err := capture(ctx, w)
		w.CloseWithError(err)
		done <- err
	}()
	resp, err := client.Do(req)
	cancel()
	r.Close()
	captureErr := <-done
	if resp != nil {
		resp.Body.Close()
	}
	if captureErr != nil && captureErr != io.ErrClosedPipe && captureErr != context.Canceled {
		return captureErr
	}
	if err != nil {
		return fmt.Errorf("audio upload failed")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("audio upload status %d", resp.StatusCode)
	}
	return nil
}
