//go:build darwin || linux

package main

import (
	"net"

	"github.com/tmc/apple/x/guest/vsock"
)

func listenVsock(port uint32) (net.Listener, error) {
	return vsock.Listen(port)
}

func dialHostVsock(port uint32) (net.Conn, error) {
	return vsock.Dial(vsock.CIDHost, port)
}
