//go:build darwin && arm64

package main

import (
	"log"
	"os"
	"strings"

	"github.com/tmc/cove/internal/assets"
	"github.com/tmc/cove/internal/coveui"
	"github.com/tmc/macgo"
)

func main() {
	if !runningInAppBundle() {
		cfg := macgo.NewConfig().
			WithAdHocSign().
			WithUIMode(macgo.UIModeRegular)
		cfg.AppName = "Cove"
		cfg.BundleID = "com.tmc.cove.ui"

		if iconPath, err := assets.WriteIconToTemp(); err == nil {
			defer os.Remove(iconPath)
			cfg.WithIcon(iconPath)
		}

		if err := macgo.Start(cfg); err != nil {
			log.Fatalf("cove-ui: macgo start: %v", err)
		}
	}

	if err := coveui.Run(); err != nil {
		log.Fatalf("cove-ui: %v", err)
	}
}

func runningInAppBundle() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.Contains(exe, ".app/Contents/MacOS/")
}
