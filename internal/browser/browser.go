//go:build windows

package browser

import (
	"fmt"
	"os/exec"
	"strings"

	"go2drive/internal/win32"
)

// Open launches a URL in the user's configured browser/profile, or the system default.
// With no explicit browser it uses ShellExecuteW (the same path as double-clicking
// a link in Explorer), which is more reliable than spawning rundll32 and reports
// a real failure code. rundll32 remains as a fallback for unusual shell setups.
// If browserProfileDir is non-empty, --profile-directory is passed directly to the
// browser binary.
func Open(url, browserBinaryPath, browserProfileDir string) error {
	if browserBinaryPath == "" {
		if err := win32.ShellOpen(url); err == nil {
			return nil
		}
		return openWithCommand(url, "", nil)
	}

	args := make([]string, 0, 2)
	if browserProfileDir != "" {
		args = append(args, fmt.Sprintf("--profile-directory=%s", browserProfileDir))
	}
	args = append(args, url)

	if err := openWithCommand(url, browserBinaryPath, args); err != nil {
		// A stale/uninstalled browser path must not stop the document from
		// opening: fall back to the system default.
		if fallbackErr := win32.ShellOpen(url); fallbackErr == nil {
			return nil
		}
		return fmt.Errorf("open browser %q: %w", browserBinaryPath, err)
	}
	return nil
}

func openWithCommand(url, binary string, args []string) error {
	if binary == "" {
		binary, args = buildOpenCommand(url, "", "")
	}
	cmd := exec.Command(binary, args...)
	if err := cmd.Start(); err != nil {
		return err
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
