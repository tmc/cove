package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/ebitengine/purego"
	"github.com/tmc/apple/objc"
	vz "github.com/tmc/apple/virtualization"
)

// DiskImageKit exposes the stack constructor only to Swift. Compile the
// bridge in the private run directory so normal builds need no Swift SDK.
//
//go:embed overlay/Overlay.swift
var windowsOverlaySource []byte

func windowsOverlayAttachment(base, dir string) (vz.VZStorageDeviceAttachment, error) {
	var zero vz.VZStorageDeviceAttachment
	source := filepath.Join(dir, "Overlay.swift")
	lib := filepath.Join(dir, "Overlay.dylib")
	layer := filepath.Join(dir, "writes.asif")
	if _, err := os.Lstat(layer); !os.IsNotExist(err) {
		return zero, fmt.Errorf("expected unused overlay path %q", layer)
	}
	if err := os.WriteFile(source, windowsOverlaySource, 0600); err != nil {
		return zero, err
	}
	cmd := exec.Command("/usr/bin/swiftc", "-target", "arm64-apple-macos27.0", "-emit-library", source, "-o", lib)
	if out, err := cmd.CombinedOutput(); err != nil {
		return zero, fmt.Errorf("compile DiskImageKit bridge (requires macOS 27 SDK): %w: %s", err, out)
	}
	// The VM retains objects from this image until process exit.
	h, err := purego.Dlopen(lib, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return zero, fmt.Errorf("load DiskImageKit bridge: %w", err)
	}
	sym, err := purego.Dlsym(h, "cove_overlay")
	if err != nil {
		return zero, err
	}
	var open func(string, string) objc.ID
	purego.RegisterFunc(&open, sym)
	id := open(base, layer)
	if id == 0 {
		return zero, fmt.Errorf("create ASIF overlay for %q", base)
	}
	return vz.VZStorageDeviceAttachmentFromID(id), nil
}

func windowsRunDisk(path, dir string) (vz.VZStorageDeviceConfiguration, error) {
	if dir == "" {
		return windowsNVMeStorageDevice(path, false)
	}
	attachment, err := windowsOverlayAttachment(path, dir)
	if err != nil {
		return vz.VZStorageDeviceConfiguration{}, err
	}
	defer attachment.Release()
	return windowsNVMeDevice(attachment)
}
