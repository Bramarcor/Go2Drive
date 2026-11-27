package browser

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanChromiumProfiles(t *testing.T) {
	local := t.TempDir()
	programFiles := t.TempDir()
	programFilesX86 := t.TempDir()

	chromeUserData := filepath.Join(local, "Google", "Chrome", "User Data")
	chromeExe := filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe")
	writeFile(t, chromeExe, "exe")
	if err := os.MkdirAll(filepath.Join(chromeUserData, "Default"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(chromeUserData, "Profile 1"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(chromeUserData, "Local State"), `{
		"profile": {
			"info_cache": {
				"Profile 1": {"name": "Trabajo"},
				"Default": {"name": "Personal"}
			}
		}
	}`)

	braveUserData := filepath.Join(local, "BraveSoftware", "Brave-Browser", "User Data")
	braveExe := filepath.Join(programFiles, "BraveSoftware", "Brave-Browser", "Application", "brave.exe")
	writeFile(t, braveExe, "exe")
	if err := os.MkdirAll(filepath.Join(braveUserData, "Default"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(braveUserData, "Local State"), `{
		"profile": {"info_cache": {"Default": {"name": "Principal"}}}
	}`)

	browsers := Scan(local, programFiles, programFilesX86)
	if len(browsers) != 3 {
		t.Fatalf("expected chrome, brave and system default, got %d: %+v", len(browsers), browsers)
	}

	if browsers[0].ID != "chrome" || browsers[0].BinaryPath != chromeExe {
		t.Fatalf("unexpected chrome result: %+v", browsers[0])
	}
	if len(browsers[0].Profiles) != 2 {
		t.Fatalf("expected 2 chrome profiles, got %+v", browsers[0].Profiles)
	}
	if browsers[0].Profiles[0].Directory != "Default" || browsers[0].Profiles[0].DisplayName != "Personal" {
		t.Fatalf("Default profile must be first, got %+v", browsers[0].Profiles)
	}
	if browsers[0].Profiles[1].Directory != "Profile 1" || browsers[0].Profiles[1].DisplayName != "Trabajo" {
		t.Fatalf("unexpected second profile: %+v", browsers[0].Profiles)
	}

	if browsers[1].ID != "brave" || browsers[1].BinaryPath != braveExe {
		t.Fatalf("unexpected brave result: %+v", browsers[1])
	}

	if browsers[2].ID != "system" || browsers[2].Name != "Predeterminado del sistema" {
		t.Fatalf("expected system default entry, got %+v", browsers[2])
	}
}

func TestScanSkipsMissingProfilesAndIgnoresInvalidState(t *testing.T) {
	local := t.TempDir()
	programFiles := t.TempDir()
	programFilesX86 := t.TempDir()

	edgeUserData := filepath.Join(local, "Microsoft", "Edge", "User Data")
	writeFile(t, filepath.Join(edgeUserData, "Local State"), `{"profile": {"info_cache": {`)

	// Invalid JSON must not surface a browser entry.
	browsers := Scan(local, programFiles, programFilesX86)
	if len(browsers) != 1 || browsers[0].ID != "system" {
		t.Fatalf("expected only system default, got %+v", browsers)
	}

	// Valid JSON but the profile directory was deleted.
	writeFile(t, filepath.Join(edgeUserData, "Local State"), `{
		"profile": {"info_cache": {"Default": {"name": "Gone"}}}
	}`)
	browsers = Scan(local, programFiles, programFilesX86)
	if len(browsers) != 1 || browsers[0].ID != "system" {
		t.Fatalf("expected stale profiles to be skipped, got %+v", browsers)
	}
}
