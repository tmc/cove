package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInputs(t *testing.T) {
	for _, tt := range []struct {
		name  string
		input options
	}{
		{"missing driver", options{spice: "tools"}},
		{"missing agents", options{vioser: "drivers"}},
		{"ambiguous agents", options{vioser: "drivers", spice: "tools", utmISO: "tools.iso"}},
		{"ambiguous driver", options{spice: "tools", vioser: "drivers", virtioISO: "virtio.iso"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := payload(tt.input); err == nil || !strings.Contains(err.Error(), "exactly one") {
				t.Fatalf("payload error = %v", err)
			}
		})
	}
}

func TestExistingOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.cdr")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := build(options{output: path}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("build error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "keep" {
		t.Fatalf("output = %q, %v", data, err)
	}
}

func TestPayload(t *testing.T) {
	o := options{vioser: t.TempDir(), spice: t.TempDir()}
	for dir, pins := range map[string]map[string]string{o.vioser: drivers, o.spice: agents} {
		for name, pin := range pins {
			t.Cleanup(func() { pins[name] = pin })
			pins[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
			if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(o.spice, "autorun.inf"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	files, err := payload(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 6 || len(files["install.ps1"]) == 0 {
		t.Fatalf("unexpected media contents (%d files)", len(files))
	}
	for _, name := range []string{"vioser.cat", "vioser.inf", "vioser.sys", "vdagent.exe", "vdservice.exe"} {
		if string(files[name]) != name {
			t.Errorf("unexpected contents of %s", name)
		}
	}
	o.screen = filepath.Join(o.spice, "autorun.inf")
	if _, err := payload(o); err == nil {
		t.Fatal("accepted invalid -screen")
	}
	o.screen = ""
	for _, path := range []string{filepath.Join(o.spice, "vdservice.exe"), filepath.Join(o.vioser, "vioser.sys")} {
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := payload(o); err == nil || !strings.Contains(err.Error(), filepath.Base(path)+": SHA-256") {
			t.Fatalf("payload error = %v", err)
		}
		if err := os.WriteFile(path, []byte(filepath.Base(path)), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestUnverifiedISO(t *testing.T) {
	dir := t.TempDir()
	iso := filepath.Join(dir, "input.iso")
	if err := os.WriteFile(iso, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := extractAgents(iso, dir); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("extractAgents error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "tools.iso")); !os.IsNotExist(err) {
		t.Fatalf("unexpected intermediate file: %v", err)
	}
}

func TestDisplayDrivers(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "viogpudo.inf")
	if err := os.WriteFile(file, []byte("modified"), 0600); err != nil {
		t.Fatal(err)
	}
	files := make(map[string][]byte)
	err := addDrivers(files, options{vioser: dir}, "viogpudo", map[string]string{"viogpudo.inf": displayDrivers["viogpudo.inf"]})
	if err == nil || !strings.Contains(err.Error(), "SHA-256") || len(files) != 0 {
		t.Fatalf("modified driver: files=%v, err=%v", files, err)
	}
}
