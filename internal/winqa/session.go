package winqa

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

type Session struct {
	ID          string
	ArtifactDir string
	LogsDir     string
	ScreensDir  string

	mu       sync.Mutex
	manifest SessionManifest
	usedPort map[int]struct{}
}

func NewSession(baseDir string, host HostInfo) (*Session, error) {
	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return nil, fmt.Errorf("session id: %w", err)
	}
	now := time.Now().UTC()
	id := fmt.Sprintf("winqa-%s-%s", now.Format("20060102T150405Z"), hex.EncodeToString(rnd[:]))
	artDir := filepath.Join(baseDir, id)
	logsDir := filepath.Join(artDir, "logs")
	screensDir := filepath.Join(artDir, "screenshots")
	for _, d := range []string{artDir, logsDir, screensDir} {
		if err := os.MkdirAll(d, 0700); err != nil {
			return nil, fmt.Errorf("create session dir %q: %w", d, err)
		}
	}
	s := &Session{
		ID:          id,
		ArtifactDir: artDir,
		LogsDir:     logsDir,
		ScreensDir:  screensDir,
		manifest: SessionManifest{
			SessionID:   id,
			StartedAt:   now,
			ArtifactDir: artDir,
			Host:        host,
		},
		usedPort: make(map[int]struct{}),
	}
	if err := s.writeManifestLocked(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Session) AllocatePort() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for range 32 {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return 0, fmt.Errorf("allocate tcp port: %w", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		if _, exists := s.usedPort[port]; exists {
			continue
		}
		s.usedPort[port] = struct{}{}
		s.manifest.Ports = append(s.manifest.Ports, port)
		_ = s.writeManifestLocked()
		return port, nil
	}
	return 0, fmt.Errorf("could not allocate distinct tcp port")
}

func (s *Session) TrackPID(pid int) {
	if pid <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.manifest.PIDs = append(s.manifest.PIDs, pid)
	_ = s.writeManifestLocked()
}

func (s *Session) TrackMount(mountPoint string) {
	if mountPoint == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.manifest.Mounts = append(s.manifest.Mounts, mountPoint)
	_ = s.writeManifestLocked()
}

func (s *Session) TrackDisposablePath(path string) {
	if path == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.manifest.Paths = append(s.manifest.Paths, path)
	_ = s.writeManifestLocked()
}

func (s *Session) RecordTiming(sample TimingSample) error {
	if sample.Timestamp.IsZero() {
		sample.Timestamp = time.Now().UTC()
	}
	if sample.SessionID == "" {
		sample.SessionID = s.ID
	}
	line, err := json.Marshal(sample)
	if err != nil {
		return fmt.Errorf("marshal timing: %w", err)
	}
	line = append(line, '\n')
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.OpenFile(filepath.Join(s.ArtifactDir, "timings.jsonl"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return fmt.Errorf("open timings.jsonl: %w", err)
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("write timings.jsonl: %w", err)
	}
	return nil
}

func (s *Session) SaveReport(report Report) error {
	if report.SessionID == "" {
		report.SessionID = s.ID
	}
	if report.GeneratedAt.IsZero() {
		report.GeneratedAt = time.Now().UTC()
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal report: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(s.ArtifactDir, "gates.json"), raw, 0600); err != nil {
		return fmt.Errorf("write gates.json: %w", err)
	}
	md := FormatMarkdown(report)
	if err := os.WriteFile(filepath.Join(s.ArtifactDir, "report.md"), []byte(md), 0600); err != nil {
		return fmt.Errorf("write report.md: %w", err)
	}
	return nil
}

// Cleanup terminates only PIDs, mounts, and disposable paths registered in this session.
func (s *Session) Cleanup() error {
	s.mu.Lock()
	pids := append([]int(nil), s.manifest.PIDs...)
	mounts := append([]string(nil), s.manifest.Mounts...)
	paths := append([]string(nil), s.manifest.Paths...)
	s.mu.Unlock()

	var firstErr error
	for i := len(pids) - 1; i >= 0; i-- {
		pid := pids[i]
		if err := syscall.Kill(pid, syscall.SIGTERM); err != nil && err != syscall.ESRCH {
			if firstErr == nil {
				firstErr = fmt.Errorf("sigterm pid %d: %w", pid, err)
			}
		}
	}
	for i := len(mounts) - 1; i >= 0; i-- {
		mp := mounts[i]
		if _, err := os.Stat(mp); err == nil {
			_ = exec.Command("hdiutil", "detach", mp).Run()
		}
	}
	for i := len(paths) - 1; i >= 0; i-- {
		p := paths[i]
		if err := os.RemoveAll(p); err != nil && !os.IsNotExist(err) {
			if firstErr == nil {
				firstErr = fmt.Errorf("remove disposable path %q: %w", p, err)
			}
		}
	}
	return firstErr
}

func (s *Session) writeManifestLocked() error {
	raw, err := json.MarshalIndent(s.manifest, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal manifest: %w", err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(s.ArtifactDir, "session.json"), raw, 0600); err != nil {
		return fmt.Errorf("write session.json: %w", err)
	}
	return nil
}
