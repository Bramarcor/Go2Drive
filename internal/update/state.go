package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const stateFileName = "update-state.json"

// State is the persistent updater state stored in update-state.json inside
// the per-user data directory. SkippedVersion lives here rather than in
// config.json because Wails' SkipVersion is in-memory only.
type State struct {
	LastCheckAt     time.Time `json:"last_check_at,omitempty"`
	SkippedVersion  string    `json:"skipped_version,omitempty"`
	StagedVersion   string    `json:"staged_version,omitempty"`
	NotifiedVersion string    `json:"notified_version,omitempty"`
}

// StatePath returns the path to update-state.json inside dataDir.
func StatePath(dataDir string) string {
	return filepath.Join(dataDir, stateFileName)
}

// LoadState reads update-state.json from path. A missing file yields an empty
// State and no error.
func LoadState(path string) (*State, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &State{}, nil
		}
		return nil, fmt.Errorf("read update state %q: %w", path, err)
	}
	st := &State{}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("parse update state %q: %w", path, err)
	}
	return st, nil
}

// SaveState writes st atomically to path using a temporary file and os.Rename.
func SaveState(path string, st *State) error {
	if st == nil {
		return errors.New("cannot save nil update state")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ensure update state directory %q: %w", dir, err)
	}

	payload, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal update state: %w", err)
	}
	payload = append(payload, '\n')

	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open temp update state %q: %w", tmpPath, err)
	}

	writeErr := func() error {
		if _, err := f.Write(payload); err != nil {
			return fmt.Errorf("write temp update state %q: %w", tmpPath, err)
		}
		if err := f.Sync(); err != nil {
			return fmt.Errorf("sync temp update state %q: %w", tmpPath, err)
		}
		return f.Close()
	}()
	if writeErr != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return writeErr
	}

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp update state %q to %q: %w", tmpPath, path, err)
	}
	return nil
}
