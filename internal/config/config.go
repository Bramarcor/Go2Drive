package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const appDirName = "Go2Drive"

// DefaultSingleFileFolderName is the Drive subfolder used by single-file mode
// when the user has not customized it.
const DefaultSingleFileFolderName = "Archivo actual"

// SupportedExtensions lists every document extension Go2Drive can intercept
// (SPEC.md §9.2). It is the canonical list used to register Windows shell
// integrations and to remove them again during uninstall.
var SupportedExtensions = []string{
	".docx", ".doc",
	".xlsx", ".xls",
	".pptx", ".ppt",
	".csv", ".ods", ".odt", ".odp", ".rtf",
}

// Config mirrors %LOCALAPPDATA%\Go2Drive\config.json as specified in SPEC.md.
type Config struct {
	RootFolderName           string   `json:"root_folder_name"`
	RootFolderID             string   `json:"root_folder_id"`
	DateSubfoldersEnabled    bool     `json:"date_subfolders_enabled"`
	DateSubfolderMode        string   `json:"date_subfolder_mode"`
	ConvertToGoogleFormat    bool     `json:"convert_to_google_format"`
	AutoConvertLegacyFormats bool     `json:"auto_convert_legacy_formats"`
	OverwriteModifiedFiles   bool     `json:"overwrite_modified_files"`
	SingleFileMode           bool     `json:"single_file_mode"`
	SingleFileFolderName     string   `json:"single_file_folder_name"`
	EnabledExtensions        []string `json:"enabled_extensions"`
	BrowserBinaryPath        string   `json:"browser_binary_path"`
	BrowserProfileDir        string   `json:"browser_profile_dir"`
	CopyLinkToClipboard      bool     `json:"copy_link_to_clipboard"`
	TrashLocalAfterUpload    bool     `json:"trash_local_after_upload"`
	StartWithWindows         bool     `json:"start_with_windows"`
	ContextMenuEnabled       bool     `json:"context_menu_enabled"`
	SendToShortcutEnabled    bool     `json:"sendto_shortcut_enabled"`
	CustomClientID           string   `json:"custom_client_id"`
	CustomClientSecret       string   `json:"custom_client_secret"`
	AutoCheckUpdates         bool     `json:"auto_check_updates"`
	UpdateChannel            string   `json:"update_channel"`
}

// DefaultConfig returns a Config initialized with the default application values.
func DefaultConfig() *Config {
	return &Config{
		RootFolderName:           "Go2Drive",
		RootFolderID:             "",
		DateSubfoldersEnabled:    false,
		DateSubfolderMode:        "monthly",
		ConvertToGoogleFormat:    false,
		AutoConvertLegacyFormats: true,
		OverwriteModifiedFiles:   false,
		SingleFileMode:           false,
		SingleFileFolderName:     DefaultSingleFileFolderName,
		EnabledExtensions:        []string{".docx", ".doc", ".xlsx", ".xls", ".pptx", ".ppt"},
		BrowserBinaryPath:        "",
		BrowserProfileDir:        "",
		CopyLinkToClipboard:      false,
		TrashLocalAfterUpload:    false,
		StartWithWindows:         true,
		ContextMenuEnabled:       true,
		SendToShortcutEnabled:    true,
		CustomClientID:           "",
		CustomClientSecret:       "",
		AutoCheckUpdates:         true,
		UpdateChannel:            "stable",
	}
}

// DataDir returns the per-user Go2Drive data directory under %LOCALAPPDATA%.
func DataDir() (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve user home dir: %w", err)
		}
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(localAppData, appDirName), nil
}

// EnsureDataDir creates the %LOCALAPPDATA%\Go2Drive directory if it does not exist.
func EnsureDataDir() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create data dir %q: %w", dir, err)
	}
	return dir, nil
}

// ConfigPath returns the path to config.json inside the given data directory.
func ConfigPath(dataDir string) string {
	return filepath.Join(dataDir, "config.json")
}

// LogPath returns the path to app.log inside the given data directory.
func LogPath(dataDir string) string {
	return filepath.Join(dataDir, "app.log")
}

// DBPath returns the path to history.db inside the given data directory.
func DBPath(dataDir string) string {
	return filepath.Join(dataDir, "history.db")
}

// TokenPath returns the path to token.json inside the given data directory.
func TokenPath(dataDir string) string {
	return filepath.Join(dataDir, "token.json")
}

// IconPath returns the path to the application icon (.ico) written inside the
// data directory. Registry entries and toasts point at this file instead of the
// executable, so the icon never depends on the binary's resource index, on the
// executable location, or on the build having embedded the .syso.
func IconPath(dataDir string) string {
	return filepath.Join(dataDir, "app.ico")
}

// IconsDir returns the directory that holds the per-file-type icons used by the
// shell associations (docx/xlsx/pptx/generic).
func IconsDir(dataDir string) string {
	return filepath.Join(dataDir, "icons")
}

// Load reads config.json from path. If the file does not exist, it creates one
// with DefaultConfig() and returns those defaults.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := DefaultConfig()
			if saveErr := Save(path, cfg); saveErr != nil {
				return cfg, fmt.Errorf("create default config %q: %w", path, saveErr)
			}
			return cfg, nil
		}
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	cfg := DefaultConfig()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config %q: %w", path, err)
	}
	return cfg, nil
}

// Save writes cfg atomically to path using a temporary file and os.Rename.
func Save(path string, cfg *Config) error {
	if cfg == nil {
		return errors.New("cannot save nil config")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("ensure config directory %q: %w", dir, err)
	}

	payload, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	payload = append(payload, '\n')

	tmpPath := path + ".tmp"
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("open temp config %q: %w", tmpPath, err)
	}

	writeErr := func() error {
		if _, err := f.Write(payload); err != nil {
			return fmt.Errorf("write temp config %q: %w", tmpPath, err)
		}
		if err := f.Sync(); err != nil {
			return fmt.Errorf("sync temp config %q: %w", tmpPath, err)
		}
		return f.Close()
	}()
	if writeErr != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return writeErr
	}

	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename temp config %q to %q: %w", tmpPath, path, err)
	}
	return nil
}
