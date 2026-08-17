// Package checkpoint persists pipeline state so a run that is interrupted
// mid-flight can resume from the last completed stage instead of restarting
// from scratch. It also persists each stage's intermediate output so that
// resumed runs do not recompute finished work. State is a small JSON file that
// is rewritten atomically; the original input data is never modified.
package checkpoint

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"evanalysis/internal/clean"
	"evanalysis/internal/model"
	"evanalysis/internal/stats"
)

// Stage names a pipeline stage in execution order.
type Stage string

const (
	StageIngest Stage = "ingest"
	StageClean  Stage = "clean"
	StageStats  Stage = "stats"
	StageReport Stage = "report"
)

// orderedStages is the canonical execution order.
var orderedStages = []Stage{StageIngest, StageClean, StageStats, StageReport}

// State is the persisted checkpoint state.
type State struct {
	InputHash string         `json:"input_hash"`
	Stages    map[Stage]bool `json:"stages"`
	RawCount  int            `json:"raw_count"`
}

// Manager owns a checkpoint file and guards concurrent access.
type Manager struct {
	mu    sync.Mutex
	path  string
	state State
}

// New creates a Manager backed by path. The file is created lazily on the first
// Save; Load reads it if present.
func New(path string) *Manager {
	return &Manager{path: path, state: State{Stages: make(map[Stage]bool)}}
}

// Load reads an existing checkpoint file. A missing file yields a fresh,
// empty state (not an error), which means a brand-new run.
func (m *Manager) Load() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	data, err := os.ReadFile(m.path)
	if err != nil {
		if os.IsNotExist(err) {
			m.state = State{Stages: make(map[Stage]bool)}
			return nil
		}
		return fmt.Errorf("checkpoint: read %s: %w", m.path, err)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("checkpoint: parse %s: %w", m.path, err)
	}
	if st.Stages == nil {
		st.Stages = make(map[Stage]bool)
	}
	m.state = st
	return nil
}

// snapshot returns a deep copy of the current state. The caller must hold the
// mutex. Copying the Stages map is required because the returned value is
// handed to persist outside the lock, and a shared map would be read while
// another goroutine mutates it.
func (m *Manager) snapshot() State {
	st := State{InputHash: m.state.InputHash, RawCount: m.state.RawCount, Stages: make(map[Stage]bool, len(m.state.Stages))}
	for k, v := range m.state.Stages {
		st.Stages[k] = v
	}
	return st
}

// Done reports whether a stage has completed.
func (m *Manager) Done(s Stage) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.Stages[s]
}

// NextStage returns the first stage that has not completed, or "" if all done.
func (m *Manager) NextStage() Stage {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range orderedStages {
		if !m.state.Stages[s] {
			return s
		}
	}
	return ""
}

// NextStageAfter returns the first incomplete stage that comes strictly after s
// in execution order, or "" if none remain. It is used to describe where a
// resumed run will continue.
func (m *Manager) NextStageAfter(s Stage) Stage {
	m.mu.Lock()
	defer m.mu.Unlock()
	start := false
	for _, st := range orderedStages {
		if st == s {
			start = true
			continue
		}
		if start && !m.state.Stages[st] {
			return st
		}
	}
	return ""
}

// Mark records a stage as complete and persists state atomically. It is safe
// to call Mark concurrently from different goroutines.
func (m *Manager) Mark(s Stage) error {
	m.mu.Lock()
	m.state.Stages[s] = true
	st := m.snapshot()
	m.mu.Unlock()
	return persist(m.path, st)
}

// SetInputHash records the hash of the run's inputs and persists it. Resumed
// runs compare this to detect that the inputs have not changed.
func (m *Manager) SetInputHash(h string) error {
	m.mu.Lock()
	m.state.InputHash = h
	st := m.snapshot()
	m.mu.Unlock()
	return persist(m.path, st)
}

// InputHash returns the recorded input hash.
func (m *Manager) InputHash() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.state.InputHash
}

// SetRawCount records the number of raw records ingested.
func (m *Manager) SetRawCount(n int) error {
	m.mu.Lock()
	m.state.RawCount = n
	st := m.snapshot()
	m.mu.Unlock()
	return persist(m.path, st)
}

// Reset clears all stage completion flags and the input hash so the pipeline
// starts over. Used when inputs have changed and cached intermediates are
// therefore stale.
func (m *Manager) Reset() error {
	m.mu.Lock()
	m.state = State{Stages: make(map[Stage]bool)}
	m.mu.Unlock()
	return persist(m.path, State{Stages: make(map[Stage]bool)})
}

// persist writes state to a temp file in the same directory and renames it into
// place, so a crash mid-write never leaves a truncated checkpoint.
func persist(path string, st State) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("checkpoint: mkdir: %w", err)
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("checkpoint: marshal: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".ckpt-*")
	if err != nil {
		return fmt.Errorf("checkpoint: temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("checkpoint: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("checkpoint: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("checkpoint: close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("checkpoint: rename: %w", err)
	}
	return nil
}

// HashInputs computes a deterministic SHA-256 over the contents of the given
// files, read in sorted path order. It is used to verify that a resumed run
// operates on the same inputs that produced the checkpoint.
func HashInputs(paths []string) (string, error) {
	sorted := append([]string(nil), paths...)
	// Deterministic order without mutating caller slice.
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j-1] > sorted[j]; j-- {
			sorted[j-1], sorted[j] = sorted[j], sorted[j-1]
		}
	}
	h := sha256.New()
	for _, p := range sorted {
		f, err := os.Open(p)
		if err != nil {
			return "", fmt.Errorf("checkpoint: hash %s: %w", p, err)
		}
		fmt.Fprintln(h, p)
		if _, err := io.Copy(h, f); err != nil {
			f.Close()
			return "", fmt.Errorf("checkpoint: hash %s: %w", p, err)
		}
		f.Close()
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// --- intermediate persistence helpers ---

// SaveRaw persists ingested raw records so a resumed run can skip ingestion.
func SaveRaw(dir string, recs []model.RawRecord) error {
	data, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return fmt.Errorf("checkpoint: marshal raw: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, ".raw_records.json"), data, 0o644)
}

// LoadRaw reads previously persisted raw records.
func LoadRaw(dir string) ([]model.RawRecord, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".raw_records.json"))
	if err != nil {
		return nil, fmt.Errorf("checkpoint: load raw: %w", err)
	}
	var recs []model.RawRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		return nil, fmt.Errorf("checkpoint: parse raw: %w", err)
	}
	return recs, nil
}

// SaveClean persists the cleaning result so a resumed run can skip cleaning.
func SaveClean(dir string, cr clean.Result) error {
	data, err := json.MarshalIndent(cr, "", "  ")
	if err != nil {
		return fmt.Errorf("checkpoint: marshal clean: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, ".clean_result.json"), data, 0o644)
}

// LoadClean reads previously persisted cleaning result.
func LoadClean(dir string) (clean.Result, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".clean_result.json"))
	if err != nil {
		return clean.Result{}, fmt.Errorf("checkpoint: load clean: %w", err)
	}
	var cr clean.Result
	if err := json.Unmarshal(data, &cr); err != nil {
		return clean.Result{}, fmt.Errorf("checkpoint: parse clean: %w", err)
	}
	return cr, nil
}

// SaveReport persists the statistics report so a resumed run can skip stats.
func SaveReport(dir string, rep stats.Report) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return fmt.Errorf("checkpoint: marshal report: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, ".report.json"), data, 0o644)
}

// LoadReport reads previously persisted statistics report.
func LoadReport(dir string) (stats.Report, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".report.json"))
	if err != nil {
		return stats.Report{}, fmt.Errorf("checkpoint: load report: %w", err)
	}
	var rep stats.Report
	if err := json.Unmarshal(data, &rep); err != nil {
		return stats.Report{}, fmt.Errorf("checkpoint: parse report: %w", err)
	}
	return rep, nil
}
