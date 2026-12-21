package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsMachineIdentifier(t *testing.T) {
	for _, tt := range []struct {
		name            string
		data            []byte
		exists, wantErr bool
	}{
		{name: "new"},
		{name: "empty", exists: true, wantErr: true},
		{name: "invalid", data: []byte("invalid"), exists: true, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "windows-machine.id")
			if tt.exists {
				if err := os.WriteFile(path, tt.data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			id, err := loadOrCreateWindowsMachineIdentifier(dir)
			if (err != nil) != tt.wantErr {
				t.Fatalf("identifier error = %v, want error %v", err, tt.wantErr)
			}
			first, readErr := os.ReadFile(path)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tt.wantErr {
				if !bytes.Equal(first, tt.data) {
					t.Fatal("invalid saved identity changed")
				}
				return
			}
			if id.ID == 0 {
				t.Fatal("nil machine identifier")
			}
			again, err := loadOrCreateWindowsMachineIdentifier(dir)
			if err != nil || again.ID == 0 {
				t.Fatalf("reload identity: %v", err)
			}
			second, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(first, second) {
				t.Fatalf("saved identity changed: %v", err)
			}
		})
	}
	t.Run("unwritable path", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(dir, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadOrCreateWindowsMachineIdentifier(dir); err == nil {
			t.Fatal("accepted non-directory VM path")
		}
	})
}
