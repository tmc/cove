//go:build darwin

package main

import (
	"testing"

	"github.com/tmc/apple/x/mempressure"
)

func TestBalloonTargetForPressure(t *testing.T) {
	tests := []struct {
		name         string
		level        mempressure.Level
		configuredGB float64
		minGB        float64
		currentGB    float64
		shrunk       bool
		wantTarget   float64
		wantUpdate   bool
	}{
		{
			name:         "warn shrinks to 75 percent",
			level:        mempressure.Warn,
			configuredGB: 8,
			minGB:        1,
			currentGB:    8,
			wantTarget:   6,
			wantUpdate:   true,
		},
		{
			name:         "critical shrinks to 50 percent",
			level:        mempressure.Critical,
			configuredGB: 8,
			minGB:        1,
			currentGB:    6,
			wantTarget:   4,
			wantUpdate:   true,
		},
		{
			name:         "critical clamps to minimum",
			level:        mempressure.Critical,
			configuredGB: 4,
			minGB:        3,
			currentGB:    4,
			wantTarget:   3,
			wantUpdate:   true,
		},
		{
			name:         "warn does not grow already-smaller target",
			level:        mempressure.Warn,
			configuredGB: 8,
			minGB:        1,
			currentGB:    4,
			shrunk:       true,
			wantUpdate:   false,
		},
		{
			name:         "normal restores when previously shrunk",
			level:        mempressure.Normal,
			configuredGB: 8,
			minGB:        1,
			currentGB:    4,
			shrunk:       true,
			wantTarget:   8,
			wantUpdate:   true,
		},
		{
			name:         "normal no-op when not shrunk",
			level:        mempressure.Normal,
			configuredGB: 8,
			minGB:        1,
			currentGB:    8,
			shrunk:       false,
			wantUpdate:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := balloonTargetForPressure(tt.level, tt.configuredGB, tt.minGB, tt.currentGB, tt.shrunk)
			if ok != tt.wantUpdate {
				t.Fatalf("update = %v, want %v (target=%.2f)", ok, tt.wantUpdate, got)
			}
			if ok && got != tt.wantTarget {
				t.Fatalf("target = %.2f, want %.2f", got, tt.wantTarget)
			}
		})
	}
}

func TestMemPressureWatcherNotifyTransitions(t *testing.T) {
	var seen []mempressure.Level
	w := mempressure.NewWatcher(func(level mempressure.Level) {
		seen = append(seen, level)
	})
	defer w.Close()

	w.Notify(mempressure.Warn)
	w.Notify(mempressure.Critical)
	w.Notify(mempressure.Normal)

	if len(seen) != 3 || seen[0] != mempressure.Warn || seen[1] != mempressure.Critical || seen[2] != mempressure.Normal {
		t.Fatalf("seen = %v, want [warn critical normal]", seen)
	}
}
