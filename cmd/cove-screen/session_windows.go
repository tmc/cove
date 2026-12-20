package main

import (
	"fmt"

	"golang.org/x/sys/windows"
)

func interactiveSessionID() (uint32, error) {
	return queryInteractiveSession(windows.GetCurrentProcessId(), windows.ProcessIdToSessionId)
}

func queryInteractiveSession(pid uint32, query func(uint32, *uint32) error) (uint32, error) {
	var id uint32
	if err := query(pid, &id); err != nil {
		return 0, fmt.Errorf("query capture process session: %w", err)
	}
	if id == 0 {
		return 0, fmt.Errorf("capture requires an interactive user session; session 0 cannot display the user desktop")
	}
	return id, nil
}
