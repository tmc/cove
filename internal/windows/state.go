package windows

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type SetupPhase string

const (
	PhasePreflight        SetupPhase = "preflight"
	PhaseLicenseAccepted  SetupPhase = "license_accepted"
	PhaseMediaPrepared    SetupPhase = "media_prepared"
	PhaseDiskApplied      SetupPhase = "disk_applied"
	PhaseFirstBoot        SetupPhase = "first_boot"
	PhaseAgentProvisioned SetupPhase = "agent_provisioned"
	PhaseReady            SetupPhase = "ready"
)

var SetupPhaseOrder = []SetupPhase{
	PhasePreflight,
	PhaseLicenseAccepted,
	PhaseMediaPrepared,
	PhaseDiskApplied,
	PhaseFirstBoot,
	PhaseAgentProvisioned,
	PhaseReady,
}

type PhaseStatus string

const (
	PhasePending    PhaseStatus = "pending"
	PhaseInProgress PhaseStatus = "in_progress"
	PhaseCompleted  PhaseStatus = "completed"
	PhaseFailed     PhaseStatus = "failed"
)

type PhaseRecord struct {
	Status      PhaseStatus `json:"status"`
	Attempts    int         `json:"attempts,omitempty"`
	StartedAt   time.Time   `json:"started_at,omitempty"`
	CompletedAt time.Time   `json:"completed_at,omitempty"`
	LastError   string      `json:"last_error,omitempty"`
	Detail      string      `json:"detail,omitempty"`
}

type SetupState struct {
	SchemaVersion int                        `json:"schema_version"`
	Backend       string                     `json:"backend"`
	MediaPath     string                     `json:"media_path,omitempty"`
	MediaSHA256   string                     `json:"media_sha256,omitempty"`
	UpdatedAt     time.Time                  `json:"updated_at"`
	Phases        map[SetupPhase]PhaseRecord `json:"phases"`
}

const setupStateFileName = "windows-setup-state.json"

func SetupStatePath(vmDir string) string {
	return filepath.Join(vmDir, setupStateFileName)
}

func NewSetupState(backend string) *SetupState {
	phases := make(map[SetupPhase]PhaseRecord, len(SetupPhaseOrder))
	for _, p := range SetupPhaseOrder {
		phases[p] = PhaseRecord{Status: PhasePending}
	}
	return &SetupState{
		SchemaVersion: 1,
		Backend:       backend,
		UpdatedAt:     time.Now().UTC(),
		Phases:        phases,
	}
}

func LoadSetupState(vmDir string) (*SetupState, error) {
	path := SetupStatePath(vmDir)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var st SetupState
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("parse setup state %s: %w", path, err)
	}
	if st.Phases == nil {
		st.Phases = make(map[SetupPhase]PhaseRecord, len(SetupPhaseOrder))
	}
	for _, p := range SetupPhaseOrder {
		if _, ok := st.Phases[p]; !ok {
			st.Phases[p] = PhaseRecord{Status: PhasePending}
		}
	}
	return &st, nil
}

func LoadOrCreateSetupState(vmDir, backend string) (*SetupState, error) {
	st, err := LoadSetupState(vmDir)
	if err == nil {
		if backend != "" && st.Backend == "" {
			st.Backend = backend
		}
		return st, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	return NewSetupState(backend), nil
}

func SaveSetupState(vmDir string, st *SetupState) error {
	if vmDir == "" {
		return fmt.Errorf("vm dir is empty")
	}
	if err := os.MkdirAll(vmDir, 0o700); err != nil {
		return fmt.Errorf("create vm dir: %w", err)
	}
	st.SchemaVersion = 1
	st.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal setup state: %w", err)
	}
	data = append(data, '\n')
	return writeFileAtomic(SetupStatePath(vmDir), data, 0o600)
}

func ResetSetupState(vmDir string) error {
	err := os.Remove(SetupStatePath(vmDir))
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove setup state: %w", err)
	}
	return nil
}

func (s *SetupState) PhaseCompleted(phase SetupPhase) bool {
	if s == nil {
		return false
	}
	return s.Phases[phase].Status == PhaseCompleted
}

func (s *SetupState) StartPhase(vmDir string, phase SetupPhase, detail string) error {
	rec := s.Phases[phase]
	rec.Status = PhaseInProgress
	rec.Attempts++
	rec.StartedAt = time.Now().UTC()
	rec.LastError = ""
	if detail != "" {
		rec.Detail = detail
	}
	s.Phases[phase] = rec
	return SaveSetupState(vmDir, s)
}

func (s *SetupState) CompletePhase(vmDir string, phase SetupPhase, detail string) error {
	rec := s.Phases[phase]
	if rec.StartedAt.IsZero() {
		rec.StartedAt = time.Now().UTC()
	}
	if rec.Attempts == 0 {
		rec.Attempts = 1
	}
	rec.Status = PhaseCompleted
	rec.CompletedAt = time.Now().UTC()
	rec.LastError = ""
	if detail != "" {
		rec.Detail = detail
	}
	s.Phases[phase] = rec
	return SaveSetupState(vmDir, s)
}

func (s *SetupState) FailPhase(vmDir string, phase SetupPhase, cause error) error {
	rec := s.Phases[phase]
	rec.Status = PhaseFailed
	if cause != nil {
		rec.LastError = cause.Error()
	}
	s.Phases[phase] = rec
	return SaveSetupState(vmDir, s)
}

func (s *SetupState) NextPendingPhase() (SetupPhase, bool) {
	if s == nil {
		return PhasePreflight, true
	}
	for _, p := range SetupPhaseOrder {
		if s.Phases[p].Status != PhaseCompleted {
			return p, true
		}
	}
	return "", false
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file for %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file for %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("sync temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file for %s: %w", path, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("publish %s: %w", path, err)
	}
	cleanup = false
	return nil
}
