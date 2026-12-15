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

	if got.RootFolderName != "Go2Drive" {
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

func TestDisabledExtensions(t *testing.T) {
	got := disabledExtensions([]string{".docx", ".XLSX"})

	seen := make(map[string]bool, len(got))
	for _, ext := range got {
		seen[ext] = true
	}
	if seen[".docx"] || seen[".xlsx"] {
		t.Fatalf("enabled extensions reported as disabled: %v", got)
	}
	if !seen[".doc"] || !seen[".rtf"] {
		t.Fatalf("disabled extensions missing expected entries: %v", got)
	}
	if want := len(config.SupportedExtensions) - 2; len(got) != want {
		t.Fatalf("disabled extension count = %d, want %d", len(got), want)
	}
}

func TestNormalizeConfigForcesStableChannel(t *testing.T) {
	in := config.DefaultConfig()
	in.UpdateChannel = "beta"

	got := normalizeConfig(*in)
	if got.UpdateChannel != "stable" {
		t.Fatalf("update channel = %q, want stable", got.UpdateChannel)
	}
}

func TestServiceUpdateFocusFlag(t *testing.T) {
	s := NewService(Deps{})
	if s.ConsumeUpdateFocus() {
		t.Fatal("fresh service should not request update focus")
	}
	s.FocusUpdates()
	if !s.ConsumeUpdateFocus() {
		t.Fatal("expected update focus request")
	}
	if s.ConsumeUpdateFocus() {
		t.Fatal("update focus flag must be consumed once")
	}
}
