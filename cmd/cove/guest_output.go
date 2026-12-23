package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmc/cove/internal/termfilter"
	"github.com/tmc/cove/internal/vmconfig"
)

// guestOutput selects how guest output reaches the host terminal.
// A guest can write escape sequences that set the host clipboard
// (OSC 52), plant hyperlinks, start terminal file transfers, or make
// the terminal answer queries into host input; internal/termfilter
// removes them.
type guestOutput int

const (
	guestOutputAuto     guestOutput = iota // filter when the VM runs under a sandbox policy
	guestOutputRaw                         // never filter
	guestOutputSanitize                    // always filter
)

// guestOutputFlags holds the -raw and -sanitize flags shared by exec
// and shell.
type guestOutputFlags struct {
	raw, sanitize bool
}

func (f *guestOutputFlags) register(fs *flag.FlagSet) {
	fs.BoolVar(&f.raw, "raw", false, "pass guest output to the terminal unfiltered")
	fs.BoolVar(&f.sanitize, "sanitize", false, "strip terminal escape sequences other than colour and cursor movement from guest output")
}

func (f guestOutputFlags) mode() (guestOutput, error) {
	switch {
	case f.raw && f.sanitize:
		return 0, errors.New("-raw and -sanitize are mutually exclusive")
	case f.raw:
		return guestOutputRaw, nil
	case f.sanitize:
		return guestOutputSanitize, nil
	}
	return guestOutputAuto, nil
}

// filter reports whether guest output is filtered under mode m for a VM
// whose run is (sandboxed) or is not under a sandbox policy.
func (m guestOutput) filter(sandboxed bool) bool {
	switch m {
	case guestOutputRaw:
		return false
	case guestOutputSanitize:
		return true
	}
	return sandboxed
}

// vmMarkedHardened reports whether the named VM's directory carries the
// hardened marker. It reports true if the marker cannot be checked.
func vmMarkedHardened(name string) bool {
	dir, ok := vmconfig.ExistingPath(name)
	return ok && vmDirMarkedHardened(dir)
}

// vmDirMarkedHardened reports whether dir carries the hardened marker.
// It reports true if the marker cannot be checked.
func vmDirMarkedHardened(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, hardenedMarkerFile))
	return !os.IsNotExist(err)
}

// guestStderr returns guest stderr for embedding in a message, trimmed
// and stripped of escape sequences and control characters other than
// newline and tab.
func guestStderr(b []byte) string {
	return termfilter.Text(strings.TrimSpace(string(b)))
}
