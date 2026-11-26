package browser

import (
	"reflect"
	"testing"
)

func TestBuildDriveURL(t *testing.T) {
	base := "https://docs.google.com/document/d/abc/edit"
	if got := BuildDriveURL(base, ""); got != base {
		t.Errorf("BuildDriveURL empty email = %q, want %q", got, base)
	}
	if got := BuildDriveURL(base, "user@example.com"); got != base+"?authuser=user@example.com" {
		t.Errorf("BuildDriveURL = %q", got)
	}
	withQuery := base + "?usp=drivesdk"
	if got := BuildDriveURL(withQuery, "user@example.com"); got != withQuery+"&authuser=user@example.com" {
		t.Errorf("BuildDriveURL with existing query = %q", got)
	}
}

func TestBuildOpenCommand(t *testing.T) {
	oauthURL := "https://accounts.google.com/o/oauth2/auth?access_type=offline&client_id=abc&redirect_uri=http%3A%2F%2F127.0.0.1%3A12345%2Fcallback&response_type=code&scope=https%3A%2F%2Fwww.googleapis.com%2Fauth%2Fdrive.file&state=xyz"

	name, args := buildOpenCommand(oauthURL, "", "")
	if name != "rundll32" {
		t.Fatalf("expected rundll32 for default browser, got %q", name)
	}
	wantDefault := []string{"url.dll,FileProtocolHandler", oauthURL}
	if !reflect.DeepEqual(args, wantDefault) {
		t.Fatalf("default args = %v, want %v", args, wantDefault)
	}

	chrome := `C:\Program Files\Google\Chrome\Application\chrome.exe`
	name, args = buildOpenCommand(oauthURL, chrome, "Profile 1")
	if name != chrome {
		t.Fatalf("expected custom binary %q, got %q", chrome, name)
	}
	wantCustom := []string{"--profile-directory=Profile 1", oauthURL}
	if !reflect.DeepEqual(args, wantCustom) {
		t.Fatalf("custom args = %v, want %v", args, wantCustom)
	}
}
