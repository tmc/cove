package coveui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// VolumeMount describes a VirtioFS host-to-guest directory share.
type VolumeMount struct {
	HostPath string `json:"HostPath"`
	Tag      string `json:"Tag"`
	ReadOnly bool   `json:"ReadOnly"`
}

// AgentInfo describes guest agent metadata recorded in a VM bundle's config.json.
type AgentInfo struct {
	Platform  string   `json:"platform"`
	Requested bool     `json:"requested"`
	Verified  bool     `json:"verified"`
	Version   string   `json:"version"`
	Commit    string   `json:"commit"`
	Features  []string `json:"features"`
}

// VMInfo summarizes a discovered Cove virtual machine bundle.
type VMInfo struct {
	Name            string
	BundlePath      string
	GuestOS         string
	CPU             int
	MemoryGB        int
	Volumes         []VolumeMount
	Agent           AgentInfo
	ParentVM        string
	Running         bool
	ReadOnlyShares  int
	ReadWriteShares int
}

type vmConfigFile struct {
	CPU      int           `json:"cpu"`
	MemoryGB int           `json:"memoryGB"`
	Volumes  []VolumeMount `json:"volumes"`
	Agent    AgentInfo     `json:"agent"`
	ParentVM string        `json:"parentVM"`
}

// DefaultVMsDir returns the default directory containing Cove VM bundles (~/.vz/vms).
func DefaultVMsDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(".vz", "vms")
	}
	return filepath.Join(home, ".vz", "vms")
}

// ScanVMs discovers Cove VM bundles in dir, deduplicating symlinks to .covevm
// directories, parsing config.json, and checking control.sock presence.
// A missing directory returns an empty slice and nil error.
func ScanVMs(dir string) ([]VMInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("scan vms: %w", err)
	}

	seen := make(map[string]struct{}, len(entries))
	vms := make([]VMInfo, 0, len(entries))

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}

		rawPath := filepath.Join(dir, name)
		realPath, err := filepath.EvalSymlinks(rawPath)
		if err != nil {
			continue
		}
		realPath = filepath.Clean(realPath)

		if _, ok := seen[realPath]; ok {
			continue
		}

		fi, err := os.Stat(realPath)
		if err != nil || !fi.IsDir() {
			continue
		}

		isBundle := strings.HasSuffix(realPath, ".covevm")
		cfgPath := filepath.Join(realPath, "config.json")
		cfgData, cfgErr := os.ReadFile(cfgPath)
		if !isBundle && cfgErr != nil {
			continue
		}

		seen[realPath] = struct{}{}

		vm := VMInfo{
			Name:       strings.TrimSuffix(filepath.Base(realPath), ".covevm"),
			BundlePath: realPath,
		}

		if cfgErr == nil {
			var cfg vmConfigFile
			if err := json.Unmarshal(cfgData, &cfg); err == nil {
				vm.CPU = cfg.CPU
				vm.MemoryGB = cfg.MemoryGB
				vm.Volumes = cfg.Volumes
				vm.Agent = cfg.Agent
				vm.ParentVM = cfg.ParentVM
			}
		}

		for _, v := range vm.Volumes {
			if v.ReadOnly {
				vm.ReadOnlyShares++
			} else {
				vm.ReadWriteShares++
			}
		}

		vm.GuestOS = formatGuestOS(vm.Agent.Platform)

		if _, err := os.Stat(filepath.Join(realPath, "control.sock")); err == nil {
			vm.Running = true
		}

		vms = append(vms, vm)
	}

	sort.Slice(vms, func(i, j int) bool {
		if vms[i].Running != vms[j].Running {
			return vms[i].Running
		}
		return vms[i].Name < vms[j].Name
	})

	return vms, nil
}

func formatGuestOS(platform string) string {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "", "macos", "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	default:
		return platform
	}
}
