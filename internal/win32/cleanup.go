//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// RemoveDataDir deletes the Go2Drive data directory. Because the daemon keeps
// app.log/history.db open until it exits, the removal is retried for wait and,
// if files are still locked, delegated to a detached PowerShell process that
// retries shortly after this process has terminated.
func RemoveDataDir(dir string, wait time.Duration) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return errors.New("empty data directory")
	}

	deadline := time.Now().Add(wait)
	var lastErr error
	for {
		lastErr = os.RemoveAll(dir)
		if lastErr == nil {
			if _, statErr := os.Stat(dir); errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(150 * time.Millisecond)
	}

	if err := scheduleDataDirRemoval(dir); err != nil {
		if lastErr != nil {
			return fmt.Errorf("remove data directory %q: %v; schedule delayed removal: %w", dir, lastErr, err)
		}
		return fmt.Errorf("schedule delayed removal of %q: %w", dir, err)
	}
	return nil
}

// scheduleDataDirRemoval starts a detached shell that waits for the daemon to
// release its file handles and then deletes dir.
func scheduleDataDirRemoval(dir string) error {
	script := fmt.Sprintf(
		"Start-Sleep -Milliseconds 1500; Remove-Item -LiteralPath '%s' -Recurse -Force -ErrorAction SilentlyContinue",
		psQuote(dir),
	)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW,
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start delayed cleanup: %w", err)
	}
	if err := cmd.Process.Release(); err != nil {
		return fmt.Errorf("release delayed cleanup handle: %w", err)
	}
	return nil
}
