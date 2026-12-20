//go:build !(darwin && arm64)

package main

import (
	"fmt"
	"os"

	"github.com/tmc/cove/internal/coveui"
)

func main() {
	if err := coveui.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "cove-ui: %v\n", err)
		os.Exit(1)
	}
}
