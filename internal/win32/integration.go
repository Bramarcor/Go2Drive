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

// RegisterDefaultApp advertises Go2Drive in HKCU\Software\RegisteredApplications,
// registers the Go2Drive.Document ProgID, and adds the executable to Windows'
// “Open with” list for every enabled extension. Windows still requires the user
// to confirm the association in Settings because UserChoice is OS-protected.
func RegisterDefaultApp(exePath string, extensions []string) error {
	exeName := filepath.Base(exePath)
	iconValue := fmt.Sprintf("\"%s\",0", exePath)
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
		addErr(caps.SetStringValue("ApplicationIcon", iconValue))
		_ = caps.Close()
	}

	assoc, _, err := registry.CreateKey(registry.CURRENT_USER, capabilitiesPath+`\FileAssociations`, registry.SET_VALUE)
	if err != nil {
		addErr(fmt.Errorf("create file associations key: %w", err))
	} else {
		for _, ext := range extensions {
			ext = normalizeExt(ext)
			if ext == "" {
				continue
			}
			addErr(assoc.SetStringValue(ext, progID))
		}
		_ = assoc.Close()
	}

	// 3. ProgID definition used by both Settings and Explorer.
	progPath := `Software\Classes\` + progID
	pk, _, err := registry.CreateKey(registry.CURRENT_USER, progPath, registry.SET_VALUE)
	if err != nil {
		addErr(fmt.Errorf("create ProgID key: %w", err))
	} else {
		_ = pk.SetStringValue("", "Documento abrible con Go2Drive")
		_ = pk.SetStringValue("Application", exeName)
		_ = pk.Close()
	}

	iconKey, _, err := registry.CreateKey(registry.CURRENT_USER, progPath+`\DefaultIcon`, registry.SET_VALUE)
	if err == nil {
		addErr(iconKey.SetStringValue("", iconValue))
		_ = iconKey.Close()
	}

	cmdKey, _, err := registry.CreateKey(registry.CURRENT_USER, progPath+`\shell\open\command`, registry.SET_VALUE)
	if err != nil {
		addErr(fmt.Errorf("create ProgID command key: %w", err))
	} else {
		addErr(cmdKey.SetStringValue("", commandValue))
		_ = cmdKey.Close()
	}

	// 4. Applications\<exe> makes Go2Drive show up in the "Open with" dialog
	// instead of the Microsoft Store suggestion.
	appPath := `Software\Classes\Applications\` + exeName
	if ak, _, err := registry.CreateKey(registry.CURRENT_USER, appPath, registry.SET_VALUE); err == nil {
		_ = ak.SetStringValue("FriendlyAppName", "Go2Drive")
		_ = ak.SetStringValue("ApplicationIcon", iconValue)
		_ = ak.Close()
	}
	if ck, _, err := registry.CreateKey(registry.CURRENT_USER, appPath+`\shell\open\command`, registry.SET_VALUE); err == nil {
		addErr(ck.SetStringValue("", commandValue))
		_ = ck.Close()
	}
	if st, _, err := registry.CreateKey(registry.CURRENT_USER, appPath+`\SupportedTypes`, registry.SET_VALUE); err == nil {
		for _, ext := range extensions {
			ext = normalizeExt(ext)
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
	for _, ext := range extensions {
		ext = normalizeExt(ext)
		if ext == "" {
			continue
		}
		if owp, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Classes\`+ext+`\OpenWithProgids`, registry.SET_VALUE); err == nil {
			_ = owp.SetStringValue(progID, "")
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

func psQuote(s string) string {
	return strings.ReplaceAll(s, "'", "''")
}
