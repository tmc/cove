package main

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

func acquireAgentMutex(name string) (syscall.Handle, error) {
	encoded, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, fmt.Errorf("encode mutex name: %w", err)
	}
	h, _, err := kernel.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(encoded)))
	runtime.KeepAlive(encoded)
	if h == 0 {
		return 0, fmt.Errorf("create agent mutex: %w", err)
	}
	if err == syscall.Errno(183) {
		syscall.CloseHandle(syscall.Handle(h))
		return 0, fmt.Errorf("agent already running: %w", err)
	}
	return syscall.Handle(h), nil
}
