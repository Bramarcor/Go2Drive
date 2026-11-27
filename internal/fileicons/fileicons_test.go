package fileicons

import (
	"os"
	"path/filepath"
	"testing"
)

func TestForExtension(t *testing.T) {
	tests := []struct {
		ext  string
		want string // ProgID
	}{
		{".docx", "Go2Drive.Document.Word"},
		{".DOC", "Go2Drive.Document.Word"},
		{"docx", "Go2Drive.Document.Word"},
		{".xlsx", "Go2Drive.Document.Excel"},
		{".xls", "Go2Drive.Document.Excel"},
		{".csv", "Go2Drive.Document.Excel"},
		{".pptx", "Go2Drive.Document.PowerPoint"},
		{".ppt", "Go2Drive.Document.PowerPoint"},
		{".odt", "Go2Drive.Document"},
		{".rtf", "Go2Drive.Document"},
		{"", "Go2Drive.Document"},
	}
	for _, tt := range tests {
		if got := ForExtension(tt.ext).ProgID; got != tt.want {
			t.Errorf("ForExtension(%q).ProgID = %q, want %q", tt.ext, got, tt.want)
		}
	}
}

// TestIconAssetsAreValidICO makes sure every embedded asset is a real .ico with
// the expected frame count, so a broken regeneration fails the build instead of
// shipping a blank shell icon.
func TestIconAssetsAreValidICO(t *testing.T) {
	for _, icon := range All() {
		if len(icon.Data) < 6+16*9 {
			t.Fatalf("%s: icon too small (%d bytes)", icon.Name, len(icon.Data))
		}
		if icon.Data[0] != 0 || icon.Data[1] != 0 || icon.Data[2] != 1 || icon.Data[3] != 0 {
			t.Fatalf("%s: missing ICO header", icon.Name)
		}
		frames := int(icon.Data[4]) | int(icon.Data[5])<<8
		if frames < 6 {
			t.Fatalf("%s: %d frames, want at least 6", icon.Name, frames)
		}
	}
}

func TestWriteAllReusesUnchangedFiles(t *testing.T) {
	dir := t.TempDir()

	paths, err := WriteAll(dir)
	if err != nil {
		t.Fatalf("WriteAll: %v", err)
	}
	if len(paths) != len(All()) {
		t.Fatalf("got %d paths, want %d", len(paths), len(All()))
	}

	target := paths["docx"]
	before, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat icon: %v", err)
	}

	// A second run must not rewrite (and therefore must not bump the mtime).
	if _, err := WriteAll(dir); err != nil {
		t.Fatalf("second WriteAll: %v", err)
	}
	after, err := os.Stat(target)
	if err != nil {
		t.Fatalf("stat icon after: %v", err)
	}
	if !before.ModTime().Equal(after.ModTime()) {
		t.Error("unchanged icon was rewritten")
	}

	if _, err := os.Stat(filepath.Join(dir, Generic.FileName())); err != nil {
		t.Errorf("generic icon missing: %v", err)
	}
}
