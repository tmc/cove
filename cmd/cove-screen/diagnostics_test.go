package main

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestRetryLog(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "screen")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	log := retryLog{file: f}
	log.report("upload", errors.New("Bearer private-token"))
	log.report("upload", errors.New("repeat"))
	log.next = time.Time{}
	log.report("upload", errors.New("status 401"))
	data, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != "upload: Bearer REDACTED\nupload: status 401\n" {
		t.Errorf("retry log = %q", got)
	}
}
