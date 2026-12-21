package main

import (
	"strings"
	"testing"
	"time"
)

func TestVZDisplayConnectionState(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, tt := range []struct {
		name           string
		frame, control time.Time
		want           string
	}{
		{"new", time.Time{}, time.Time{}, "waiting-for-agent"},
		{"frame only", now, time.Time{}, "connected"},
		{"control before frame", time.Time{}, now, "waiting-for-frame"},
		{"capture stalled", now.Add(-11 * time.Second), now, "waiting-for-frame"},
		{"disconnected", now.Add(-11 * time.Second), now.Add(-11 * time.Second), "reconnecting"},
		{"control disconnected before frame", time.Time{}, now.Add(-11 * time.Second), "reconnecting"},
		{"recovered", now, now, "connected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := vzDisplayConnectionState(now, tt.frame, tt.control); got != tt.want {
				t.Fatalf("state = %q, want %q", got, tt.want)
			}
			if strings.Contains(vzDisplayStateMessage(tt.want), "not installed") {
				t.Fatal("missing frame misreported as missing installation")
			}
		})
	}
	waitMsg := vzDisplayStateMessage("waiting-for-agent")
	if !strings.Contains(waitMsg, "cove-screen") || !strings.Contains(waitMsg, "ENDPOINT.JSON") {
		t.Fatalf("waiting-for-agent message missing actionable cove-screen hint: %q", waitMsg)
	}
}
