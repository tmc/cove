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
	var once sync.Once
	ready := func() {
		once.Do(func() {
			go func() {
				done <- runVM()
				cancel()
			}()
		})
	}
	displayErr := runDisplay(ctx, ready)
	select {
	case vmErr := <-done:
		return errors.Join(displayErr, vmErr)
	default:
		return displayErr
	}
}
