package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"testing"
	"time"
)

func TestAgentMutexLifetime(t *testing.T) {
	name := fmt.Sprintf("Local\\CoveScreenTest-日本語-%d-%d", os.Getpid(), time.Now().UnixNano())
	h, err := acquireAgentMutex(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if h != 0 {
			syscall.CloseHandle(h)
		}
	})
	duplicate, err := acquireAgentMutex(name)
	if duplicate != 0 {
		syscall.CloseHandle(duplicate)
		t.Fatal("duplicate acquired mutex")
	}
	if !errors.Is(err, syscall.Errno(183)) {
		t.Fatalf("duplicate error = %v", err)
	}
	if err := syscall.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	h = 0
	h, err = acquireAgentMutex(name)
	if err != nil {
		t.Fatalf("reacquire after close: %v", err)
	}
}

func TestAgentMutexInvalidName(t *testing.T) {
	if h, err := acquireAgentMutex("invalid\x00name"); err == nil || h != 0 {
		t.Fatalf("handle = %v, error = %v", h, err)
	}
}
