package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadAndSaveAtomic(t *testing.T) {
	dir := t.TempDir()
	cfgPath := ConfigPath(dir)

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load default failed: %v", err)
	}
	if cfg.RootFolderName != "Go2Drive" {
		t.Fatalf("unexpected default RootFolderName: %q", cfg.RootFolderName)
	}
	if _, err := os.Stat(cfgPath); err != nil {
		t.Fatalf("expected default config file to be created: %v", err)
	}

	cfg.RootFolderName = "Trabajo"
	cfg.DateSubfoldersEnabled = true
	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if _, err := os.Stat(cfgPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected temp file to be removed after atomic rename, got err=%v", err)
	}

	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load reloaded failed: %v", err)
	}
	if reloaded.RootFolderName != "Trabajo" || !reloaded.DateSubfoldersEnabled {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
}

func TestDefaultSingleFileConfig(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.SingleFileMode {
		t.Fatal("single_file_mode should default to false")
	}
	if cfg.SingleFileFolderName != DefaultSingleFileFolderName {
		t.Fatalf("unexpected default single-file folder name: %q", cfg.SingleFileFolderName)
	}
}

func TestUpdateConfigDefaultsAndMigration(t *testing.T) {
	cfg := DefaultConfig()
	if !cfg.AutoCheckUpdates {
		t.Fatal("auto_check_updates should default to true")
	}
	if cfg.UpdateChannel != "stable" {
		t.Fatalf("update_channel should default to stable, got %q", cfg.UpdateChannel)
	}

	// Simulate a config.json written by 0.1.0 before the update fields existed.
	dir := t.TempDir()
	cfgPath := ConfigPath(dir)
	legacy := `{
  "root_folder_name": "Trabajo",
  "single_file_mode": true
}`
	if err := os.WriteFile(cfgPath, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load legacy config failed: %v", err)
	}
	if !loaded.AutoCheckUpdates {
		t.Fatal("legacy config should inherit auto_check_updates=true")
	}
	if loaded.UpdateChannel != "stable" {
		t.Fatalf("legacy config should inherit update_channel=stable, got %q", loaded.UpdateChannel)
	}
	if loaded.RootFolderName != "Trabajo" || !loaded.SingleFileMode {
		t.Fatalf("legacy values were not preserved: %+v", loaded)
	}

	// Explicit values must survive save/load.
	loaded.AutoCheckUpdates = false
	loaded.UpdateChannel = "beta"
	if err := Save(cfgPath, loaded); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	reloaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load reloaded failed: %v", err)
	}
	if reloaded.AutoCheckUpdates || reloaded.UpdateChannel != "beta" {
		t.Fatalf("update config not persisted: %+v", reloaded)
	}
}

func TestRotatingWriter(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "app.log")

	rw := &RotatingWriter{
		path:    logPath,
		maxSize: 32,
		backups: 2,
	}
	t.Cleanup(func() {
		_ = rw.Close()
	})

	for i := 0; i < 4; i++ {
		if _, err := rw.Write([]byte("0123456789abcdef0123456789abcdef\n")); err != nil {
			t.Fatalf("write %d failed: %v", i, err)
		}
	}

	if _, err := os.Stat(logPath); err != nil {
		t.Fatalf("expected active log file: %v", err)
	}
	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected backup .1 log file: %v", err)
	}
}
