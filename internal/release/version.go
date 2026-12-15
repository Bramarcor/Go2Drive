// Package release contains the release tooling shared by the local
// `version:check` / `release:prepare` tasks and the GitHub Actions workflow:
// version consistency checks and generation/signing of the update manifest.
package release

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// CanonicalVersionFile is the single source of truth for the app version.
const CanonicalVersionFile = "internal/version/version.go"

var checkedFiles = []string{
	CanonicalVersionFile,
	"build/config.yml",
	"build/windows/nsis/wails_tools.nsh",
	"build/linux/nfpm/nfpm.yaml",
	"build/android/app/build.gradle",
	"frontend/package.json",
	"frontend/package-lock.json",
	"build/windows/info.json",
	"build/windows/wails.exe.manifest",
	"build/windows/msix/app_manifest.xml",
	"build/windows/msix/template.xml",
	"build/darwin/Info.plist",
	"build/darwin/Info.dev.plist",
	"build/ios/Info.plist",
	"build/ios/Info.dev.plist",
}

// VersionIssue is one version mismatch found while checking metadata files.
type VersionIssue struct {
	File  string
	Field string
	Got   string
	Want  string
}

func (i VersionIssue) Error() string {
	if i.Field == "" {
		return fmt.Sprintf("%s: got %q, want %q", i.File, i.Got, i.Want)
	}
	return fmt.Sprintf("%s (%s): got %q, want %q", i.File, i.Field, i.Got, i.Want)
}

var (
	canonicalVersionRe = regexp.MustCompile(`(?m)^\s*var\s+Version\s*=\s*"([^"]+)"`)
	strictVersionRe    = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
)

// ValidateVersion reports whether value is a valid semantic version accepted
// for release metadata (optional pre-release/build suffix allowed).
func ValidateVersion(value string) error {
	if !strictVersionRe.MatchString(strings.TrimSpace(value)) {
		return fmt.Errorf("invalid version %q: expected major.minor.patch", value)
	}
	return nil
}

// CanonicalVersion reads internal/version/version.go below root.
func CanonicalVersion(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, CanonicalVersionFile))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", CanonicalVersionFile, err)
	}
	m := canonicalVersionRe.FindSubmatch(data)
	if len(m) != 2 {
		return "", fmt.Errorf("parse %s: var Version declaration not found", CanonicalVersionFile)
	}
	return string(m[1]), nil
}

// CheckedFileCount is the number of build metadata files covered by
// CheckVersion (including the canonical version file).
const CheckedFileCount = 15

// CheckVersion verifies that every build metadata file matches the canonical
// version in internal/version/version.go. If expected is non-empty, the
// canonical version must also equal it. It returns the canonical version and
// all collected mismatches; an error is returned only if the canonical file
// cannot be read or the expected version is invalid/mismatched.
func CheckVersion(root, expected string) (string, []VersionIssue, error) {
	canonical, err := CanonicalVersion(root)
	if err != nil {
		return "", nil, err
	}
	if err := ValidateVersion(canonical); err != nil {
		return canonical, nil, fmt.Errorf("canonical version: %w", err)
	}
	if expected != "" {
		if err := ValidateVersion(expected); err != nil {
			return canonical, nil, err
		}
		if canonical != expected {
			return canonical, nil, fmt.Errorf("%s has %q, want %q", CanonicalVersionFile, canonical, expected)
		}
	}

	var issues []VersionIssue
	add := func(file, field, got string) {
		if got != canonical {
			issues = append(issues, VersionIssue{File: file, Field: field, Got: got, Want: canonical})
		}
	}

	checkSingle(root, "build/config.yml", `(?m)^  version:\s*["']([^"']+)["']`, add)
	checkSingle(root, "build/windows/nsis/wails_tools.nsh", `!define\s+INFO_PRODUCTVERSION\s+"([^"]+)"`, add)
	checkSingle(root, "build/linux/nfpm/nfpm.yaml", `(?m)^version:\s*["']([^"']+)["']`, add)
	checkSingle(root, "build/android/app/build.gradle", `versionName\s*=\s*["']([^"']+)["']`, add)

	checkJSONVersion(root, "frontend/package.json", add)
	checkPackageLock(root, "frontend/package-lock.json", add)
	checkWindowsInfo(root, "build/windows/info.json", add)
	checkManifest(root, "build/windows/wails.exe.manifest", add)
	// MSIX requires a four-part version (X.Y.Z.0).
	msixWant := canonical + ".0"
	checkMSIX := func(file, got string) {
		if got != msixWant {
			issues = append(issues, VersionIssue{File: file, Field: "Version", Got: got, Want: msixWant})
		}
	}
	checkSingle(root, "build/windows/msix/app_manifest.xml", `(?s)<Identity\b[^>]*\bVersion="([^"]+)"`, func(file, _, got string) {
		checkMSIX(file, got)
	})
	checkSingle(root, "build/windows/msix/template.xml", `(?s)<PackageInformation\b[^>]*\bVersion="([^"]+)"`, func(file, _, got string) {
		checkMSIX(file, got)
	})

	checkPlist(root, "build/darwin/Info.plist", canonical, false, &issues)
	checkPlist(root, "build/darwin/Info.dev.plist", canonical, false, &issues)
	checkPlist(root, "build/ios/Info.plist", canonical, false, &issues)
	checkPlist(root, "build/ios/Info.dev.plist", canonical, true, &issues)

	return canonical, issues, nil
}

func readText(root, rel string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(data), true
}

func checkSingle(root, rel, pattern string, add func(file, field, got string)) {
	text, ok := readText(root, rel)
	if !ok {
		add(rel, "", "<missing file>")
		return
	}
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(text)
	if len(m) != 2 {
		add(rel, "", "<not found>")
		return
	}
	add(rel, "", m[1])
}

func checkJSONVersion(root, rel string, add func(file, field, got string)) {
	text, ok := readText(root, rel)
	if !ok {
		add(rel, "", "<missing file>")
		return
	}
	var doc struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil || doc.Version == "" {
		add(rel, "version", "<not found>")
		return
	}
	add(rel, "version", doc.Version)
}

func checkPackageLock(root, rel string, add func(file, field, got string)) {
	text, ok := readText(root, rel)
	if !ok {
		add(rel, "", "<missing file>")
		return
	}
	var doc struct {
		Version  string `json:"version"`
		Packages map[string]struct {
			Version string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		add(rel, "", "<invalid JSON>")
		return
	}
	add(rel, "version", doc.Version)
	if pkg, ok := doc.Packages[""]; ok {
		add(rel, `packages[""].version`, pkg.Version)
	} else {
		add(rel, `packages[""].version`, "<not found>")
	}
}

func checkWindowsInfo(root, rel string, add func(file, field, got string)) {
	text, ok := readText(root, rel)
	if !ok {
		add(rel, "", "<missing file>")
		return
	}
	var doc struct {
		Fixed struct {
			FileVersion    string `json:"file_version"`
			ProductVersion string `json:"product_version"`
		} `json:"fixed"`
		Info map[string]map[string]string `json:"info"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		add(rel, "", "<invalid JSON>")
		return
	}
	add(rel, "fixed.file_version", doc.Fixed.FileVersion)
	add(rel, "fixed.product_version", doc.Fixed.ProductVersion)
	locales := make([]string, 0, len(doc.Info))
	for locale := range doc.Info {
		locales = append(locales, locale)
	}
	sort.Strings(locales)
	for _, locale := range locales {
		for _, key := range []string{"FileVersion", "ProductVersion"} {
			add(rel, "info."+locale+"."+key, doc.Info[locale][key])
		}
	}
}

func checkManifest(root, rel string, add func(file, field, got string)) {
	text, ok := readText(root, rel)
	if !ok {
		add(rel, "", "<missing file>")
		return
	}
	tags := regexp.MustCompile(`(?s)<assemblyIdentity\b[^>]*>`).FindAllString(text, -1)
	versionRe := regexp.MustCompile(`\bversion="([^"]+)"`)
	for _, tag := range tags {
		if !strings.Contains(tag, `name="com.bramarcor.go2drive"`) {
			continue
		}
		m := versionRe.FindStringSubmatch(tag)
		if len(m) == 2 {
			add(rel, "assemblyIdentity.version", m[1])
			return
		}
	}
	add(rel, "assemblyIdentity.version", "<not found>")
}

func checkPlist(root, rel, canonical string, devShortSuffix bool, issues *[]VersionIssue) {
	text, ok := readText(root, rel)
	if !ok {
		*issues = append(*issues, VersionIssue{File: rel, Got: "<missing file>", Want: canonical})
		return
	}
	valueFor := func(key string) string {
		re := regexp.MustCompile(`(?s)<key>` + regexp.QuoteMeta(key) + `</key>\s*<string>([^<]*)</string>`)
		m := re.FindStringSubmatch(text)
		if len(m) != 2 {
			return "<not found>"
		}
		return m[1]
	}
	shortWant := canonical
	if devShortSuffix {
		shortWant = canonical + "-dev"
	}
	if got := valueFor("CFBundleShortVersionString"); got != shortWant {
		*issues = append(*issues, VersionIssue{File: rel, Field: "CFBundleShortVersionString", Got: got, Want: shortWant})
	}
	if got := valueFor("CFBundleVersion"); got != canonical {
		*issues = append(*issues, VersionIssue{File: rel, Field: "CFBundleVersion", Got: got, Want: canonical})
	}
}
