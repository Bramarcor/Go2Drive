package ui

import (
	"reflect"
	"testing"

	"go2drive/internal/config"
)

func TestNormalizeConfig(t *testing.T) {
	in := config.DefaultConfig()
	in.RootFolderName = "   "
	in.DateSubfolderMode = "yearly"
	in.EnabledExtensions = []string{"DOCX", ".doc", "doc", ".pdf", ".xlsx", " .XLS "}

	got := normalizeConfig(*in)

	if got.RootFolderName != "Abiertos en Drive" {
		t.Fatalf("empty root folder name = %q", got.RootFolderName)
	}
	if got.DateSubfolderMode != "monthly" {
		t.Fatalf("invalid date mode = %q", got.DateSubfolderMode)
	}
	want := []string{".docx", ".doc", ".xlsx", ".xls"}
	if !reflect.DeepEqual(got.EnabledExtensions, want) {
		t.Fatalf("enabled extensions = %v, want %v", got.EnabledExtensions, want)
	}
}

func TestNormalizeConfigKeepsValidValues(t *testing.T) {
	in := config.DefaultConfig()
	in.RootFolderName = "  Docs  "
	in.DateSubfolderMode = "weekly"

	got := normalizeConfig(*in)
	if got.RootFolderName != "Docs" || got.DateSubfolderMode != "weekly" {
		t.Fatalf("unexpected normalized config: %+v", got)
	}
}
