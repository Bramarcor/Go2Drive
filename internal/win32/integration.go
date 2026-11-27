//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

const (
	// AppAUMID is the AppUserModelID registered for Go2Drive toast notifications.
	AppAUMID = "Go2Drive.App"

	runKeyPath       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName     = "Go2Drive"
	registeredApps   = `Software\RegisteredApplications`
	capabilitiesPath = `Software\Go2Drive\Capabilities`
	progID           = "Go2Drive.Document"
)

// RegisterAUMID writes HKCU\Software\Classes\AppUserModelId\Go2Drive.App so
// Windows shows the Go2Drive name and icon in toast notifications.
func RegisterAUMID(iconPath string) error {
	keyPath := `Software\Classes\AppUserModelId\` + AppAUMID
	k, _, err := registry.CreateKey(registry.CURRENT_USER, keyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create AUMID key: %w", err)
	}
	defer k.Close()

	if err := k.SetStringValue("DisplayName", "Go2Drive"); err != nil {
		return fmt.Errorf("set AUMID DisplayName: %w", err)
	}
	if iconPath != "" {
		if err := k.SetStringValue("IconUri", iconPath); err != nil {
			return fmt.Errorf("set AUMID IconUri: %w", err)
		}
	}
	return nil
}

// SetStartWithWindows enables or disables the HKCU Run entry.
func SetStartWithWindows(exePath string, enabled bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open Run registry key: %w", err)
	}
	defer k.Close()

	if !enabled {
		if err := k.DeleteValue(runValueName); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete Run value: %w", err)
		}
		return nil
	}
	command := fmt.Sprintf("\"%s\" --minimized", exePath)
	if err := k.SetStringValue(runValueName, command); err != nil {
		return fmt.Errorf("set Run value: %w", err)
	}
	return nil
}

// SetContextMenu registers or removes the right-click "Abrir con Go2Drive"
// entry for each enabled extension under HKCU\Software\Classes.
func SetContextMenu(exePath string, enabled bool, extensions []string) error {
	var errs []error
	for _, ext := range extensions {
		ext = normalizeExt(ext)
		if ext == "" {
			continue
		}
		parent := `Software\Classes\SystemFileAssociations\` + ext + `\shell\OpenInGo2Drive`
		command := parent + `\command`

		if !enabled {
			// Delete the child key first so DeleteKey does not fail with
			// "key has subkeys".
			if err := registry.DeleteKey(registry.CURRENT_USER, command); err != nil && !errors.Is(err, registry.ErrNotExist) {
				errs = append(errs, fmt.Errorf("delete context menu command for %s: %w", ext, err))
			}
			if err := registry.DeleteKey(registry.CURRENT_USER, parent); err != nil && !errors.Is(err, registry.ErrNotExist) {
				errs = append(errs, fmt.Errorf("delete context menu for %s: %w", ext, err))
			}
			continue
		}

		k, _, err := registry.CreateKey(registry.CURRENT_USER, parent, registry.SET_VALUE)
		if err != nil {
			errs = append(errs, fmt.Errorf("create context menu for %s: %w", ext, err))
			continue
		}
		if err := k.SetStringValue("", "Abrir con Go2Drive"); err != nil {
			errs = append(errs, fmt.Errorf("set context menu label for %s: %w", ext, err))
		}
		if err := k.SetStringValue("Icon", fmt.Sprintf("\"%s\",0", exePath)); err != nil {
			errs = append(errs, fmt.Errorf("set context menu icon for %s: %w", ext, err))
		}
		_ = k.Close()

		ck, _, err := registry.CreateKey(registry.CURRENT_USER, command, registry.SET_VALUE)
		if err != nil {
			errs = append(errs, fmt.Errorf("create context menu command for %s: %w", ext, err))
			continue
		}
		if err := ck.SetStringValue("", fmt.Sprintf("\"%s\" \"%%1\"", exePath)); err != nil {
			errs = append(errs, fmt.Errorf("set context menu command for %s: %w", ext, err))
		}
		_ = ck.Close()
	}
	return errors.Join(errs...)
}

// SetSendToShortcut creates or removes the SendTo shortcut used by Explorer.
func SetSendToShortcut(exePath string, enabled bool) error {
	sendTo := os.Getenv("APPDATA")
	if sendTo == "" {
		return errors.New("APPDATA is not set")
	}
	lnkPath := filepath.Join(sendTo, "Microsoft", "Windows", "SendTo", "Abrir con Go2Drive.lnk")

	if !enabled {
		if err := os.Remove(lnkPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove SendTo shortcut: %w", err)
		}
		return nil
	}

	if _, err := os.Stat(lnkPath); err == nil {
		// Avoid spawning PowerShell on every daemon start when the shortcut
		// already exists.
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(lnkPath), 0o755); err != nil {
		return fmt.Errorf("create SendTo directory: %w", err)
	}

	script := fmt.Sprintf(
		`$ws = New-Object -ComObject WScript.Shell; `+
			`$s = $ws.CreateShortcut('%s'); `+
			`$s.TargetPath = '%s'; `+
			`$s.IconLocation = '%s,0'; `+
			`$s.Save()`,
		psQuote(lnkPath), psQuote(exePath), psQuote(exePath),
	)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create SendTo shortcut: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RegisterDefaultApp advertises Go2Drive in HKCU\Software\RegisteredApplications
// and registers the Go2Drive.Document ProgID. Windows still requires the user to
// confirm the association in Settings (UserChoice is OS-protected).
func RegisterDefaultApp(exePath string, extensions []string) error {
	apps, _, err := registry.CreateKey(registry.CURRENT_USER, registeredApps, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open RegisteredApplications key: %w", err)
	}
	if err := apps.SetStringValue("Go2Drive", capabilitiesPath); err != nil {
		_ = apps.Close()
		return fmt.Errorf("register application: %w", err)
	}
	_ = apps.Close()

	caps, _, err := registry.CreateKey(registry.CURRENT_USER, capabilitiesPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create capabilities key: %w", err)
	}
	_ = caps.SetStringValue("ApplicationName", "Go2Drive")
	_ = caps.SetStringValue("ApplicationDescription", "Abre documentos locales en Google Drive")
	_ = caps.Close()

	assoc, _, err := registry.CreateKey(registry.CURRENT_USER, capabilitiesPath+`\FileAssociations`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create file associations key: %w", err)
	}
	for _, ext := range extensions {
		ext = normalizeExt(ext)
		if ext == "" {
			continue
		}
		if err := assoc.SetStringValue(strings.TrimPrefix(ext, "."), progID); err != nil {
			_ = assoc.Close()
			return fmt.Errorf("set file association for %s: %w", ext, err)
		}
	}
	_ = assoc.Close()

	progPath := `Software\Classes\` + progID
	pk, _, err := registry.CreateKey(registry.CURRENT_USER, progPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create ProgID key: %w", err)
	}
	_ = pk.SetStringValue("", "Documento abrible con Go2Drive")
	_ = pk.Close()

	iconKey, _, err := registry.CreateKey(registry.CURRENT_USER, progPath+`\DefaultIcon`, registry.SET_VALUE)
	if err == nil {
		_ = iconKey.SetStringValue("", fmt.Sprintf("\"%s\",0", exePath))
		_ = iconKey.Close()
	}

	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, progPath+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create ProgID command key: %w", err)
	}
	defer cmdKey.Close()
	if err := cmdKey.SetStringValue("", fmt.Sprintf("\"%s\" \"%%1\"", exePath)); err != nil {
		return fmt.Errorf("set ProgID command: %w", err)
	}
	return nil
}

// OpenDefaultAppsSettings opens the Windows Settings page filtered to Go2Drive.
func OpenDefaultAppsSettings() error {
	cmd := exec.Command("rundll32", "url.dll,FileProtocolHandler",
		"ms-settings:defaultapps?registeredAppUser=Go2Drive")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open default apps settings: %w", err)
	}
	return cmd.Process.Release()
}

// OpenFolder opens a directory in Windows Explorer.
func OpenFolder(path string) error {
	cmd := exec.Command("explorer.exe", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("open folder %q: %w", path, err)
	}
	return cmd.Process.Release()
}

func normalizeExt(ext string) string {
	ext = strings.TrimSpace(strings.ToLower(ext))
	if ext == "" {
		return ""
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	return ext
}

func psQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}
