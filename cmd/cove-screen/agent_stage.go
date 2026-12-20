package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
)

const maxAgentArtifact = 64 << 20

type agentManifest struct {
	Version string `json:"version"`
	OS      string `json:"os"`
	Arch    string `json:"arch"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

func stageAgent(ctx context.Context, client *http.Client, root *os.Root, endpoint, version, digest string) (string, error) {
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != sha256.Size || version == "" {
		return "", fmt.Errorf("agent version and sha256 are required")
	}
	digest = hex.EncodeToString(want)
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("invalid agent endpoint")
	}
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	get := func(suffix string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+suffix, nil)
		if err != nil {
			return nil, fmt.Errorf("create agent request")
		}
		resp, err := c.Do(req)
		if err != nil {
			return nil, fmt.Errorf("request agent artifact failed")
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("agent artifact status %d", resp.StatusCode)
		}
		return resp, nil
	}
	resp, err := get("/agent.json")
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	resp.Body.Close()
	if err != nil || len(data) > 4096 {
		return "", fmt.Errorf("read agent manifest failed or exceeded limit")
	}
	var manifest agentManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("invalid agent manifest")
	}
	if manifest.Version != version || !strings.EqualFold(manifest.SHA256, digest) || manifest.OS != "windows" || manifest.Arch != "arm64" || manifest.Size <= 0 || manifest.Size > maxAgentArtifact {
		return "", fmt.Errorf("agent manifest does not match selected artifact")
	}
	if err := root.MkdirAll("agents", 0o700); err != nil {
		return "", fmt.Errorf("create agents directory: %w", err)
	}
	agents, err := root.OpenRoot("agents")
	if err != nil {
		return "", fmt.Errorf("open agents directory: %w", err)
	}
	defer agents.Close()
	if _, err := agents.Stat(digest); err == nil {
		return "", fmt.Errorf("selected agent is already staged")
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("stat staged agent: %w", err)
	}
	temp := ".stage-" + rand.Text()
	if err := agents.Mkdir(temp, 0o700); err != nil {
		return "", fmt.Errorf("create staging directory: %w", err)
	}
	defer agents.RemoveAll(temp)
	stage, err := agents.OpenRoot(temp)
	if err != nil {
		return "", fmt.Errorf("open staging directory: %w", err)
	}
	defer stage.Close()
	resp, err = get("/screen.exe")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.ContentLength >= 0 && resp.ContentLength != manifest.Size {
		return "", fmt.Errorf("agent download size mismatch")
	}
	body := &io.LimitedReader{R: resp.Body, N: manifest.Size + 1}
	if _, err := receiveFile(stage, "screen.exe", body, digest); err != nil {
		return "", fmt.Errorf("stage agent: %w", err)
	}
	if manifest.Size+1-body.N != manifest.Size {
		return "", fmt.Errorf("agent download size mismatch")
	}
	f, err := stage.OpenFile("agent.json", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create staged manifest: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return "", fmt.Errorf("write staged manifest: %w", err)
	}
	if err := f.Sync(); err != nil {
		return "", fmt.Errorf("sync staged manifest: %w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("close staged manifest: %w", err)
	}
	if err := stage.Close(); err != nil {
		return "", fmt.Errorf("close staged agent: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("stage agent canceled: %w", err)
	}
	if err := agents.Rename(temp, digest); err != nil {
		return "", fmt.Errorf("publish staged agent: %w", err)
	}
	return "agents/" + digest + "/screen.exe", nil
}
