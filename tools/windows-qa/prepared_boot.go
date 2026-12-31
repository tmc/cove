package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/tmc/cove/internal/winqa"
	"github.com/tmc/cove/internal/wintransport"
	"golang.org/x/sys/unix"
)

func (cfg config) validatePreparedBoot() error {
	if (cfg.bootVMDir != "") != cfg.bootVMDisposable {
		return errors.New("-boot-vm-dir requires explicit -boot-vm-disposable confirmation")
	}
	if cfg.bootVMDir == "" {
		return nil
	}
	if cfg.sourceDisk != "" || cfg.freshEFIPerCycle {
		return errors.New("-boot-vm-dir cannot be combined with -source-disk or -fresh-efi-per-cycle")
	}
	if cfg.bootTimeout <= 0 || cfg.shutdownTimeout <= 0 {
		return errors.New("prepared boot requires positive boot and shutdown timeouts")
	}
	return nil
}

// The caller owns both the clone and its receiver. Keep one pinned endpoint
// throughout the series, and only stop the runner started in this cycle.
type preparedDesktop struct {
	*harnessRunner
	desktopProbe
	token string
}

func (r *harnessRunner) preparedBoot() (*preparedDesktop, error) {
	if err := r.cfg.validatePreparedBoot(); err != nil {
		return nil, err
	}
	ep, err := wintransport.ReadEndpointConfig(wintransport.DisplayEndpointPath(r.cfg.bootVMDir))
	if err != nil {
		return nil, errors.New("prepared VM needs display-endpoint.json")
	}
	u, err := url.Parse(ep.URL)
	if err != nil || u.Port() == "" {
		return nil, errors.New("prepared display endpoint requires an explicit port")
	}
	client, err := ep.NewHTTPClient(&http.Transport{DisableKeepAlives: true})
	if err != nil {
		return nil, err
	}
	client.Timeout = 3 * time.Second
	return &preparedDesktop{r, desktopProbe{client, "https://127.0.0.1:" + u.Port()}, ep.Token}, nil
}

func checkPreparedOffline(ctx context.Context, dir string) error {
	disk := filepath.Join(dir, "windows-disk.img")
	for _, base := range []string{"windows-disk.img", "run.lock", "efi.nvram", "efi.nvram.disk"} {
		name := filepath.Join(dir, base)
		info, err := os.Lstat(name)
		if os.IsNotExist(err) && strings.HasPrefix(base, "efi.") {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
			return fmt.Errorf("expected regular unshared file %s", name)
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, "run.lock"), os.O_RDWR|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("prepared VM lock unavailable: %w", err)
	}
	return winqa.CheckFileOffline(ctx, disk)
}

func (d *preparedDesktop) snapshot(ctx context.Context) (desktopStatus, error) {
	var s desktopStatus
	body, err := d.request(ctx, "/status", nil)
	if err != nil {
		return s, err
	}
	if json.Unmarshal(body, &s) != nil || s.State == "" {
		return s, errors.New("invalid receiver status")
	}
	return s, nil
}

func freshDesktop(before, next desktopStatus) bool {
	return next.State == "connected" && next.Width == 1920 && next.Height == 1080 &&
		next.Session != "" && next.Session != before.Session &&
		next.Frames > before.Frames && next.Metrics.Full > before.Metrics.Full
}

func (d *preparedDesktop) waitDesktop(ctx context.Context, before desktopStatus) error {
	var challenge desktopStatus
	var sent time.Time
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		next, err := d.snapshot(ctx)
		if err != nil {
			return err
		}
		if !sent.IsZero() {
			if next.State != "connected" || next.Session != challenge.Session || next.Width != 1920 || next.Height != 1080 {
				return errors.New("desktop changed during input check")
			}
			if next.checkProgress(challenge, sent, time.Now()) == nil {
				return nil
			}
			if time.Since(sent) > 15*time.Second {
				return errors.New("desktop input or keyframe stalled")
			}
			continue
		}
		if !freshDesktop(before, next) {
			continue
		}
		if _, err := d.request(ctx, "/input", []byte("pointer:1,1,1\nkeyframe")); err != nil {
			return err
		}
		challenge, sent = next, time.Now()
	}
}

func (d *preparedDesktop) cycle(ctx context.Context, bin, dir string, cycle int) (int64, string, []string, error) {
	dur, detail, err := d.boot(ctx, bin, dir, cycle)
	var secrets []string
	if cycle == 1 {
		secrets = []string{d.token}
	}
	return dur, detail, secrets, wintransport.RedactError(err, d.token)
}

func (d *preparedDesktop) boot(ctx context.Context, bin, dir string, cycle int) (int64, string, error) {
	if err := checkPreparedOffline(ctx, dir); err != nil {
		return 0, "", err
	}
	before, err := winqa.SnapshotEFI(dir)
	if err != nil {
		return 0, "", err
	}
	mode, err := validateEFIBeforeCycle(cycle, false, before)
	if err != nil {
		return 0, "", err
	}
	baseline, err := d.snapshot(ctx)
	if err != nil {
		return 0, "", err
	}
	log, err := os.OpenFile(filepath.Join(d.sess.LogsDir, fmt.Sprintf("prepared-%03d.log", cycle)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return 0, "", err
	}
	defer log.Close()
	cmd := exec.Command(bin, "run", "-vm-dir", dir, "-windows", "-windows-backend", "vz", "-headless", "-clipboard=false", "-network", "nat", "-display", "1920x1080", "-cpu", "4", "-memory", "8")
	cmd.Stdout, cmd.Stderr = log, log
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 0, "", err
	}
	d.sess.TrackPID(cmd.Process.Pid)
	defer d.sess.UntrackPID(cmd.Process.Pid)
	ready, cancel := context.WithTimeout(ctx, d.cfg.bootTimeout)
	defer cancel()
	exited := false
	done := make(chan error, 1)
	go func() {
		done <- cmd.Wait()
		cancel()
	}()
	defer func() {
		if !exited {
			stopProcessBounded(cmd.Process, done, 5*time.Second)
		}
	}()
	err = d.waitDesktop(ready, baseline)
	ms := time.Since(start).Milliseconds()
	if err != nil {
		return ms, "", fmt.Errorf("desktop unavailable: %w", err)
	}
	pid, _, err := runnerRSS(ready, dir)
	if err != nil || pid != cmd.Process.Pid {
		return ms, "", errors.New("cannot confirm prepared VM runner identity")
	}
	stopStart := time.Now()
	stopCtx, stopCancel := context.WithTimeout(ctx, d.cfg.shutdownTimeout+stopRequestBudget)
	defer stopCancel()
	// -vm-dir is a global flag. This also resolves relocated control sockets.
	output, err := exec.CommandContext(stopCtx, bin, "-vm-dir", dir, "ctl", "request-stop", "--wait", d.cfg.shutdownTimeout.String()).CombinedOutput()
	if err != nil {
		return ms, "", fmt.Errorf("request-stop --wait: %w", err)
	}
	if !strings.Contains(string(output), "VM state: stopped") {
		return ms, "", errors.New("shutdown not confirmed")
	}
	select {
	case <-stopCtx.Done():
		return ms, "", stopCtx.Err()
	case err := <-done:
		exited = true
		if err != nil {
			return ms, "", fmt.Errorf("runner exit: %w", err)
		}
	}
	if err := checkPreparedOffline(ctx, dir); err != nil {
		return ms, "", err
	}
	after, err := winqa.SnapshotEFI(dir)
	if err != nil {
		return ms, "", err
	}
	if err := validateEFIAfterCycle(cycle, before, after); err != nil {
		return ms, "", err
	}
	err = d.sess.RecordTiming(winqa.TimingSample{Scenario: "cold-boot", Phase: "request-stop", Cycle: cycle, DurationMS: time.Since(stopStart).Milliseconds(), OK: true, Detail: "graceful=true"})
	return ms, "efi=" + mode + " 1920x1080 input and keyframe delivered", err
}
