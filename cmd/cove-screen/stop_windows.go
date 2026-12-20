package main

import (
	"context"
	"fmt"

	"golang.org/x/sys/windows"
)

type agentStopEvent struct{ handle windows.Handle }

func openAgentStopEvent(name string) (*agentStopEvent, error) {
	if name == "" {
		return &agentStopEvent{}, nil
	}
	encoded, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, fmt.Errorf("encode agent stop event: %w", err)
	}
	h, err := windows.OpenEvent(windows.SYNCHRONIZE, false, encoded)
	if err != nil {
		return nil, fmt.Errorf("open agent stop event: %w", err)
	}
	return &agentStopEvent{handle: h}, nil
}

func (e *agentStopEvent) requested() (bool, error) {
	if e.handle == 0 {
		return false, nil
	}
	state, err := windows.WaitForSingleObject(e.handle, 0)
	if err != nil {
		return false, fmt.Errorf("query agent stop event: %w", err)
	}
	switch state {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	default:
		return false, fmt.Errorf("unexpected agent stop event state %d", state)
	}
}

func (e *agentStopEvent) watch(ctx context.Context, cancel context.CancelFunc, onErr func(error)) {
	if e.handle == 0 {
		return
	}
	go func() {
		for {
			if ctx.Err() != nil {
				return
			}
			state, err := windows.WaitForSingleObject(e.handle, 100)
			if err != nil {
				if onErr != nil {
					onErr(fmt.Errorf("wait agent stop event: %w", err))
				}
				cancel()
				return
			}
			if state == windows.WAIT_OBJECT_0 {
				cancel()
				return
			}
			if state != uint32(windows.WAIT_TIMEOUT) {
				if onErr != nil {
					onErr(fmt.Errorf("unexpected agent stop event state %d", state))
				}
				cancel()
				return
			}
		}
	}()
}

func (e *agentStopEvent) close() error {
	if e.handle == 0 {
		return nil
	}
	h := e.handle
	e.handle = 0
	return windows.CloseHandle(h)
}
