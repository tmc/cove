package winqa

import (
	"math"
	"sort"
	"time"
)

type GateStatus string

const (
	GatePass    GateStatus = "PASS"
	GateFail    GateStatus = "FAIL"
	GateNotRun  GateStatus = "NOT_RUN"
	GateBlocked GateStatus = "BLOCKED"
)

type GateID string

const (
	GateBuildAndVet          GateID = "build_and_vet"
	GateUnitAndRace          GateID = "unit_and_race_tests"
	GateWindowsARM64Compile  GateID = "windows_arm64_cross_compile"
	GateNativeWindowsTests   GateID = "native_windows_guest_tests"
	GateCleanInstall10x      GateID = "clean_install_10x"
	GateColdBootShutdown100x GateID = "cold_boot_shutdown_100x"
	GateUsableDesktopP95     GateID = "usable_desktop_p95_45s"
	GateSoak24h              GateID = "soak_24h"
	GateReconnect5s          GateID = "reconnect_under_5s"
	GateBytePerfectTransfer  GateID = "byte_perfect_file_transfer"
	GateCloneIsolation       GateID = "clone_isolation"
	GateCredentialRotation   GateID = "credential_rotation"
	GateReleaseUpgrade       GateID = "release_upgrade_rollback"
	GateWindowsUpdateReboot  GateID = "windows_update_reboot"
	GateHostSleepWake        GateID = "host_sleep_wake"
	GateStockSIPMultiGen     GateID = "stock_sip_multi_gen"
	GateNoSourceCheckout     GateID = "no_source_checkout"
)

type ReleaseTier string

const (
	TierPreview    ReleaseTier = "preview"
	TierBeta       ReleaseTier = "beta"
	TierProduction ReleaseTier = "production"
)

type GateSpec struct {
	ID          GateID      `json:"id"`
	Name        string      `json:"name"`
	MinTier     ReleaseTier `json:"min_tier"`
	Target      string      `json:"target"`
	Description string      `json:"description"`
}

type GateResult struct {
	ID        GateID         `json:"id"`
	Name      string         `json:"name"`
	MinTier   ReleaseTier    `json:"min_tier"`
	Target    string         `json:"target"`
	Status    GateStatus     `json:"status"`
	Passed    int            `json:"passed,omitempty"`
	Total     int            `json:"total,omitempty"`
	Measured  string         `json:"measured,omitempty"`
	Detail    string         `json:"detail,omitempty"`
	Artifacts []string       `json:"artifacts,omitempty"`
	Timings   *TimingSummary `json:"timings,omitempty"`
}

type TimingSample struct {
	Timestamp  time.Time `json:"timestamp"`
	SessionID  string    `json:"session_id"`
	Scenario   string    `json:"scenario"`
	Phase      string    `json:"phase"`
	Cycle      int       `json:"cycle,omitempty"`
	DurationMS int64     `json:"duration_ms"`
	OK         bool      `json:"ok"`
	Detail     string    `json:"detail,omitempty"`
}

type TimingSummary struct {
	Count int   `json:"count"`
	MinMS int64 `json:"min_ms"`
	P50MS int64 `json:"p50_ms"`
	P95MS int64 `json:"p95_ms"`
	P99MS int64 `json:"p99_ms"`
	MaxMS int64 `json:"max_ms"`
}

func ComputeTimingSummary(durationsMS []int64) TimingSummary {
	if len(durationsMS) == 0 {
		return TimingSummary{}
	}
	cp := make([]int64, len(durationsMS))
	copy(cp, durationsMS)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return TimingSummary{
		Count: len(cp),
		MinMS: cp[0],
		P50MS: percentileNearestRank(cp, 50),
		P95MS: percentileNearestRank(cp, 95),
		P99MS: percentileNearestRank(cp, 99),
		MaxMS: cp[len(cp)-1],
	}
}

func percentileNearestRank(sorted []int64, p float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil((p / 100.0) * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

type HostInfo struct {
	OS           string `json:"os"`
	Arch         string `json:"arch"`
	MacOSVersion string `json:"macos_version,omitempty"`
	MacOSBuild   string `json:"macos_build,omitempty"`
	Hardware     string `json:"hardware,omitempty"`
	SIPStatus    string `json:"sip_status,omitempty"`
	GitCommit    string `json:"git_commit,omitempty"`
	FreeBytes    uint64 `json:"free_bytes,omitempty"`
}

type SessionManifest struct {
	SessionID   string    `json:"session_id"`
	StartedAt   time.Time `json:"started_at"`
	ArtifactDir string    `json:"artifact_dir"`
	Host        HostInfo  `json:"host"`
	Ports       []int     `json:"ports,omitempty"`
	PIDs        []int     `json:"pids,omitempty"`
	Mounts      []string  `json:"mounts,omitempty"`
	Paths       []string  `json:"paths,omitempty"`
}

type Report struct {
	SessionID   string       `json:"session_id"`
	GeneratedAt time.Time    `json:"generated_at"`
	Host        HostInfo     `json:"host"`
	Gates       []GateResult `json:"gates"`
}

type Summary struct {
	Pass    int `json:"pass"`
	Fail    int `json:"fail"`
	NotRun  int `json:"not_run"`
	Blocked int `json:"blocked"`
}

type GuestSuiteResult struct {
	Suite      string `json:"suite"`
	Binary     string `json:"binary"`
	Status     string `json:"status"`
	ExitCode   int    `json:"exit_code"`
	DurationMS int64  `json:"duration_ms"`
	Detail     string `json:"detail,omitempty"`
	Log        string `json:"log,omitempty"`
}

type GuestTestSummary struct {
	GeneratedAt string             `json:"generated_at"`
	OSVersion   string             `json:"os_version"`
	Arch        string             `json:"arch"`
	Clipboard   bool               `json:"clipboard"`
	Failed      int                `json:"failed"`
	Suites      []GuestSuiteResult `json:"suites"`
}
