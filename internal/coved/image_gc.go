package coved

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	runmetrics "github.com/tmc/cove/internal/metrics"
	"golang.org/x/sys/unix"
)

const imageLockFile = ".image.lock"

const DefaultImageGCInterval = time.Hour

type ImageGCStats struct {
	ManifestsScanned int
	ManifestsRemoved int
	BytesFreed       int64
	DurationMS       int64
	Skipped          bool
}

type ImageGCScheduler struct {
	Interval    time.Duration
	HomeDir     string
	MetricsPath string
	Logger      *slog.Logger
	Now         func() time.Time
	Bus         *EventBus

	mu       sync.Mutex
	stats    ImageGCStats
	last     time.Time
	runs     int64
	bytes    int64
	duration int64
	skips    int64
}

func (s *ImageGCScheduler) DurationTotalMS() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.duration
}

// Skips returns the cumulative count of RunOnce invocations that
// returned without doing work because a peer process held the lock.
func (s *ImageGCScheduler) Skips() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.skips
}

func NewImageGCScheduler(home string, logger *slog.Logger) *ImageGCScheduler {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return &ImageGCScheduler{
		Interval:    DefaultImageGCInterval,
		HomeDir:     home,
		MetricsPath: filepath.Join(home, ".vz", "metrics.jsonl"),
		Logger:      logger,
		Now:         time.Now,
	}
}

func (s *ImageGCScheduler) RunScheduledImageGC(ctx context.Context) {
	interval := s.Interval
	if interval <= 0 {
		interval = DefaultImageGCInterval
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			if _, err := s.RunOnce(ctx); err != nil && s.Logger != nil {
				s.Logger.Debug("scheduled image gc", slog.Any("err", err))
			}
			timer.Reset(interval)
		}
	}
}

func (s *ImageGCScheduler) RunOnce(ctx context.Context) (ImageGCStats, error) {
	if err := ctx.Err(); err != nil {
		return ImageGCStats{}, err
	}
	start := s.now()
	stats, err := s.runOnceLocked(ctx)
	stats.DurationMS = time.Since(start).Milliseconds()
	if emitErr := s.emit(ctx, start, stats, err); emitErr != nil && err == nil {
		err = emitErr
	}
	s.record(stats)
	return stats, err
}

func (s *ImageGCScheduler) Stats() (ImageGCStats, time.Time, int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats, s.last, s.runs, s.bytes
}

func (s *ImageGCScheduler) runOnceLocked(ctx context.Context) (ImageGCStats, error) {
	lock, err := s.acquireLock()
	if err != nil {
		if os.IsExist(err) {
			return ImageGCStats{Skipped: true}, nil
		}
		return ImageGCStats{}, err
	}
	defer lock()

	refs, err := s.referencedImages()
	if err != nil {
		return ImageGCStats{}, err
	}
	images, err := s.listImages()
	if err != nil {
		return ImageGCStats{}, err
	}
	var stats ImageGCStats
	stats.ManifestsScanned = len(images)
	for _, img := range images {
		if refs[img.ref] {
			continue
		}
		// Take per-image flock and re-read the live-fork set under it.
		// Closes R2+R3 in docs/research/image-gc-race-audit-2026-05-08.md:
		// without this, the refs read at the top of the sweep is stale
		// by the time we delete, so a fork-from racing into existence
		// during the sweep would be silently destroyed.
		release, err := tryAcquireImageLock(img.path)
		if err != nil {
			if s.Logger != nil {
				s.Logger.Debug("image busy, skipping", slog.String("path", img.path), slog.Any("err", err))
			}
			continue
		}
		recheck, err := s.referencedImages()
		if err != nil {
			release()
			if s.Logger != nil {
				s.Logger.Debug("recheck refs", slog.Any("err", err))
			}
			continue
		}
		if recheck[img.ref] {
			release()
			continue
		}
		size := dirSize(img.path)
		if err := os.RemoveAll(img.path); err != nil {
			release()
			if s.Logger != nil {
				s.Logger.Debug("remove image", slog.String("path", img.path), slog.Any("err", err))
			}
			continue
		}
		release()
		stats.ManifestsRemoved++
		stats.BytesFreed += size
	}
	return stats, nil
}

// tryAcquireImageLock takes a non-blocking exclusive flock on
// <imageDir>/.image.lock. The release function closes the descriptor,
// dropping the lock. Mirrors the main package's TryAcquireImageLock —
// duplicated here to avoid pulling the cmd package into internal/coved.
func tryAcquireImageLock(imageDir string) (func(), error) {
	path := filepath.Join(imageDir, imageLockFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

func (s *ImageGCScheduler) emit(ctx context.Context, started time.Time, stats ImageGCStats, runErr error) error {
	status := "ok"
	if stats.Skipped {
		status = "skipped"
	} else if runErr != nil {
		status = "error"
	}
	extra := map[string]any{
		"manifests_scanned": stats.ManifestsScanned,
		"manifests_removed": stats.ManifestsRemoved,
		"bytes_freed":       stats.BytesFreed,
		"duration_ms":       stats.DurationMS,
	}
	if runErr != nil {
		extra["reason"] = runErr.Error()
	}
	event := runmetrics.Event{
		Timestamp:  started.UTC().Format(time.RFC3339Nano),
		EventType:  "image.gc.run",
		DurationMS: stats.DurationMS,
		Status:     status,
		Extra:      extra,
	}
	if s.Bus != nil {
		s.Bus.Publish(ctx, event)
		return nil
	}
	path := s.MetricsPath
	if path == "" {
		path = filepath.Join(s.home(), ".vz", "metrics.jsonl")
	}
	sink, err := runmetrics.NewJSONLSink(path)
	if err != nil {
		return err
	}
	defer sink.Close()
	return sink.Emit(ctx, event)
}

func (s *ImageGCScheduler) record(stats ImageGCStats) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stats = stats
	s.last = s.now()
	s.runs++
	s.bytes += stats.BytesFreed
	s.duration += stats.DurationMS
	if stats.Skipped {
		s.skips++
	}
}

func (s *ImageGCScheduler) acquireLock() (func(), error) {
	path := filepath.Join(s.home(), ".vz", "image-gc.lock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	// Stage our claim in a unique tmp file, then publish via link(2).
	// link is atomic and fails with EEXIST if the target exists, so at
	// most one concurrent caller can publish over a freshly broken
	// stale lock.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".image-gc.lock.*")
	if err != nil {
		return nil, err
	}
	if _, err := fmt.Fprintf(tmp, "%d\n", os.Getpid()); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return nil, err
	}
	defer os.Remove(tmp.Name())
	for attempt := 0; attempt < 2; attempt++ {
		if err := os.Link(tmp.Name(), path); err == nil {
			return func() { _ = os.Remove(path) }, nil
		} else if !os.IsExist(err) || attempt > 0 {
			return nil, err
		}
		// Serialize stale-lock removal on the old inode. Otherwise two
		// contenders can both check it before one unlinks the other's claim.
		old, err := os.Open(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		defer old.Close()
		if err := unix.Flock(int(old.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			if err == unix.EWOULDBLOCK {
				return nil, os.ErrExist
			}
			return nil, err
		}
		before, err := old.Stat()
		if err != nil {
			return nil, err
		}
		if !staleLock(path) {
			return nil, os.ErrExist
		}
		after, statErr := os.Stat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return nil, statErr
		}
		if !os.SameFile(before, after) {
			return nil, os.ErrExist
		}
		// Stale: prior holder is dead. Break and retry exactly once.
		if rmErr := os.Remove(path); rmErr != nil && !os.IsNotExist(rmErr) {
			return nil, rmErr
		}
	}
	return nil, os.ErrExist
}

// staleLock reports whether the lock file at path was written by a
// process that is no longer alive. An unreadable or unparseable lock
// file is treated as live so a foreign writer is never broken.
func staleLock(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	switch err := syscall.Kill(pid, 0); err {
	case nil, syscall.EPERM:
		return false
	case syscall.ESRCH:
		return true
	default:
		return false
	}
}

type localImage struct {
	ref  string
	path string
}

func (s *ImageGCScheduler) listImages() ([]localImage, error) {
	root := filepath.Join(s.home(), ".vz", "images")
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []localImage
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d == nil || !d.IsDir() || path == root {
			return nil
		}
		if _, err := os.Stat(filepath.Join(path, "manifest.json")); err != nil {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) < 2 {
			return nil
		}
		ref := strings.Join(parts[:len(parts)-1], "/") + ":" + parts[len(parts)-1]
		out = append(out, localImage{ref: ref, path: path})
		return filepath.SkipDir
	})
	return out, err
}

func (s *ImageGCScheduler) referencedImages() (map[string]bool, error) {
	root := filepath.Join(s.home(), ".vz", "vms")
	refs := make(map[string]bool)
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return refs, nil
		}
		return nil, err
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, entry.Name(), "config.json"))
		if err != nil {
			continue
		}
		var cfg struct {
			ParentImage string `json:"parentImage"`
		}
		if json.Unmarshal(data, &cfg) == nil && cfg.ParentImage != "" {
			refs[cfg.ParentImage] = true
		}
	}
	return refs, nil
}

func (s *ImageGCScheduler) home() string {
	if s.HomeDir != "" {
		return s.HomeDir
	}
	home, _ := os.UserHomeDir()
	return home
}

func (s *ImageGCScheduler) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
