//go:build darwin || linux

package main

import (
	"fmt"
	"net"
)

func agentAuthRequired(tcpAddr string) bool {
	return tcpAddr != ""
}

func agentTLSRequired(_ string) bool {
	return false
}

func listenAgent(port uint32, tcpAddr string) (net.Listener, error) {
	if tcpAddr != "" {
		lis, err := net.Listen("tcp", tcpAddr)
		if err != nil {
			return nil, fmt.Errorf("listen tcp: %w", err)
		}
		return lis, nil
	}
	return listenVsock(port)
}
