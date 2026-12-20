package main

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows/svc"
)

type testCaptureChild struct {
	id       uint32
	alive    atomic.Bool
	failStop atomic.Bool
	events   chan string
}

func (c *testCaptureChild) running() (bool, error) {
	alive := c.alive.Load()
	c.events <- fmt.Sprintf("running %d", c.id)
	return alive, nil
}

func (c *testCaptureChild) stop() error {
	fail := c.failStop.Load()
	c.events <- fmt.Sprintf("stop %d", c.id)
	if fail {
		return fmt.Errorf("stop failed")
	}
	return nil
}

func TestCaptureServiceTransitions(t *testing.T) {
	ticks := make(chan time.Time)
	requests := make(chan svc.ChangeRequest)
	changes := make(chan svc.Status, 4)
	events := make(chan string, 32)
	children := make(chan *testCaptureChild, 4)
	var session atomic.Uint32
	var failStart atomic.Bool
	s := &captureService{
		ticks:         ticks,
		activeSession: func() (uint32, error) { return session.Load(), nil },
		report:        func(message string) { events <- "report" },
		start: func(id uint32) (captureChild, error) {
			events <- fmt.Sprintf("start %d", id)
			if failStart.Load() {
				return nil, fmt.Errorf("start failed")
			}
			c := &testCaptureChild{id: id, events: events}
			c.alive.Store(true)
			children <- c
			return c, nil
		},
	}
	done := make(chan struct{})
	go func() { s.Execute(nil, requests, changes); close(done) }()
	defer func() {
		close(requests)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("service did not finish")
		}
	}()
	expect := func(want string) {
		t.Helper()
		select {
		case got := <-events:
			if got != want {
				t.Fatalf("event = %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("missing %q", want)
		}
	}
	tick := func() {
		t.Helper()
		select {
		case ticks <- time.Now():
		case <-time.After(2 * time.Second):
			t.Fatal("service did not accept tick")
		}
	}
	if status := <-changes; status.State != svc.StartPending {
		t.Fatal(status)
	}
	if status := <-changes; status.State != svc.Running {
		t.Fatal(status)
	}
	tick()
	expect("report")
	session.Store(1)
	failStart.Store(true)
	tick()
	expect("start 1")
	expect("report")
	failStart.Store(false)
	tick()
	expect("start 1")
	expect("report")
	first := <-children
	tick()
	expect("running 1")
	first.alive.Store(false)
	tick()
	expect("running 1")
	expect("stop 1")
	expect("start 1")
	second := <-children
	second.failStop.Store(true)
	session.Store(2)
	tick()
	expect("running 1")
	expect("stop 1")
	expect("report")
	tick()
	expect("running 1")
	expect("stop 1")
	second.failStop.Store(false)
	tick()
	expect("running 1")
	expect("stop 1")
	expect("start 2")
	expect("report")
	<-children
	session.Store(0)
	tick()
	expect("running 2")
	expect("stop 2")
	expect("report")
	session.Store(3)
	tick()
	expect("start 3")
	expect("report")
	<-children
	requests <- svc.ChangeRequest{Cmd: svc.Stop}
	if status := <-changes; status.State != svc.StopPending {
		t.Fatal(status)
	}
	expect("stop 3")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("service stop did not finish")
	}
}
