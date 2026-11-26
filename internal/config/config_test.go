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
	if cfg.RootFolderName != "Abiertos en Drive" {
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
