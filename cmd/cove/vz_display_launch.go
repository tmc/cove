package main

import (
	"context"
	"errors"
	"sync"
)

func runVZDisplayAndVM(runVM func() error, runDisplay func(context.Context, func()) error) error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	started := make(chan struct{})
	var once sync.Once
	ready := func() {
		once.Do(func() {
			close(started)
			go func() {
				done <- runVM()
				cancel()
			}()
		})
	}
	displayErr := runDisplay(ctx, ready)
	select {
	case <-started:
		return errors.Join(displayErr, waitVZDisplayVM(done))
	default:
		return displayErr
	}
}

func waitVZDisplayVM(done <-chan error) error {
	if !onUIThread() {
		return <-done
	}
	var err error
	runAppEventLoopUntil(getSharedApp(), func() bool {
		select {
		case err = <-done:
			return true
		default:
			return false
		}
	})
	return err
}
