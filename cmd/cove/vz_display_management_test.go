package main

import (
	"net/http/httptest"
	"testing"
)

func TestVZDisplayManagementPeer(t *testing.T) {
	for _, tt := range []struct {
		name string
		addr string
		want bool
	}{
		{"ipv4 loopback", "127.0.0.1:1234", true},
		{"ipv6 loopback", "[::1]:1234", true},
		{"mapped loopback", "[::ffff:127.0.0.1]:1234", true},
		{"gateway", "192.168.64.1:1234", false},
		{"guest", "192.168.64.2:1234", false},
		{"lan", "192.168.1.2:1234", false},
		{"missing peer", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.addr
			r.Header.Set("X-Forwarded-For", "127.0.0.1")
			if got := isLoopbackRequest(r); got != tt.want {
				t.Fatalf("isLoopbackRequest = %v, want %v", got, tt.want)
			}
		})
	}
}
