package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmc/apple/x/fswatch"
)

func TestGatewayHandleFSEventCreateAddsVMDirWatch(t *testing.T) {
	dir := t.TempDir()
	gw, err := NewGateway(dir, "tok", false, nil, newServeTestRegistry(t))
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	vmSubdir := filepath.Join(dir, "fresh-vm")
	if err := os.MkdirAll(vmSubdir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	gw.handleFSEvent(fswatch.Event{
		Path:  vmSubdir,
		Flags: fswatch.Created | fswatch.IsDir,
	})

	gw.mu.RLock()
	_, ok := gw.routes["fresh-vm"]
	gw.mu.RUnlock()
	if ok {
		t.Error("route should not be added when control.sock is absent")
	}
}

func TestGatewayHandleFSEventIgnoresNonControlSock(t *testing.T) {
	dir := t.TempDir()
	gw, err := NewGateway(dir, "tok", false, nil, newServeTestRegistry(t))
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	gw.routes["foo"] = &vmRoute{name: "foo", socketPath: filepath.Join(dir, "foo", "control.sock")}

	gw.handleFSEvent(fswatch.Event{
		Path:  filepath.Join(dir, "foo", "metadata.json"),
		Flags: fswatch.Modified,
	})

	gw.mu.RLock()
	_, ok := gw.routes["foo"]
	gw.mu.RUnlock()
	if !ok {
		t.Error("non-control.sock event should not delete route")
	}
}

func TestGatewayHandleFSEventRemovesRouteOnSockRemove(t *testing.T) {
	dir := t.TempDir()
	gw, err := NewGateway(dir, "tok", false, nil, newServeTestRegistry(t))
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	gw.routes["bar"] = &vmRoute{name: "bar", socketPath: filepath.Join(dir, "bar", "control.sock")}

	gw.handleFSEvent(fswatch.Event{
		Path:  filepath.Join(dir, "bar", "control.sock"),
		Flags: fswatch.Removed,
	})

	gw.mu.RLock()
	_, ok := gw.routes["bar"]
	gw.mu.RUnlock()
	if ok {
		t.Error("Removed event on control.sock should delete route")
	}
}

func TestGatewayHandleFSEventRenameRemovesRoute(t *testing.T) {
	dir := t.TempDir()
	gw, err := NewGateway(dir, "tok", false, nil, newServeTestRegistry(t))
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	gw.routes["baz"] = &vmRoute{name: "baz", socketPath: filepath.Join(dir, "baz", "control.sock")}

	gw.handleFSEvent(fswatch.Event{
		Path:  filepath.Join(dir, "baz", "control.sock"),
		Flags: fswatch.Renamed,
	})

	gw.mu.RLock()
	_, ok := gw.routes["baz"]
	gw.mu.RUnlock()
	if ok {
		t.Error("Renamed event on control.sock should delete route")
	}
}

func TestGatewayHandleFSEventAllowlistFiltersRemove(t *testing.T) {
	dir := t.TempDir()
	gw, err := NewGateway(dir, "tok", false, []string{"allowed"}, newServeTestRegistry(t))
	if err != nil {
		t.Fatalf("NewGateway: %v", err)
	}
	gw.routes["blocked"] = &vmRoute{name: "blocked", socketPath: filepath.Join(dir, "blocked", "control.sock")}

	// A Removed event on a VM not in the allowlist must be ignored — the route stays.
	gw.handleFSEvent(fswatch.Event{
		Path:  filepath.Join(dir, "blocked", "control.sock"),
		Flags: fswatch.Removed,
	})

	gw.mu.RLock()
	_, ok := gw.routes["blocked"]
	gw.mu.RUnlock()
	if !ok {
		t.Error("Removed for VM outside allowlist should not delete the route")
	}
}

func TestGatewayDirectoryRemoval(t *testing.T) {
	dir := t.TempDir()
	g := &Gateway{vmDir: dir, routes: map[string]*vmRoute{"vm": {name: "vm"}}}
	g.handleFSEvent(fswatch.Event{Path: filepath.Join(dir, "other", "vm", "control.sock"), Flags: fswatch.Removed})
	if g.routes["vm"] == nil {
		t.Fatal("unrelated socket removed route")
	}
	g.handleFSEvent(fswatch.Event{Path: filepath.Join(dir, "vm"), Flags: fswatch.Removed | fswatch.IsDir})
	if g.routes["vm"] != nil {
		t.Fatal("route survived removal")
	}
}
