package main

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCaptureSession(t *testing.T) {
	queryErr := errors.New("query failed")
	for _, tt := range []struct {
		name string
		id   uint32
		err  error
		want string
	}{
		{"service session", 0, nil, "session 0"},
		{"console", 1, nil, ""},
		{"later logon", 12, nil, ""},
		{"query failure", 0, queryErr, "query capture process session"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			id, err := queryInteractiveSession(123, func(pid uint32, session *uint32) error {
				if pid != 123 {
					t.Fatalf("pid = %d", pid)
				}
				*session = tt.id
				return tt.err
			})
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("error = %v, want %q", err, tt.want)
				}
				if tt.err != nil && !errors.Is(err, tt.err) {
					t.Fatal("query error not preserved")
				}
			} else if err != nil || id != tt.id {
				t.Fatalf("session = %d, %v", id, err)
			}
		})
	}
}

func TestCaptureSessionRuntime(t *testing.T) {
	var want uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &want); err != nil {
		t.Fatal(err)
	}
	// Environment variables are not evidence of the process security context.
	t.Setenv("USERNAME", "SYSTEM")
	id, err := interactiveSessionID()
	if want == 0 {
		if err == nil {
			t.Fatal("session 0 accepted")
		}
	} else if err != nil || id != want {
		t.Fatalf("session = %d, %v; want %d", id, err, want)
	}
	t.Logf("OS session %d; spoofed USERNAME did not change the decision", want)
}
