//go:build !unix

package windows

type DiskSpaceCheck struct {
	Path           string `json:"path"`
	AvailableBytes uint64 `json:"available_bytes"`
	RequiredBytes  uint64 `json:"required_bytes"`
	OK             bool   `json:"ok"`
}

func CheckDiskSpace(dir string, requiredBytes uint64) (DiskSpaceCheck, error) {
	return DiskSpaceCheck{Path: dir, RequiredBytes: requiredBytes, OK: true}, nil
}
