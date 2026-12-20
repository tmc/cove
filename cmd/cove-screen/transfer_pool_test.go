package main

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestTransferPoolBoundsAndBackpressure(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pool := newTransferPool(ctx, 2, 2)

	started := make(chan struct{}, 2)
	release := make(chan struct{})
	var running atomic.Int32
	var maxRunning atomic.Int32

	job := func(jobCtx context.Context) {
		cur := running.Add(1)
		for {
			prev := maxRunning.Load()
			if cur <= prev || maxRunning.CompareAndSwap(prev, cur) {
				break
			}
		}
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-jobCtx.Done():
		}
		running.Add(-1)
	}

	// Fill both workers.
	for range 2 {
		if !pool.submit(job) {
			t.Fatal("failed to submit active worker job")
		}
	}
	for range 2 {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker did not start")
		}
	}

	// Fill the 2-slot queue.
	for range 2 {
		if !pool.submit(job) {
			t.Fatal("failed to submit queued job")
		}
	}

	// Next submit must be rejected via backpressure.
	if pool.submit(job) {
		t.Fatal("pool accepted job beyond queue capacity")
	}

	if got := maxRunning.Load(); got > 2 {
		t.Fatalf("concurrent workers = %d, want <= 2", got)
	}

	close(release)
	cancel()
	done := make(chan struct{})
	go func() {
		pool.wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("pool did not shut down after context cancellation")
	}

	if pool.submit(job) {
		t.Fatal("pool accepted job after cancellation")
	}
}

func TestTransferPoolCancelsInFlight(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	pool := newTransferPool(ctx, 2, 4)

	started := make(chan struct{})
	var canceled atomic.Bool
	if !pool.submit(func(jobCtx context.Context) {
		close(started)
		<-jobCtx.Done()
		canceled.Store(true)
	}) {
		t.Fatal("failed to submit job")
	}

	<-started
	cancel()
	pool.wait()

	if !canceled.Load() {
		t.Fatal("in-flight job did not observe context cancellation")
	}
}
