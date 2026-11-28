package main

import "github.com/tmc/apple/x/libproc"

// holderCommand returns the executable path and name for a process
// holding a VM disk open, so stale-lock detection can match it against
// isVirtualizationVMProcess. It is best-effort: an empty string means the
// process could not be inspected.
func holderCommand(pid int) string {
	if bsd, err := libproc.BSDInfo(pid); err == nil {
		return darwinProcessCommand(pid, bsd)
	}
	name, _ := libproc.Name(pid)
	return name
}
