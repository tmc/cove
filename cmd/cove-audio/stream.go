package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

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
	return streamWithClient(ctx, client, cfg.BaseURL()+"/audio", capture)
}

func streamWithClient(ctx context.Context, client *http.Client, endpoint string, capture func(context.Context, io.Writer) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, r)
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

func streamWithReconnect(ctx context.Context, cfg wintransport.EndpointConfig, capture func(context.Context, io.Writer) error, minBackoff, maxBackoff time.Duration) error {
	if minBackoff <= 0 {
		minBackoff = 200 * time.Millisecond
	}
	if maxBackoff < minBackoff {
		maxBackoff = 2 * time.Second
	}
	delay := minBackoff
	for ctx.Err() == nil {
		start := time.Now()
		err := stream(ctx, cfg, capture)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if time.Since(start) >= 5*time.Second {
			delay = minBackoff
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, maxBackoff)
	}
	return ctx.Err()
}
