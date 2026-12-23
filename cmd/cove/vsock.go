// vsock.go - Host-side vsock infrastructure for guest agent communication.
//
// Uses VZVirtioSocketDevice from Apple's Virtualization framework to establish
// bidirectional socket connections with the guest agent over vsock.

package main

import (
	"fmt"
	"net"

	"github.com/tmc/apple/dispatch"
	vz "github.com/tmc/apple/virtualization"
	vsockx "github.com/tmc/apple/x/vzkit/vsock"
)

// VsockDeviceManager manages the VZVirtioSocketDevice for a running VM.
type VsockDeviceManager struct {
	mgr *vsockx.Manager
}

// NewVsockDeviceManager wraps the VZVirtioSocketDevice from a running VM.
// The queue parameter is the VM's dispatch queue; Virtualization framework
// calls must be dispatched on this queue to avoid SIGTRAP crashes.
// The caller must run outside that queue because device lookup waits for it.
func NewVsockDeviceManager(vm vz.VZVirtualMachine, queue dispatch.Queue) (*VsockDeviceManager, error) {
	if vm.ID == 0 {
		return nil, fmt.Errorf("vm not initialized")
	}
	if queue.Handle() == 0 {
		return nil, fmt.Errorf("vm queue not initialized")
	}
	dispatch := func(fn func()) { DispatchAsyncQueue(queue, fn) }
	return newVsockDeviceManager(dispatch, func() (*vsockx.Manager, error) {
		return vsockx.NewManager(vm)
	})
}

func newVsockDeviceManager(dispatch func(func()), create func() (*vsockx.Manager, error)) (*VsockDeviceManager, error) {
	var mgr *vsockx.Manager
	var err error
	done := make(chan struct{})
	dispatch(func() {
		mgr, err = create()
		close(done)
	})
	<-done
	if err != nil {
		return nil, err
	}
	mgr.DispatchFunc = dispatch
	return &VsockDeviceManager{mgr: mgr}, nil
}

// ConnectToAgent establishes a vsock connection to the guest agent on the given port.
func (m *VsockDeviceManager) ConnectToAgent(port uint32) (net.Conn, error) {
	return m.mgr.Connect(port)
}

// ListenVsock returns a listener for guest-initiated connections to
// port on vm's own Virtio socket device. The framework delivers a
// guest's connect to the host CID only to listeners on that guest's
// device, so no other VM can reach it.
func ListenVsock(vm vz.VZVirtualMachine, queue dispatch.Queue, port uint32) (net.Listener, error) {
	if vm.ID == 0 {
		return nil, fmt.Errorf("vm not initialized")
	}
	if queue.Handle() == 0 {
		return nil, fmt.Errorf("vm queue not initialized")
	}
	run := waitDispatch(func(fn func()) { DispatchAsyncQueue(queue, fn) })
	var device vz.VZVirtioSocketDevice
	run(func() {
		if devices := vm.SocketDevices(); len(devices) > 0 {
			device = vz.VZVirtioSocketDeviceFromID(devices[0].GetID())
		}
	})
	if device.ID == 0 {
		return nil, fmt.Errorf("no socket device configured on vm")
	}
	ln, err := vsockx.Listen(device, port, run)
	if err != nil {
		return nil, err
	}
	return &vsockListener{ln: ln}, nil
}

// waitDispatch returns a dispatch function that runs fn through
// dispatch and waits for it to finish. vsockx.Listen reads its setup
// result as soon as dispatch returns, so an async dispatch loses it.
// The returned function must not be called on the dispatch queue.
func waitDispatch(dispatch func(func())) func(func()) {
	return func(fn func()) {
		done := make(chan struct{})
		dispatch(func() {
			defer close(done)
			fn()
		})
		<-done
	}
}

// vsockListener adapts a vsockx.Listener to net.Listener.
type vsockListener struct {
	ln *vsockx.Listener
}

func (l *vsockListener) Accept() (net.Conn, error) {
	c, err := l.ln.Accept()
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (l *vsockListener) Close() error   { return l.ln.Close() }
func (l *vsockListener) Addr() net.Addr { return vsockAddr(l.ln.Port) }

type vsockAddr uint32

func (vsockAddr) Network() string  { return "vsock" }
func (a vsockAddr) String() string { return fmt.Sprintf("vsock:%d", uint32(a)) }
