package main

import (
	"fmt"
	"os"
	"time"

	"github.com/tmc/cove/internal/wintransport"
)

// Each retry loop owns its own limiter so clipboard errors cannot hide a
// display failure. Never pass clipboard contents or input commands here.
type retryLog struct {
	file *os.File
	next time.Time
}

func (l *retryLog) report(stage string, err error) {
	now := time.Now()
	if err == nil || now.Before(l.next) {
		return
	}
	l.next = now.Add(30 * time.Second)
	fmt.Fprintf(l.file, "%s: %v\n", stage, wintransport.RedactError(err))
	l.file.Sync()
}
