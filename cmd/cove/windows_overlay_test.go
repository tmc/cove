package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsOverlayRejectsExistingLayer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "writes.asif")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := windowsOverlayAttachment("base.img", dir); err == nil {
		t.Fatal("accepted existing layer")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "keep" {
		t.Fatalf("existing layer = %q, %v", got, err)
	}
}
