package main

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tmc/apple/x/fswatch"
)

// vmDirWatcher watches a VM directory and its parent for any
// remove/rename/create events while an install is in flight, logging
// each event with a Go stack trace so we can pinpoint which caller
// produced it. Used to diagnose blockers-next.md #1: vmDir disappears
// between MkdirAll and stopVMAndInject on a fresh install.
//
// The watcher attaches to the parent directory via macOS FSEvents
// (recursive, file-level events), which covers both vmDir itself
// (rmdir/rename) and children inside vmDir (disk.img unlink, aux.img rename).
type vmDirWatcher struct {
	w      *fswatch.Watcher
	cancel context.CancelFunc
	vmDir  string
	parent string
	stopCh chan struct{}
	wg     sync.WaitGroup
	once   sync.Once
}

// startVMDirWatcher begins watching vmDir and its parent. It returns a
// non-nil watcher even if attaching fails (so the caller can always defer
// Stop), and never blocks. Events fire as vzlog lines in the same stream as
// the existing install instrumentation.
func startVMDirWatcher(vmDir string) *vmDirWatcher {
	parent := filepath.Dir(vmDir)
	ctx, cancel := context.WithCancel(context.Background())
	v := &vmDirWatcher{
		cancel: cancel,
		vmDir:  vmDir,
		parent: parent,
		stopCh: make(chan struct{}),
	}
	w, err := fswatch.Watch(ctx, []string{parent}, fswatch.Options{
		FileEvents: true,
		Latency:    50 * time.Millisecond,
	})
	if err != nil {
		cancel()
		vzlog("vmDirWatcher: fswatch.Watch failed: %v", err)
		return v
	}
	v.w = w
	vzlog("vmDirWatcher: watching %q (for %q)", parent, vmDir)

	v.wg.Add(1)
	go v.run()
	return v
}

func (v *vmDirWatcher) run() {
	defer v.wg.Done()
	if v.w == nil {
		return
	}
	for {
		select {
		case <-v.stopCh:
			return
		case batch, ok := <-v.w.Events():
			if !ok {
				return
			}
			for _, ev := range batch {
				v.logEvent(ev)
			}
		}
	}
}

// logEvent records a single event with the operation, path, and a
// truncated Go stack trace from the watcher goroutine.
func (v *vmDirWatcher) logEvent(ev fswatch.Event) {
	r, err := filepath.Rel(v.vmDir, ev.Path)
	if err != nil || !filepath.IsLocal(r) {
		return
	}
	rel := ev.Path
	if r, err := filepath.Rel(v.parent, ev.Path); err == nil {
		rel = r
	}
	op := ev.Flags.String()
	// Highlight the bug-relevant ops: Removed / Renamed of the vmDir or
	// its disk.img. Other events still log but with less alarm.
	target := ev.Path
	flag := ""
	if sameCleanPath(target, v.vmDir) || strings.HasSuffix(target, string(filepath.Separator)+"disk.img") {
		flag = " [CRITICAL]"
	}
	vzlog("vmDirWatcher: event op=%s path=%q rel=%q%s", op, ev.Path, rel, flag)
	if ev.Flags.Has(fswatch.Removed) || ev.Flags.Has(fswatch.Renamed) {
		buf := make([]byte, 4096)
		n := runtime.Stack(buf, false)
		stack := string(buf[:n])
		lines := strings.Split(stack, "\n")
		var keep []string
		for _, ln := range lines {
			if strings.Contains(ln, "vz-macos") || strings.Contains(ln, "tmc/cove") {
				keep = append(keep, ln)
			}
		}
		if len(keep) > 0 {
			vzlog("vmDirWatcher: watcher-goroutine stack:\n%s", strings.Join(keep, "\n"))
		}
	}
}

// Stop terminates the watcher goroutine and closes the underlying
// fswatch watcher. Safe to call multiple times.
func (v *vmDirWatcher) Stop() {
	v.once.Do(func() {
		close(v.stopCh)
		if v.cancel != nil {
			v.cancel()
		}
		if v.w != nil {
			_ = v.w.Close()
		}
		v.wg.Wait()
		vzlog("vmDirWatcher: stopped")
	})
}
