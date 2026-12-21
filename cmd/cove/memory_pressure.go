//go:build darwin

// memory_pressure.go - Automatic VM memory balloon adjustment on host memory pressure.
//
// Listens to macOS DISPATCH_SOURCE_TYPE_MEMORYPRESSURE notifications via
// github.com/tmc/apple/x/mempressure and adjusts the VM's Virtio memory
// balloon target:
//   - Warn:     shrink to 75% of configured memory (floored at balloon minimum)
//   - Critical: shrink to 50% of configured memory (floored at balloon minimum)
//   - Normal:   restore to 100% of configured memory if previously shrunk
//
// Set COVE_DISABLE_MEMPRESSURE_BALLOON=1 to opt out.

package main

import (
	"context"
	"log/slog"
	"os"
	"sync"

	"github.com/tmc/apple/x/mempressure"
)

const disableMemPressureBalloonEnv = "COVE_DISABLE_MEMPRESSURE_BALLOON"

// balloonTargetForPressure computes the next balloon target size in GB for a
// host memory-pressure level. It returns (targetGB, true) only when the target
// should be updated.
func balloonTargetForPressure(level mempressure.Level, configuredGB, minGB, currentGB float64, shrunk bool) (float64, bool) {
	if configuredGB <= 0 {
		return 0, false
	}
	clamp := func(v float64) float64 {
		if minGB > 0 && v < minGB {
			v = minGB
		}
		if v > configuredGB {
			v = configuredGB
		}
		return v
	}
	switch level {
	case mempressure.Warn:
		target := clamp(configuredGB * 0.75)
		if currentGB > 0 && target >= currentGB {
			return 0, false
		}
		return target, true
	case mempressure.Critical:
		target := clamp(configuredGB * 0.50)
		if currentGB > 0 && target >= currentGB {
			return 0, false
		}
		return target, true
	case mempressure.Normal:
		if !shrunk {
			return 0, false
		}
		target := configuredGB
		if currentGB > 0 && currentGB >= target {
			return 0, false
		}
		return target, true
	default:
		return 0, false
	}
}

func (s *ControlServer) monitorHostMemoryPressure(ctx context.Context) {
	if os.Getenv(disableMemPressureBalloonEnv) == "1" {
		return
	}
	s.mu.Lock()
	vm := s.vm
	queue := s.vmQueue
	vmDirectory := s.effectiveVMDir()
	s.mu.Unlock()
	if vm.ID == 0 || queue.Handle() == 0 {
		return
	}

	var (
		mu     sync.Mutex
		shrunk bool
	)
	watcher := mempressure.NewWatcher(func(level mempressure.Level) {
		if ctx.Err() != nil {
			return
		}
		info, err := getMemoryInfo(vm, queue, vmDirectory)
		if err != nil || !info.GetHasBalloon() {
			return
		}
		mu.Lock()
		wasShrunk := shrunk
		mu.Unlock()

		minGB := float64(info.GetMinimumAllowedMb()) / 1024.0
		targetGB, update := balloonTargetForPressure(level, info.GetConfiguredGb(), minGB, info.GetTargetGb(), wasShrunk)
		if !update {
			return
		}
		if err := setMemoryTarget(vm, queue, vmDirectory, targetGB); err != nil {
			slog.Debug("mempressure: adjust balloon failed", "level", level.String(), "target_gb", targetGB, "error", err)
			return
		}
		mu.Lock()
		shrunk = level != mempressure.Normal
		mu.Unlock()
		slog.Info("mempressure: adjusted VM memory balloon", "level", level.String(), "target_gb", targetGB)
	})
	defer watcher.Close()

	<-ctx.Done()
}
