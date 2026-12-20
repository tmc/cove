package main

import "fmt"

func captureOptions(args []string) (dir, stopEvent string, err error) {
	if len(args) == 1 && args[0] != "" && args[0][0] != '-' {
		return args[0], "", nil
	}
	if len(args) == 3 && args[0] == "--stop-event" && args[1] != "" && args[2] != "" {
		return args[2], args[1], nil
	}
	return "", "", fmt.Errorf("usage: cove-screen [--stop-event name] directory")
}
