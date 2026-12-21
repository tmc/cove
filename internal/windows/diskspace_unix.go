//go:build unix

package windows

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type DiskSpaceCheck struct {
	Path           string `json:"path"`
	AvailableBytes uint64 `json:"available_bytes"`
	RequiredBytes  uint64 `json:"required_bytes"`
	OK             bool   `json:"ok"`
}

func CheckDiskSpace(dir string, requiredBytes uint64) (DiskSpaceCheck, error) {
	probe := existingAncestor(dir)
	var st unix.Statfs_t
	if err := unix.Statfs(probe, &st); err != nil {
		return DiskSpaceCheck{Path: probe, RequiredBytes: requiredBytes}, fmt.Errorf("statfs %s: %w", probe, err)
	}
	avail := uint64(st.Bavail) * uint64(st.Bsize)
	check := DiskSpaceCheck{
		Path:           probe,
		AvailableBytes: avail,
		RequiredBytes:  requiredBytes,
		OK:             avail >= requiredBytes,
	}
	if !check.OK {
		return check, fmt.Errorf("insufficient disk space on %s: %.1f GiB available, need at least %.1f GiB",
			probe,
			float64(avail)/(1024*1024*1024),
			float64(requiredBytes)/(1024*1024*1024),
		)
	}
	return check, nil
}

func existingAncestor(path string) string {
	cur := path
	if cur == "" {
		return "."
	}
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}
