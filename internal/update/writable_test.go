package update

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirWritable(t *testing.T) {
	dir := t.TempDir()
	if !DirWritable(dir) {
		t.Fatalf("expected %q to be writable", dir)
	}
	if DirWritable("") {
		t.Fatal("expected empty dir to be non-writable")
	}
	if DirWritable(filepath.Join(dir, "missing")) {
		t.Fatal("expected missing directory to be non-writable")
	}
	filePath := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if DirWritable(filePath) {
		t.Fatal("expected regular file path to be non-writable")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "file.txt" {
		t.Fatalf("expected probe file to be removed, entries=%v", entries)
	}
}
