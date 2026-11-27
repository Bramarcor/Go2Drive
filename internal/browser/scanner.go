//go:build windows

package browser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Profile is a Chromium browser profile directory (Default, Profile 1, ...).
type Profile struct {
	Directory   string `json:"directory"`
	DisplayName string `json:"displayName"`
}

// DetectedBrowser is a Chromium-based browser found on the system together with
// its profiles. BinaryPath can be empty for the "system default" pseudo-entry.
type DetectedBrowser struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	BinaryPath string    `json:"binaryPath"`
	Profiles   []Profile `json:"profiles"`
}

// localState mirrors the subset of Chromium's `Local State` we need.
type localState struct {
	Profile struct {
		InfoCache map[string]struct {
			Name     string `json:"name"`
			UserName string `json:"user_name"`
		} `json:"info_cache"`
	} `json:"profile"`
}

type vendorSpec struct {
	id          string
	name        string
	userDataDir string
	exePaths    []string
}

// DetectBrowsers scans the standard per-user locations for Google Chrome,
// Microsoft Edge and Brave, and appends a "system default" entry.
func DetectBrowsers() []DetectedBrowser {
	return Scan(
		os.Getenv("LOCALAPPDATA"),
		os.Getenv("ProgramFiles"),
		os.Getenv("ProgramFiles(x86)"),
	)
}

// Scan is the testable form of DetectBrowsers. It accepts the root folders
// explicitly so unit tests can point at a temporary directory tree.
func Scan(localAppData, programFiles, programFilesX86 string) []DetectedBrowser {
	vendors := []vendorSpec{
		{
			id:          "chrome",
			name:        "Google Chrome",
			userDataDir: filepath.Join(localAppData, "Google", "Chrome", "User Data"),
			exePaths: []string{
				filepath.Join(localAppData, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(programFiles, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(programFilesX86, "Google", "Chrome", "Application", "chrome.exe"),
			},
		},
		{
			id:          "edge",
			name:        "Microsoft Edge",
			userDataDir: filepath.Join(localAppData, "Microsoft", "Edge", "User Data"),
			exePaths: []string{
				filepath.Join(localAppData, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(programFilesX86, "Microsoft", "Edge", "Application", "msedge.exe"),
				filepath.Join(programFiles, "Microsoft", "Edge", "Application", "msedge.exe"),
			},
		},
		{
			id:          "brave",
			name:        "Brave",
			userDataDir: filepath.Join(localAppData, "BraveSoftware", "Brave-Browser", "User Data"),
			exePaths: []string{
				filepath.Join(localAppData, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
				filepath.Join(programFiles, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
				filepath.Join(programFilesX86, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"),
			},
		},
	}

	result := make([]DetectedBrowser, 0, len(vendors)+1)
	for _, v := range vendors {
		profiles, ok := readProfiles(v.userDataDir)
		if !ok || len(profiles) == 0 {
			continue
		}
		result = append(result, DetectedBrowser{
			ID:         v.id,
			Name:       v.name,
			BinaryPath: firstExistingFile(v.exePaths),
			Profiles:   profiles,
		})
	}

	result = append(result, DetectedBrowser{
		ID:   "system",
		Name: "Predeterminado del sistema",
	})
	return result
}

// readProfiles parses <userDataDir>/Local State and returns existing profile
// directories sorted with Default first.
func readProfiles(userDataDir string) ([]Profile, bool) {
	if userDataDir == "" {
		return nil, false
	}
	info, err := os.Stat(userDataDir)
	if err != nil || !info.IsDir() {
		return nil, false
	}

	data, err := os.ReadFile(filepath.Join(userDataDir, "Local State"))
	if err != nil {
		return nil, false
	}
	var state localState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, false
	}

	profiles := make([]Profile, 0, len(state.Profile.InfoCache))
	for dir, entry := range state.Profile.InfoCache {
		if dir == "" || strings.ContainsAny(dir, `/\`) {
			continue
		}
		if info, err := os.Stat(filepath.Join(userDataDir, dir)); err != nil || !info.IsDir() {
			continue
		}
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = dir
		}
		profiles = append(profiles, Profile{Directory: dir, DisplayName: name})
	}

	sort.Slice(profiles, func(i, j int) bool {
		if profiles[i].Directory == "Default" {
			return true
		}
		if profiles[j].Directory == "Default" {
			return false
		}
		return strings.ToLower(profiles[i].DisplayName) < strings.ToLower(profiles[j].DisplayName)
	})
	return profiles, true
}

func firstExistingFile(paths []string) string {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}
