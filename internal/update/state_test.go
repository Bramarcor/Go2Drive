package update

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadStateMissingReturnsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-state.json")
	st, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState missing failed: %v", err)
	}
	if st == nil {
		t.Fatal("expected non-nil state")
	}
	if !st.LastCheckAt.IsZero() || st.SkippedVersion != "" || st.StagedVersion != "" {
		t.Fatalf("expected empty state, got %+v", st)
	}
}

func TestSaveAndLoadStateAtomic(t *testing.T) {
	path := StatePath(t.TempDir())
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	want := &State{
		LastCheckAt:    now,
		SkippedVersion: "0.2.0",
		StagedVersion:  "0.2.1",
	}
	if err := SaveState(path, want); err != nil {
		t.Fatalf("SaveState failed: %v", err)
	}
	if _, err := os.Stat(path + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected temp file to be removed, got err=%v", err)
	}

	got, err := LoadState(path)
	if err != nil {
		t.Fatalf("LoadState failed: %v", err)
	}
	if !got.LastCheckAt.Equal(now) || got.SkippedVersion != "0.2.0" || got.StagedVersion != "0.2.1" {
		t.Fatalf("reloaded state mismatch: %+v", got)
	}
}

func TestLoadStateCorruptJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update-state.json")
	if err := os.WriteFile(path, []byte("{not-json"), 0o600); err != nil {
		t.Fatalf("write corrupt state: %v", err)
	}
	if _, err := LoadState(path); err == nil {
		t.Fatal("expected error loading corrupt state")
	}
}

func TestSaveStateNil(t *testing.T) {
	if err := SaveState(filepath.Join(t.TempDir(), "update-state.json"), nil); err == nil {
		t.Fatal("expected error saving nil state")
	}
}
