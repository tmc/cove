package main

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVZLaunchDisplayFailureDoesNotStartVM(t *testing.T) {
	var started atomic.Bool
	want := errors.New("listener unavailable")
	err := runVZDisplayAndVM(func() error { started.Store(true); return nil }, func(context.Context, func()) error { return want })
	if !errors.Is(err, want) || started.Load() {
		t.Fatalf("error = %v, started = %v", err, started.Load())
	}
}

func TestVZLaunchReturnsVMResult(t *testing.T) {
	for _, want := range []error{nil, errors.New("VM startup failed")} {
		var count atomic.Int32
		var listening atomic.Bool
		err := runVZDisplayAndVM(func() error {
			count.Add(1)
			if !listening.Load() {
				t.Error("VM started before listener")
			}
			return want
		}, func(ctx context.Context, ready func()) error {
			listening.Store(true)
			ready()
			ready()
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
				return errors.New("VM did not finish")
			}
		})
		if !errors.Is(err, want) || count.Load() != 1 {
			t.Fatalf("error = %v, calls = %d", err, count.Load())
		}
	}
}

func TestVZLaunchOccupiedListener(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var started atomic.Bool
	err = runVZDisplayAndVM(func() error { started.Store(true); return nil }, func(ctx context.Context, ready func()) error {
		return runWindowsVZDisplayWindow(ctx, t.TempDir(), "test", listener.Addr().String(), strings.Repeat("a", 32), time.Second,
			func(s *vzDisplayServer) { s.onReady = ready })
	})
	if err == nil || !strings.Contains(err.Error(), "port already in use") || started.Load() {
		t.Fatalf("error = %v, VM started = %v", err, started.Load())
	}
}
