package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmc/cove/internal/winqa"
	"github.com/tmc/cove/internal/wintransport"
)

// The caller owns the prepared clone and receiver. Only contact its local
// management port, even when the guest endpoint advertises the NAT gateway.
func (r *harnessRunner) runSustainedDesktop(ctx context.Context) {
	result := winqa.GateResult{ID: winqa.GateSoak24h, Status: winqa.GateBlocked}
	defer func() { r.report.SetGate(result) }()
	if r.cfg.soakDuration <= 0 {
		result.Status = winqa.GateNotRun
		result.Detail = "pass -soak-duration 24h to run the sustained desktop soak"
		return
	}
	if r.cfg.soakVMDir == "" {
		result.Detail = "supply -soak-vm-dir for a running disposable VM with pinned vz-display"
		return
	}
	ep, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(r.cfg.soakVMDir))
	if err != nil {
		result.Detail = "missing or invalid display-endpoint.json"
		return
	}
	u, err := url.Parse(ep.URL)
	if err != nil || u.Port() == "" {
		result.Detail = "display endpoint requires an explicit port"
		return
	}
	client, err := ep.NewHTTPClient(&http.Transport{DisableKeepAlives: true})
	if err != nil {
		result.Detail = "invalid display TLS configuration"
		return
	}
	client.Timeout = 3 * time.Second
	probe := desktopProbe{client, "https://127.0.0.1:" + u.Port()}
	elapsed, err := probe.monitor(ctx, r.cfg.soakDuration, r.cfg.soakVMDir, r.sess)
	result = soakResult(r.cfg.soakDuration, elapsed, wintransport.RedactError(err, ep.Token))
}

func soakResult(requested, elapsed time.Duration, err error) winqa.GateResult {
	result := winqa.GateResult{ID: winqa.GateSoak24h, Status: winqa.GateBlocked, Measured: "connected desktop: " + elapsed.Round(time.Millisecond).String()}
	if err != nil {
		result.Status = winqa.GateFail
		result.Detail = err.Error()
	} else if elapsed < 24*time.Hour || requested < 24*time.Hour || elapsed < requested {
		result.Detail = "short soak completed; a full run of at least 24h is required"
	} else {
		result.Status = winqa.GatePass
		result.Detail = "frame, input delivery and transfer checks passed; review runner RSS samples separately for leaks"
	}
	return result
}

type desktopProbe struct {
	client *http.Client
	origin string
}

func (p desktopProbe) request(ctx context.Context, path string, body []byte) ([]byte, error) {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, p.origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", req.URL.Path, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8193))
	if len(data) > 8192 {
		return nil, errors.New("oversized display response")
	}
	return data, err
}

type desktopStatus struct {
	State, Session string
	Width, Height  int
	Frames         uint64
	Metrics        struct {
		Full       uint64 `json:"full_frames"`
		Reconnects uint64
		Input      struct{ Count uint64 } `json:"input_delivery"`
	}
}

func (p desktopProbe) status(ctx context.Context) (desktopStatus, error) {
	var s desktopStatus
	data, err := p.request(ctx, "/status", nil)
	if err != nil {
		return s, err
	}
	if json.Unmarshal(data, &s) != nil || s.State != "connected" || s.Session == "" || s.Frames == 0 || s.Width <= 0 || s.Height <= 0 {
		return s, errors.New("no connected desktop frame")
	}
	return s, nil
}

func (next desktopStatus) checkProgress(prev desktopStatus, last, now time.Time) error {
	if now.Sub(last) > 15*time.Second || now.Unix()-last.Unix() > 15 {
		return errors.New("desktop monitoring gap exceeded 15s")
	}
	if next.Session != prev.Session || next.Metrics.Reconnects != prev.Metrics.Reconnects {
		return errors.New("desktop session changed during soak")
	}
	if next.Frames <= prev.Frames || next.Metrics.Full <= prev.Metrics.Full {
		return errors.New("desktop keyframes stalled")
	}
	if next.Metrics.Input.Count <= prev.Metrics.Input.Count || next.Metrics.Input.Count-prev.Metrics.Input.Count < 2 {
		return errors.New("desktop input delivery stalled")
	}
	return nil
}

func (p desktopProbe) transfer(ctx context.Context, session string) error {
	query := "?path=" + url.QueryEscape(`C:\Cove\files\`+session+".bin")
	var data [32]byte
	rand.Read(data[:])
	if _, err := p.request(ctx, "/file/push"+query, data[:]); err != nil {
		return err
	}
	got, err := p.request(ctx, "/file/pull"+query, nil)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, data[:]) {
		return errors.New("desktop file round trip mismatch")
	}
	return nil
}

func (p desktopProbe) monitor(ctx context.Context, duration time.Duration, vmDir string, sess *winqa.Session) (time.Duration, error) {
	pid, _, err := runnerRSS(ctx, vmDir)
	if err != nil {
		return 0, err
	}
	prev, err := p.status(ctx)
	if err != nil {
		return 0, err
	}
	start := time.Now()
	last := start
	var elapsed time.Duration
	var lastTransfer time.Time
	for {
		// An idle desktop sends heartbeats. Ask for a real frame so that
		// advancing control or heartbeat counters cannot mask a frozen image.
		if _, err := p.request(ctx, "/input", []byte("pointer:1,1,1\nkeyframe")); err != nil {
			return elapsed, err
		}
		select {
		case <-ctx.Done():
			return elapsed, ctx.Err()
		case <-time.After(5 * time.Second):
		}
		next, err := p.status(ctx)
		if err != nil {
			return elapsed, err
		}
		now := time.Now()
		if err := next.checkProgress(prev, last, now); err != nil {
			return elapsed, err
		}
		elapsed = now.Sub(start)
		prev, last = next, now
		if now.Sub(lastTransfer) >= 5*time.Minute || elapsed >= duration {
			if err := p.transfer(ctx, sess.ID); err != nil {
				return elapsed, err
			}
			runner, rss, err := runnerRSS(ctx, vmDir)
			if err != nil {
				return elapsed, err
			}
			if pid != runner {
				return elapsed, errors.New("VM runner changed during soak")
			}
			detail := fmt.Sprintf("frames=%d input=%d runner_rss_kib=%d", next.Frames, next.Metrics.Input.Count, rss)
			if err := sess.RecordTiming(winqa.TimingSample{Scenario: "sustained-desktop", Phase: "desktop-check", DurationMS: elapsed.Milliseconds(), OK: true, Detail: detail}); err != nil {
				return elapsed, err
			}
			lastTransfer = now
		}
		if elapsed >= duration {
			return elapsed, ctx.Err()
		}
	}
}

func runnerRSS(ctx context.Context, vmDir string) (int, int64, error) {
	data, err := os.ReadFile(filepath.Join(vmDir, "runtime.json"))
	if err != nil {
		return 0, 0, err
	}
	var rt struct{ PID int }
	if json.Unmarshal(data, &rt) != nil || rt.PID <= 0 {
		return 0, 0, errors.New("invalid VM runner PID")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(ctx, "/bin/ps", "-p", strconv.Itoa(rt.PID), "-o", "rss=").Output()
	if err != nil {
		return 0, 0, fmt.Errorf("sample VM runner RSS: %w", err)
	}
	rss, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || rss <= 0 {
		return 0, 0, errors.New("invalid VM runner RSS")
	}
	return rt.PID, rss, nil
}
