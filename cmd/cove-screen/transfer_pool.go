package main

import (
	"context"
	"sync"
)

const (
	maxConcurrentTransfers = 4
	maxQueuedTransfers     = 16
)

type transferPool struct {
	ctx  context.Context
	jobs chan func(context.Context)
	wg   sync.WaitGroup
}

func newTransferPool(ctx context.Context, workers, queueSize int) *transferPool {
	if workers < 1 {
		workers = 1
	}
	if queueSize < 0 {
		queueSize = 0
	}
	p := &transferPool{
		ctx:  ctx,
		jobs: make(chan func(context.Context), queueSize),
	}
	for range workers {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case fn, ok := <-p.jobs:
					if !ok || ctx.Err() != nil {
						return
					}
					fn(ctx)
				}
			}
		}()
	}
	return p
}

func (p *transferPool) submit(fn func(context.Context)) bool {
	if p == nil || p.ctx.Err() != nil {
		return false
	}
	select {
	case <-p.ctx.Done():
		return false
	case p.jobs <- fn:
		return true
	default:
		return false
	}
}

func (p *transferPool) wait() {
	if p == nil {
		return
	}
	p.wg.Wait()
}
