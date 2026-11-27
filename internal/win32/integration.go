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
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	shell32DLL                = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteW         = shell32DLL.NewProc("ShellExecuteW")
	swShowNormal      uintptr = 1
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
//
// iconPath points at the .ico file written in the data directory. When it is
// empty the icon falls back to the executable resource index 0.
func SetContextMenu(exePath, iconPath string, enabled bool, extensions []string) error {
	iconValue := shellIconValue(exePath, iconPath)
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
		if err := k.SetStringValue("Icon", iconValue); err != nil {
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

// SendToShortcutPath returns the SendTo shortcut created for Go2Drive.
func SendToShortcutPath() (string, error) {
	sendTo := os.Getenv("APPDATA")
	if sendTo == "" {
		return "", errors.New("APPDATA is not set")
	}
	return filepath.Join(sendTo, "Microsoft", "Windows", "SendTo", "Abrir con Go2Drive.lnk"), nil
}

// RemoveSendToShortcut deletes the SendTo shortcut if it exists.
func RemoveSendToShortcut() error {
	lnkPath, err := SendToShortcutPath()
	if err != nil {
		return err
	}
	if err := os.Remove(lnkPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove SendTo shortcut: %w", err)
	}
	return nil
}

// SetSendToShortcut creates or removes the SendTo shortcut used by Explorer.
// The shortcut icon comes from iconPath (the data directory .ico) so it stays
// correct even when the executable is replaced or moved.
func SetSendToShortcut(exePath, iconPath string, enabled bool) error {
	lnkPath, err := SendToShortcutPath()
	if err != nil {
		return err
	}

	if !enabled {
		return RemoveSendToShortcut()
	}

	if _, err := os.Stat(lnkPath); err == nil {
		// Avoid spawning PowerShell on every daemon start when the shortcut
		// already exists.
		return nil
	}

	if err := os.MkdirAll(filepath.Dir(lnkPath), 0o755); err != nil {
		return fmt.Errorf("create SendTo directory: %w", err)
	}

	// IconLocation is stored as "path,index" without quotes; the shell splits on
	// the last comma, so spaces in the path are fine.
	iconLocation := exePath + ",0"
	if iconPath != "" {
		iconLocation = iconPath + ",0"
	}

	script := fmt.Sprintf(
		`$ws = New-Object -ComObject WScript.Shell; `+
			`$s = $ws.CreateShortcut('%s'); `+
			`$s.TargetPath = '%s'; `+
			`$s.IconLocation = '%s'; `+
			`$s.Save()`,
		psQuote(lnkPath), psQuote(exePath), psQuote(iconLocation),
	)
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("create SendTo shortcut: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// FileAssociation maps one extension to the ProgID and icon Windows shows for it.
type FileAssociation struct {
	// Extension is normalized (".docx").
	Extension string
	// ProgID is the HKCU\Software\Classes key that defines the file type.
	ProgID string
	// Description is the human readable name stored in the ProgID key.
	Description string
	// IconPath is the .ico file used as the type's DefaultIcon.
	IconPath string
}

// RegisterDefaultApp advertises Go2Drive in HKCU\Software\RegisteredApplications,
// registers one ProgID per file family (Word, Excel, PowerPoint, generic) and
// adds the executable to Windows' “Open with” list for every enabled extension.
// Windows still requires the user to confirm the association in Settings because
// UserChoice is OS-protected.
//
// appIconPath is the Go2Drive application icon, used for the executable entry in
// "Open with"; each association carries its own per-family .ico.
func RegisterDefaultApp(exePath, appIconPath string, associations []FileAssociation) error {
	exeName := filepath.Base(exePath)
	appIconValue := shellIconValue(exePath, appIconPath)
	commandValue := fmt.Sprintf("\"%s\" \"%%1\"", exePath)

	var errs []error
	addErr := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	// 1. HKCU\Software\RegisteredApplications
	apps, _, err := registry.CreateKey(registry.CURRENT_USER, registeredApps, registry.SET_VALUE)
	if err != nil {
		addErr(fmt.Errorf("open RegisteredApplications key: %w", err))
	} else {
		addErr(apps.SetStringValue("Go2Drive", capabilitiesPath))
		_ = apps.Close()
	}

	// 2. Capabilities + FileAssociations. Value names MUST include the dot
	// (e.g. ".docx"); otherwise Windows ignores the association.
	caps, _, err := registry.CreateKey(registry.CURRENT_USER, capabilitiesPath, registry.SET_VALUE)
	if err != nil {
		addErr(fmt.Errorf("create capabilities key: %w", err))
	} else {
		addErr(caps.SetStringValue("ApplicationName", "Go2Drive"))
		addErr(caps.SetStringValue("ApplicationDescription", "Abre documentos locales en Google Drive"))
		addErr(caps.SetStringValue("ApplicationIcon", appIconValue))
		_ = caps.Close()
	}

	assoc, _, err := registry.CreateKey(registry.CURRENT_USER, capabilitiesPath+`\FileAssociations`, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		addErr(fmt.Errorf("create file associations key: %w", err))
	} else {
		// Drop stale entries first so disabling an extension also removes it from
		// Windows Settings. QUERY_VALUE is required to enumerate them.
		if names, listErr := assoc.ReadValueNames(-1); listErr == nil {
			for _, name := range names {
				_ = assoc.DeleteValue(name)
			}
		}
		for _, association := range associations {
			ext := normalizeExt(association.Extension)
			if ext == "" {
				continue
			}
			addErr(assoc.SetStringValue(ext, association.ProgID))
		}
		_ = assoc.Close()
	}

	// 3. One ProgID per file family, each with its own DefaultIcon.
	registered := make(map[string]bool, len(associations))
	for _, association := range associations {
		if association.ProgID == "" || registered[association.ProgID] {
			continue
		}
		registered[association.ProgID] = true

		progPath := `Software\Classes\` + association.ProgID
		pk, _, keyErr := registry.CreateKey(registry.CURRENT_USER, progPath, registry.SET_VALUE)
		if keyErr != nil {
			addErr(fmt.Errorf("create ProgID %s: %w", association.ProgID, keyErr))
			continue
		}
		_ = pk.SetStringValue("", association.Description)
		_ = pk.SetStringValue("Application", exeName)
		_ = pk.Close()

		iconKey, _, iconErr := registry.CreateKey(registry.CURRENT_USER, progPath+`\DefaultIcon`, registry.SET_VALUE)
		if iconErr != nil {
			addErr(fmt.Errorf("create DefaultIcon for %s: %w", association.ProgID, iconErr))
		} else {
			addErr(iconKey.SetStringValue("", shellIconValue(exePath, association.IconPath)))
			_ = iconKey.Close()
		}

		cmdKey, _, cmdErr := registry.CreateKey(registry.CURRENT_USER, progPath+`\shell\open\command`, registry.SET_VALUE)
		if cmdErr != nil {
			addErr(fmt.Errorf("create command for %s: %w", association.ProgID, cmdErr))
		} else {
			addErr(cmdKey.SetStringValue("", commandValue))
			_ = cmdKey.Close()
		}
	}

	// 4. Applications\<exe> makes Go2Drive show up in the "Open with" dialog
	// instead of the Microsoft Store suggestion.
	appPath := `Software\Classes\Applications\` + exeName
	if ak, _, err := registry.CreateKey(registry.CURRENT_USER, appPath, registry.SET_VALUE); err == nil {
		_ = ak.SetStringValue("FriendlyAppName", "Go2Drive")
		_ = ak.SetStringValue("ApplicationIcon", appIconValue)
		_ = ak.Close()
	}
	if ck, _, err := registry.CreateKey(registry.CURRENT_USER, appPath+`\shell\open\command`, registry.SET_VALUE); err == nil {
		addErr(ck.SetStringValue("", commandValue))
		_ = ck.Close()
	}
	if st, _, err := registry.CreateKey(registry.CURRENT_USER, appPath+`\SupportedTypes`, registry.SET_VALUE|registry.QUERY_VALUE); err == nil {
		if names, listErr := st.ReadValueNames(-1); listErr == nil {
			for _, name := range names {
				_ = st.DeleteValue(name)
			}
		}
		for _, association := range associations {
			ext := normalizeExt(association.Extension)
			if ext == "" {
				continue
			}
			addErr(st.SetStringValue(ext, ""))
		}
		_ = st.Close()
	}

	// 5. App Paths helps Windows resolve the executable when Settings/Explorer
	// look the application up by name.
	if ap, _, err := registry.CreateKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\App Paths\`+exeName, registry.SET_VALUE); err == nil {
		addErr(ap.SetStringValue("", exePath))
		_ = ap.Close()
	}

	// 6. Per-extension OpenWithProgids/OpenWithList. This is what populates the
	// context menu's "Open with" submenu for each file type.
	for _, association := range associations {
		ext := normalizeExt(association.Extension)
		if ext == "" {
			continue
		}
		if owp, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+ext+`\OpenWithProgids`, registry.SET_VALUE); err == nil {
			// Remove the pre-family ProgID so Explorer does not keep a stale
			// entry next to the new one.
			if association.ProgID != progID {
				_ = owp.DeleteValue(progID)
			}
			_ = owp.SetStringValue(association.ProgID, "")
			_ = owp.Close()
		}
		if owl, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+ext+`\OpenWithList`, registry.SET_VALUE); err == nil {
			_ = owl.SetStringValue(exeName, "")
			_ = owl.Close()
		}
	}

	return errors.Join(errs...)
}

// ShellOpen delegates to shell32!ShellExecuteW with the "open" verb. Unlike
// spawning explorer.exe/rundll32 this correctly handles folders, URLs and
// ms-settings: URIs, and reports a real error code when nothing handles it.
func ShellOpen(target string) error {
	if strings.TrimSpace(target) == "" {
		return errors.New("empty shell target")
	}
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return fmt.Errorf("encode shell verb: %w", err)
	}
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return fmt.Errorf("encode shell target %q: %w", target, err)
	}

	ret, _, callErr := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0,
		0,
		swShowNormal,
	)
	if ret <= 32 {
		if callErr != nil && callErr != syscall.Errno(0) {
			return fmt.Errorf("ShellExecuteW(%q) failed with code %d: %w", target, ret, callErr)
		}
		return fmt.Errorf("ShellExecuteW(%q) failed with code %d", target, ret)
	}
	return nil
}

// OpenDefaultAppsSettings opens the Windows Settings page filtered to Go2Drive.
func OpenDefaultAppsSettings() error {
	return ShellOpen("ms-settings:defaultapps?registeredAppUser=Go2Drive")
}

// OpenFolder opens a directory in Windows Explorer.
func OpenFolder(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("empty folder path")
	}
	return ShellOpen(path)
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

// shellIconValue formats the "Icon" value used by shell registry entries as
// "C:\path\file,0". The .ico file in the data directory is preferred; the
// executable resource is only a fallback when the file is unavailable.
func shellIconValue(exePath, iconPath string) string {
	if iconPath != "" {
		return fmt.Sprintf("\"%s\",0", iconPath)
	}
	return fmt.Sprintf("\"%s\",0", exePath)
}

func psQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}
