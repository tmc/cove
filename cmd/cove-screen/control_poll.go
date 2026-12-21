package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

func pollInput(ctx context.Context, transport http.RoundTripper, endpoint, session string, commands chan<- string) {
	if transport == nil {
		transport = &http.Transport{}
	}
	client := &http.Client{
		Transport:     transport,
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	for ctx.Err() == nil {
		cmds, err := pollCommands(ctx, client, endpoint, session)
		if err == nil && len(cmds) > 0 {
			for _, c := range cmds {
				select {
				case commands <- c:
				case <-ctx.Done():
					return
				}
			}
			continue
		}
		delay := 2 * time.Millisecond
		if err != nil {
			delay = 250 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

func pollCommands(ctx context.Context, client *http.Client, endpoint, session string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/control", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Session", session)
	req.Header.Set("X-Control-Wait", "1")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("poll control: %s", resp.Status)
	}
	// A 10 MiB clipboard item expands to over 13 MiB in base64.
	var cmds []string
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&cmds); err != nil {
		return nil, err
	}
	return cmds, nil
}
