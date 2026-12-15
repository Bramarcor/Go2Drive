package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return root
}

func TestCheckedFilesListMatchesCount(t *testing.T) {
	if len(checkedFiles) != CheckedFileCount {
		t.Fatalf("checkedFiles has %d entries, CheckedFileCount is %d", len(checkedFiles), CheckedFileCount)
	}
}

func TestCheckVersionRepositoryConsistent(t *testing.T) {
	root := repoRoot(t)
	canonical, issues, err := CheckVersion(root, "")
	if err != nil {
		t.Fatalf("CheckVersion: %v", err)
	}
	if canonical == "" {
		t.Fatal("canonical version is empty")
	}
	for _, issue := range issues {
		t.Errorf("version mismatch: %s", issue.Error())
	}
}

func TestCheckVersionExpected(t *testing.T) {
	root := repoRoot(t)
	canonical, _, err := CheckVersion(root, "")
	if err != nil {
		t.Fatalf("CheckVersion: %v", err)
	}
	if _, _, err := CheckVersion(root, canonical); err != nil {
		t.Fatalf("CheckVersion with matching expected: %v", err)
	}
	if _, _, err := CheckVersion(root, "99.99.99"); err == nil {
		t.Fatal("expected error for mismatched expected version")
	}
	if _, _, err := CheckVersion(root, "not-a-version"); err == nil {
		t.Fatal("expected error for invalid expected version")
	}
}

func TestCheckVersionDetectsMismatches(t *testing.T) {
	src := repoRoot(t)
	dst := t.TempDir()
	copyCheckedFiles(t, src, dst)

	canonical, err := CanonicalVersion(dst)
	if err != nil {
		t.Fatalf("CanonicalVersion: %v", err)
	}
	bad := "9.9.9"
	replaceFile(t, filepath.Join(dst, "build", "config.yml"), canonical, bad)
	replaceFile(t, filepath.Join(dst, "frontend", "package.json"), `"version": "`+canonical+`"`, `"version": "`+bad+`"`)
	replaceFile(t, filepath.Join(dst, "build", "windows", "msix", "app_manifest.xml"), `Version="`+canonical+`.0"`, `Version="`+bad+`.0"`)
	replaceFile(t, filepath.Join(dst, "build", "ios", "Info.dev.plist"), canonical+"-dev", canonical)

	_, issues, err := CheckVersion(dst, "")
	if err != nil {
		t.Fatalf("CheckVersion: %v", err)
	}
	if len(issues) != 4 {
		t.Fatalf("got %d issues, want 4: %v", len(issues), issues)
	}
	joined := ""
	for _, issue := range issues {
		joined += issue.File + ":" + issue.Field + ":" + issue.Got + " "
	}
	for _, needle := range []string{"build/config.yml", "frontend/package.json", "build/windows/msix/app_manifest.xml", "build/ios/Info.dev.plist:CFBundleShortVersionString"} {
		if !strings.Contains(joined, needle) {
			t.Errorf("issues do not mention %s: %s", needle, joined)
		}
	}
}

func copyCheckedFiles(t *testing.T, src, dst string) {
	t.Helper()
	for _, rel := range checkedFiles {
		data, err := os.ReadFile(filepath.Join(src, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(target, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
}

func replaceFile(t *testing.T, path, oldValue, newValue string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	updated := strings.Replace(string(data), oldValue, newValue, 1)
	if updated == string(data) {
		t.Fatalf("%s does not contain %q", path, oldValue)
	}
	if err := os.WriteFile(path, []byte(updated), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
