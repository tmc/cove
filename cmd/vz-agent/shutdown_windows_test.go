//go:build windows

package main

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

func TestIsWindowsShutdownAlreadyActive(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "in progress", err: windows.ERROR_SHUTDOWN_IN_PROGRESS, want: true},
		{name: "scheduled", err: windows.ERROR_SHUTDOWN_IS_SCHEDULED, want: true},
		{name: "access denied", err: windows.ERROR_ACCESS_DENIED, want: false},
		{name: "generic error", err: errors.New("other"), want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isWindowsShutdownAlreadyActive(tt.err); got != tt.want {
				t.Fatalf("isWindowsShutdownAlreadyActive(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}
