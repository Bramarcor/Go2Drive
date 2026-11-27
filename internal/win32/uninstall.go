//go:build windows

package win32

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// go2driveProgIDs lists every ProgID RegisterDefaultApp may have created.
// They are per file family (Word/Excel/PowerPoint) plus the generic document.
var go2driveProgIDs = []string{
	progID,
	"Go2Drive.Document.Word",
	"Go2Drive.Document.Excel",
	"Go2Drive.Document.PowerPoint",
}

// RemoveAllIntegration deletes every HKCU entry and shortcut created by
// Go2Drive: Run key, per-extension context menu, SendTo shortcut, AUMID,
// RegisteredApplications/Capabilities, ProgIDs, "Open with" entries and
// App Paths. It never touches HKEY_LOCAL_MACHINE.
//
// extensions should contain every extension the application may have
// registered (normally config.SupportedExtensions), not only the currently
// enabled ones, so stale entries from a previous configuration are removed too.
func RemoveAllIntegration(extensions []string) error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}

	normalized := normalizeExtensions(extensions)

	if err := SetStartWithWindows("", false); err != nil {
		add(err)
	}
	for _, ext := range normalized {
		add(removeContextMenu(ext))
	}
	if err := RemoveSendToShortcut(); err != nil {
		add(err)
	}

	exeName := "Go2Drive.exe"
	if exe, err := os.Executable(); err == nil {
		exeName = filepath.Base(exe)
	}

	// HKCU\Software\RegisteredApplications -> Go2Drive
	if k, err := registry.OpenKey(registry.CURRENT_USER, registeredApps, registry.SET_VALUE); err == nil {
		if delErr := k.DeleteValue("Go2Drive"); delErr != nil && !errors.Is(delErr, registry.ErrNotExist) {
			add(fmt.Errorf("delete RegisteredApplications entry: %w", delErr))
		}
		_ = k.Close()
	} else if !errors.Is(err, registry.ErrNotExist) {
		add(fmt.Errorf("open RegisteredApplications key: %w", err))
	}

	// Toast identity.
	add(deleteRegistryTree(`Software\Classes\AppUserModelId\` + AppAUMID))

	// Capabilities tree (ApplicationName/Icon/FileAssociations).
	add(deleteRegistryTree(`Software\Go2Drive`))

	// ProgIDs and their DefaultIcon/shell/open/command children.
	for _, prog := range go2driveProgIDs {
		add(deleteRegistryTree(`Software\Classes\` + prog))
	}

	// "Open with" application registration.
	add(deleteRegistryTree(`Software\Classes\Applications\` + exeName))

	// App Paths lookup used by Settings/Explorer.
	add(deleteRegistryTree(`Software\Microsoft\Windows\CurrentVersion\App Paths\` + exeName))

	// Remove only the values Go2Drive added to the per-extension OpenWith
	// keys; the keys themselves may belong to Windows or other handlers.
	for _, ext := range normalized {
		add(removeOpenWithEntries(ext, exeName))
	}

	NotifyShellAssociationsChanged()
	return errors.Join(errs...)
}

func removeContextMenu(ext string) error {
	parent := `Software\Classes\SystemFileAssociations\` + ext + `\shell\OpenInGo2Drive`

	var errs []error
	if err := registry.DeleteKey(registry.CURRENT_USER, parent+`\command`); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, fmt.Errorf("delete context menu command for %s: %w", ext, err))
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, parent); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, fmt.Errorf("delete context menu for %s: %w", ext, err))
	}
	return errors.Join(errs...)
}

func removeOpenWithEntries(ext, exeName string) error {
	var errs []error

	progPath := `Software\Classes\` + ext + `\OpenWithProgids`
	if k, err := registry.OpenKey(registry.CURRENT_USER, progPath, registry.QUERY_VALUE|registry.SET_VALUE); err == nil {
		names, listErr := k.ReadValueNames(-1)
		if listErr != nil {
			errs = append(errs, fmt.Errorf("list OpenWithProgids for %s: %w", ext, listErr))
		}
		for _, name := range names {
			if !strings.HasPrefix(name, "Go2Drive.") {
				continue
			}
			if delErr := k.DeleteValue(name); delErr != nil && !errors.Is(delErr, registry.ErrNotExist) {
				errs = append(errs, fmt.Errorf("delete OpenWithProgids %s for %s: %w", name, ext, delErr))
			}
		}
		_ = k.Close()
	} else if !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, fmt.Errorf("open OpenWithProgids for %s: %w", ext, err))
	}

	listPath := `Software\Classes\` + ext + `\OpenWithList`
	if k, err := registry.OpenKey(registry.CURRENT_USER, listPath, registry.SET_VALUE); err == nil {
		if delErr := k.DeleteValue(exeName); delErr != nil && !errors.Is(delErr, registry.ErrNotExist) {
			errs = append(errs, fmt.Errorf("delete OpenWithList entry for %s: %w", ext, delErr))
		}
		_ = k.Close()
	} else if !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, fmt.Errorf("open OpenWithList for %s: %w", ext, err))
	}

	return errors.Join(errs...)
}

// RemoveOpenWithEntries removes Go2Drive from the "Open with" list of each
// extension without touching other handlers. It is used when the user disables
// an extension so the entry does not linger after the checkbox is turned off.
func RemoveOpenWithEntries(extensions []string) error {
	exeName := "Go2Drive.exe"
	if exe, err := os.Executable(); err == nil {
		exeName = filepath.Base(exe)
	}

	var errs []error
	for _, ext := range normalizeExtensions(extensions) {
		if err := removeOpenWithEntries(ext, exeName); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// deleteRegistryTree recursively deletes path and all of its subkeys. Missing
// keys are treated as already removed.
func deleteRegistryTree(path string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.READ)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("open registry key %q: %w", path, err)
	}
	names, listErr := k.ReadSubKeyNames(-1)
	_ = k.Close()
	if listErr != nil {
		return fmt.Errorf("list subkeys of %q: %w", path, listErr)
	}

	var errs []error
	for _, name := range names {
		if childErr := deleteRegistryTree(path + `\` + name); childErr != nil {
			errs = append(errs, childErr)
		}
	}
	if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
		errs = append(errs, fmt.Errorf("delete registry key %q: %w", path, err))
	}
	return errors.Join(errs...)
}

func normalizeExtensions(extensions []string) []string {
	seen := make(map[string]bool, len(extensions))
	out := make([]string, 0, len(extensions))
	for _, ext := range extensions {
		ext = normalizeExt(ext)
		if ext == "" || seen[ext] {
			continue
		}
		seen[ext] = true
		out = append(out, ext)
	}
	return out
}
