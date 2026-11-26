//go:build windows

package browser

import (
	"fmt"
	"os/exec"
	"strings"
)

// Open launches a URL in the user's configured browser/profile, or the system default.
// If browserBinaryPath is empty, the system default browser is used via rundll32
// url.dll,FileProtocolHandler so query parameters containing '&' are never truncated by cmd.exe.
// If browserProfileDir is non-empty, --profile-directory is passed directly to the browser binary.
func Open(url, browserBinaryPath, browserProfileDir string) error {
	name, args := buildOpenCommand(url, browserBinaryPath, browserProfileDir)
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		if browserBinaryPath == "" {
			return fmt.Errorf("open default browser: %w", err)
		}
		return fmt.Errorf("open browser %q: %w", browserBinaryPath, err)
	}
	return cmd.Process.Release()
}

func buildOpenCommand(url, browserBinaryPath, browserProfileDir string) (string, []string) {
	if browserBinaryPath == "" {
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	}
	args := make([]string, 0, 2)
	if browserProfileDir != "" {
		args = append(args, fmt.Sprintf("--profile-directory=%s", browserProfileDir))
	}
	args = append(args, url)
	return browserBinaryPath, args
}

// BuildDriveURL appends ?authuser=<email> to a Drive webViewLink.
func BuildDriveURL(webViewLink, accountEmail string) string {
	if accountEmail == "" {
		return webViewLink
	}
	sep := "?"
	if strings.Contains(webViewLink, "?") {
		sep = "&"
	}
	return webViewLink + sep + "authuser=" + accountEmail
}
