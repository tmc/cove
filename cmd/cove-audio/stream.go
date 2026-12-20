package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

func cableOutput(name string) bool {
	const full = "CABLE Output (VB-Audio Virtual Cable)"
	// WAVEINCAPSW reserves one of its 32 UTF-16 units for the terminator.
	return name == full || name == full[:31] || name == strings.TrimSpace(full[:31])
}

func audioURL(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open URL file: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(data) > 4096 {
		return "", fmt.Errorf("cannot read URL file")
	}
	endpoint := strings.TrimSpace(string(data))
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || strings.ContainsAny(endpoint, "?#%") {
		return "", fmt.Errorf("invalid PUSH.URL endpoint")
	}
	token := strings.TrimPrefix(u.Path, "/")
	if len(token) < 32 || strings.Trim(token, "0123456789abcdefABCDEF") != "" {
		return "", fmt.Errorf("invalid PUSH.URL token")
	}
	return endpoint + "/audio", nil
}

func stream(ctx context.Context, endpoint string, capture func(context.Context, io.Writer) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r, w := io.Pipe()
	defer r.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, r)
	if err != nil {
		return fmt.Errorf("invalid audio endpoint")
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	client := &http.Client{
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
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
	// HTTP errors can include the tokenized request URL.
	if err != nil {
		return fmt.Errorf("audio upload failed")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("audio upload status %d", resp.StatusCode)
	}
	return nil
}
