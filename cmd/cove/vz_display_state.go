package main

import "time"

func (s *vzDisplayServer) connectionState() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return vzDisplayConnectionState(s.now(), s.frameTime, s.controlTime)
}

func vzDisplayConnectionState(now, frame, control time.Time) string {
	const stale = 10 * time.Second
	if !frame.IsZero() && now.Sub(frame) <= stale {
		return "connected"
	}
	if !control.IsZero() && now.Sub(control) <= stale {
		return "waiting-for-frame"
	}
	if frame.IsZero() && control.IsZero() {
		return "waiting-for-agent"
	}
	return "reconnecting"
}

func vzDisplayStateMessage(state string) string {
	switch state {
	case "connected":
		return ""
	case "waiting-for-frame":
		return "Agent responding — waiting for a fresh display frame"
	case "reconnecting":
		return "Connection lost — displayed frame is stale"
	default:
		return "Waiting for Windows display connection\nCopy display-endpoint.json to C:\\Cove\\ENDPOINT.JSON in the guest and start cove-screen C:\\Cove"
	}
}
