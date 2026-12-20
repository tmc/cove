package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
)

func uploadFrame(client *http.Client, endpoint, session string, data []byte, contentType string) (bool, error) {
	return uploadFrameContext(context.Background(), client, endpoint, session, data, contentType)
}

func uploadFrameContext(ctx context.Context, client *http.Client, endpoint, session string, data []byte, contentType string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-Session", session)
	req.Header.Set("X-Control-Poll", "1")

	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false, fmt.Errorf("upload frame: status %d", resp.StatusCode)
	}

	needKeyframe := resp.Header.Get("X-Need-Keyframe") == "1"
	return needKeyframe, nil
}
