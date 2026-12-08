package main

import (
	"net"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tmc/apple/dispatch"
	"github.com/tmc/apple/objc"
	vz "github.com/tmc/apple/virtualization"
)

// TestReverseForwardListensOnOwnVM checks that each control server
// takes its reverse-forward listener from its own VM's socket device,
// not from a host-wide socket that any guest could reach.
func TestReverseForwardListensOnOwnVM(t *testing.T) {
	old := listenVMVsock
	t.Cleanup(func() { listenVMVsock = old })
	type call struct {
		vm   objc.ID
		port uint32
	}
	var calls []call
	listenVMVsock = func(vm vz.VZVirtualMachine, _ dispatch.Queue, port uint32) (net.Listener, error) {
		calls = append(calls, call{vm.ID, port})
		return net.Listen("tcp", "127.0.0.1:0")
	}

	dir := t.TempDir()
	tests := []struct {
		name string
		vm   objc.ID
		port int
	}{
		{"vm a", 0xa0, 8080},
		{"vm b", 0xb0, 8081},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewControlServerWithVMDir(filepath.Join(dir, tt.name+".sock"), filepath.Join(dir, tt.name))
			s.SetVM(vz.VZVirtualMachine{}, dispatch.Queue{})
			s.vm.ID = tt.vm
			t.Cleanup(s.network.StopPortForwards)
			calls = nil
			if err := s.portForwardManager().StartReverse(3000, tt.port); err != nil {
				t.Fatalf("StartReverse: %v", err)
			}
			want := call{tt.vm, uint32(forwardRelayBasePort + tt.port%forwardRelayPortWindow)}
			if len(calls) != 1 || calls[0] != want {
				t.Fatalf("listen calls = %v, want [%v]", calls, want)
			}
		})
	}
}

func TestListenVsockRequiresVM(t *testing.T) {
	_, err := ListenVsock(vz.VZVirtualMachine{}, dispatch.Queue{}, 20022)
	if err == nil || !strings.Contains(err.Error(), "vm not initialized") {
		t.Fatalf("ListenVsock(no vm) error = %v, want vm not initialized", err)
	}
}

func TestWaitDispatchWaits(t *testing.T) {
	var queued func()
	run := waitDispatch(func(fn func()) {
		queued = fn
		go fn()
	})
	var ran atomic.Bool
	run(func() { ran.Store(true) })
	if queued == nil || !ran.Load() {
		t.Fatalf("waitDispatch returned before fn ran (queued=%v ran=%v)", queued != nil, ran.Load())
	}
}
