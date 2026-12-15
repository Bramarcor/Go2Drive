//go:build windows

// Package ui exposes Go2Drive's configuration and maintenance operations to the
// Wails v3 frontend.
package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"go2drive/internal/auth"
	"go2drive/internal/browser"
	"go2drive/internal/config"
	"go2drive/internal/db"
	"go2drive/internal/fileicons"
	"go2drive/internal/processor"
	"go2drive/internal/tray"
	"go2drive/internal/update"
	"go2drive/internal/version"
	"go2drive/internal/win32"
)

// AuthStatus is the data shown on the "Cuenta" tab.
type AuthStatus struct {
	Connected    bool   `json:"connected"`
	AccountEmail string `json:"accountEmail"`
	Paused       bool   `json:"paused"`
	DataDir      string `json:"dataDir"`
}

// Deps bundles the dependencies required by Service.
type Deps struct {
	App             *application.App
	Auth            *auth.Manager
	Store           *db.Store
	Tray            *tray.Manager
	Queue           *processor.Queue
	Updates         *update.Manager
	Config          *config.Config
	ConfigPath      string
	DataDir         string
	Logger          *slog.Logger
	OpenAuthBrowser func(url string) error
}

// Service is registered with application.NewService(...) and bound to the UI.
type Service struct {
	app             *application.App
	authMgr         *auth.Manager
	store           *db.Store
	tray            *tray.Manager
	queue           *processor.Queue
	updates         *update.Manager
	cfg             *config.Config
	cfgPath         string
	dataDir         string
	logger          *slog.Logger
	openAuthBrowser func(string) error

	cfgMu       sync.RWMutex
	updateFocus atomic.Bool
}

// NewService builds a UI service from its dependencies. When the Wails app or
// the processing queue do not exist yet, construct with an empty Deps and call
// Configure before app.Run.
func NewService(deps Deps) *Service {
	s := &Service{}
	s.Configure(deps)
	return s
}

// Configure attaches the runtime dependencies. It is called after
// application.New so the service can be declared in application.Options.
//
//wails:ignore
func (s *Service) Configure(deps Deps) {
	logger := deps.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	cfg := deps.Config
	if cfg == nil {
		cfg = config.DefaultConfig()
	}
	s.app = deps.App
	s.authMgr = deps.Auth
	s.store = deps.Store
	s.tray = deps.Tray
	s.queue = deps.Queue
	s.updates = deps.Updates
	s.cfgMu.Lock()
	s.cfg = cfg
	s.cfgMu.Unlock()
	s.cfgPath = deps.ConfigPath
	s.dataDir = deps.DataDir
	s.logger = logger
	s.openAuthBrowser = deps.OpenAuthBrowser
}

// ServiceName implements application.ServiceName.
func (s *Service) ServiceName() string {
	return "Go2DriveUI"
}

// GetConfig returns a copy of the current configuration.
func (s *Service) GetConfig() config.Config {
	s.cfgMu.RLock()
	defer s.cfgMu.RUnlock()
	cfg := *s.cfg
	cfg.EnabledExtensions = append([]string(nil), s.cfg.EnabledExtensions...)
	return cfg
}

// SaveConfig validates and atomically persists the configuration, then applies
// Windows integration flags and notifies the rest of the daemon.
func (s *Service) SaveConfig(in config.Config) error {
	normalized := normalizeConfig(in)

	s.cfgMu.RLock()
	old := *s.cfg
	s.cfgMu.RUnlock()

	if old.RootFolderName != normalized.RootFolderName {
		// The Drive folder id belongs to the previous name; resolve it again.
		normalized.RootFolderID = ""
	}

	if err := config.Save(s.cfgPath, &normalized); err != nil {
		return err
	}

	s.cfgMu.Lock()
	s.cfg = &normalized
	s.cfgMu.Unlock()

	if s.queue != nil {
		s.queue.UpdateConfig(&normalized)
	}
	if s.authMgr != nil {
		s.authMgr.UpdateCredentials(normalized.CustomClientID, normalized.CustomClientSecret)
	}
	if s.updates != nil {
		s.updates.SetAutoCheck(normalized.AutoCheckUpdates)
	}

	if err := ApplyWindowsIntegration(normalized, s.dataDir); err != nil {
		s.logger.Warn("Windows integration partially failed", "error", err)
	}
	s.emit("config:updated", normalized)
	return nil
}

// ApplyWindowsIntegration syncs the HKCU integration entries with cfg. dataDir
// holds the .ico files the shell associations point at.
func ApplyWindowsIntegration(cfg config.Config, dataDir string) error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable path: %w", err)
	}

	var errs []error

	appIconPath := ""
	if dataDir != "" {
		appIconPath = config.IconPath(dataDir)
		if _, statErr := os.Stat(appIconPath); statErr != nil {
			appIconPath = ""
		}
	}

	// Materialize the per-family file icons. If this fails every association
	// falls back to the application icon, which still renders correctly.
	iconPaths := map[string]string{}
	if dataDir != "" {
		paths, writeErr := fileicons.WriteAll(config.IconsDir(dataDir))
		if writeErr != nil {
			errs = append(errs, writeErr)
		} else {
			iconPaths = paths
		}
	}

	if err := win32.SetStartWithWindows(exePath, cfg.StartWithWindows); err != nil {
		errs = append(errs, err)
	}
	if cfg.ContextMenuEnabled {
		if err := win32.SetContextMenu(exePath, appIconPath, true, cfg.EnabledExtensions); err != nil {
			errs = append(errs, err)
		}
		// Turning an extension off must also delete the menu entry registered
		// for it in a previous save.
		if err := win32.SetContextMenu(exePath, appIconPath, false, disabledExtensions(cfg.EnabledExtensions)); err != nil {
			errs = append(errs, err)
		}
	} else if err := win32.SetContextMenu(exePath, appIconPath, false, config.SupportedExtensions); err != nil {
		errs = append(errs, err)
	}
	if cfg.ContextMenuEnabled {
		if err := win32.RemoveOpenWithEntries(disabledExtensions(cfg.EnabledExtensions)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := win32.SetSendToShortcut(exePath, appIconPath, cfg.SendToShortcutEnabled); err != nil {
		errs = append(errs, err)
	}
	associations := buildAssociations(cfg.EnabledExtensions, iconPaths, appIconPath)
	if err := win32.RegisterDefaultApp(exePath, appIconPath, associations); err != nil {
		errs = append(errs, err)
	}
	// Explorer and Settings cache file-type icons aggressively. Without this
	// the newly registered DefaultIcon is not painted until the next sign-in.
	win32.NotifyShellAssociationsChanged()
	return errors.Join(errs...)
}

// disabledExtensions returns every supported extension that is not currently
// enabled, so stale shell entries can be removed.
func disabledExtensions(enabled []string) []string {
	active := make(map[string]bool, len(enabled))
	for _, ext := range enabled {
		active[strings.ToLower(strings.TrimSpace(ext))] = true
	}
	var out []string
	for _, ext := range config.SupportedExtensions {
		if !active[strings.ToLower(ext)] {
			out = append(out, ext)
		}
	}
	return out
}

// buildAssociations maps every enabled extension to the ProgID and icon of its
// file family.
func buildAssociations(extensions []string, iconPaths map[string]string, fallbackIcon string) []win32.FileAssociation {
	associations := make([]win32.FileAssociation, 0, len(extensions))
	for _, ext := range extensions {
		icon := fileicons.ForExtension(ext)
		iconPath := iconPaths[icon.Name]
		if iconPath == "" {
			iconPath = fallbackIcon
		}
		associations = append(associations, win32.FileAssociation{
			Extension:   ext,
			ProgID:      icon.ProgID,
			Description: icon.Description,
			IconPath:    iconPath,
		})
	}
	return associations
}

// GetAuthStatus reports the current account and interception state.
func (s *Service) GetAuthStatus() AuthStatus {
	status := AuthStatus{DataDir: s.dataDir}
	if s.authMgr != nil {
		status.Connected = s.authMgr.IsLoggedIn()
		status.AccountEmail = s.authMgr.AccountEmail()
	}
	if s.tray != nil {
		status.Paused = s.tray.IsPaused()
	}
	return status
}

// BeginLogin starts the OAuth loopback flow. When an account is already linked
// it is revoked first so the user can choose a different Google account.
func (s *Service) BeginLogin() error {
	if s.authMgr == nil {
		return errors.New("authentication is not available")
	}
	// Surface the problem instead of silently doing nothing: without real OAuth
	// credentials the browser would land on Google's "Error 401: invalid_client".
	if !s.authMgr.CredentialsConfigured() {
		s.logger.Error("cannot start login: OAuth credentials missing", "error", auth.ErrMissingCredentials)
		return auth.ErrMissingCredentials
	}
	if s.authMgr.IsLoggedIn() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.authMgr.Logout(ctx); err != nil {
			s.logger.Warn("failed to revoke previous token before re-linking", "error", err)
		}
		s.emit("auth:changed", map[string]any{"logged_in": false, "account_email": ""})
	}
	s.authMgr.TriggerLoginAsync(s.openAuthBrowser)
	return nil
}

// Logout revokes the OAuth token and removes token.json.
func (s *Service) Logout() error {
	if s.authMgr == nil {
		return errors.New("authentication is not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := s.authMgr.Logout(ctx); err != nil {
		return err
	}
	s.emit("auth:changed", map[string]any{"logged_in": false, "account_email": ""})
	return nil
}

// ListBrowsers detects Chromium browsers and their profiles.
func (s *Service) ListBrowsers() []browser.DetectedBrowser {
	return browser.DetectBrowsers()
}

// ClearHistory deletes every row from history.db and refreshes the tray submenu.
func (s *Service) ClearHistory() error {
	if s.store == nil {
		return errors.New("history is not available")
	}
	if err := s.store.DeleteAll(); err != nil {
		return err
	}
	if s.tray != nil {
		s.tray.UpdateRecentFiles(nil)
	}
	s.emit("history:updated", nil)
	return nil
}

// OpenDataDir opens %LOCALAPPDATA%\Go2Drive in Windows Explorer.
func (s *Service) OpenDataDir() error {
	return s.openShellTarget("data folder", s.dataDir)
}

// OpenDefaultAppsSettings opens the Windows "Default apps" settings page.
func (s *Service) OpenDefaultAppsSettings() error {
	return s.openShellTarget("default apps settings", "ms-settings:defaultapps?registeredAppUser=Go2Drive")
}

// ResetWindowsIntegration removes every HKCU entry and shortcut Go2Drive
// created (Run key, context menu, SendTo, AUMID, RegisteredApplications,
// ProgIDs and Open-with entries) and turns the related configuration flags
// off so a later launch does not recreate them.
//
// When deleteData is true the data directory is also removed through a
// delayed cleanup and the daemon quits.
func (s *Service) ResetWindowsIntegration(deleteData bool) error {
	if err := win32.RemoveAllIntegration(config.SupportedExtensions); err != nil {
		return err
	}

	s.cfgMu.Lock()
	s.cfg.StartWithWindows = false
	s.cfg.ContextMenuEnabled = false
	s.cfg.SendToShortcutEnabled = false
	snapshot := *s.cfg
	snapshot.EnabledExtensions = append([]string(nil), s.cfg.EnabledExtensions...)
	s.cfgMu.Unlock()

	if s.cfgPath != "" {
		if err := config.Save(s.cfgPath, &snapshot); err != nil {
			return fmt.Errorf("save configuration after integration reset: %w", err)
		}
	}

	s.emit("config:updated", snapshot)

	if deleteData && s.dataDir != "" {
		if err := win32.RemoveDataDir(s.dataDir, 0); err != nil {
			return fmt.Errorf("schedule data directory removal: %w", err)
		}
		if s.app != nil {
			// Let the binding response reach the frontend before shutting down;
			// the delayed PowerShell cleanup removes the files once the log and
			// SQLite handles are closed.
			go func() {
				time.Sleep(300 * time.Millisecond)
				s.app.Quit()
			}()
		}
	}
	return nil
}

func (s *Service) openShellTarget(label, target string) error {
	s.logger.Info("opening via shell", "target", target, "label", label)
	if err := win32.ShellOpen(target); err != nil {
		s.logger.Error("failed to open via shell", "target", target, "label", label, "error", err)
		return err
	}
	return nil
}

// SetPaused pauses or resumes file interception from the settings window.
func (s *Service) SetPaused(paused bool) error {
	if s.tray == nil {
		return errors.New("system tray is not available")
	}
	s.tray.SetPaused(paused)
	s.emit("interception:changed", map[string]any{"paused": paused})
	return nil
}

// OpenURL opens a Drive link using the configured browser/profile.
func (s *Service) OpenURL(url string) error {
	cfg := s.GetConfig()
	return browser.Open(url, cfg.BrowserBinaryPath, cfg.BrowserProfileDir)
}

// GetUpdateState returns the current updater snapshot.
func (s *Service) GetUpdateState() update.UpdateState {
	if s.updates == nil {
		return update.UpdateState{
			CurrentVersion: version.Version,
			State:          "unconfigured",
			CanSelfUpdate:  update.CanSelfUpdate(),
		}
	}
	return s.updates.State()
}

// CheckForUpdates runs a manual manifest check (clearing any skipped version).
func (s *Service) CheckForUpdates() error {
	if s.updates == nil {
		return errors.New("updates are not available")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	return s.updates.Check(ctx, false)
}

// DownloadUpdate downloads and stages the available release.
func (s *Service) DownloadUpdate() error {
	if s.updates == nil {
		return errors.New("updates are not available")
	}
	return s.updates.Download(context.Background())
}

// InstallUpdate restarts into the staged update. When uploads are active it
// returns update.ErrQueueBusy unless force is true.
func (s *Service) InstallUpdate(force bool) error {
	if s.updates == nil {
		return errors.New("updates are not available")
	}
	return s.updates.Install(context.Background(), force)
}

// SkipVersion omits an available version from future automatic notifications.
func (s *Service) SkipVersion(version string) error {
	if s.updates == nil {
		return errors.New("updates are not available")
	}
	return s.updates.Skip(version)
}

// OpenManualDownload opens the GitHub Releases page for manual downloads.
func (s *Service) OpenManualDownload() error {
	return s.OpenURL(update.ReleasePageURL)
}

// FocusUpdates marks the Updates card as the target for the next configuration
// window load.
//
//wails:ignore
func (s *Service) FocusUpdates() {
	s.updateFocus.Store(true)
}

// ConsumeUpdateFocus reports whether the settings window should open on the
// Updates card and resets the flag.
func (s *Service) ConsumeUpdateFocus() bool {
	return s.updateFocus.Swap(false)
}

func (s *Service) emit(name string, data any) {
	if s.app == nil {
		return
	}
	s.app.Event.Emit(name, data)
}

var allowedExtensions = func() map[string]bool {
	supported := make(map[string]bool, len(config.SupportedExtensions))
	for _, ext := range config.SupportedExtensions {
		supported[ext] = true
	}
	return supported
}()

func normalizeConfig(in config.Config) config.Config {
	out := in

	out.RootFolderName = strings.TrimSpace(out.RootFolderName)
	if out.RootFolderName == "" {
		out.RootFolderName = config.DefaultConfig().RootFolderName
	}

	out.SingleFileFolderName = strings.TrimSpace(out.SingleFileFolderName)
	out.SingleFileFolderName = strings.NewReplacer("/", "-", "\\", "-").Replace(out.SingleFileFolderName)
	out.SingleFileFolderName = strings.TrimSpace(out.SingleFileFolderName)
	if out.SingleFileFolderName == "" {
		out.SingleFileFolderName = config.DefaultSingleFileFolderName
	}
	if runes := []rune(out.SingleFileFolderName); len(runes) > 120 {
		out.SingleFileFolderName = strings.TrimSpace(string(runes[:120]))
	}

	switch out.DateSubfolderMode {
	case "daily", "weekly", "monthly":
	default:
		out.DateSubfolderMode = "monthly"
	}

	seen := make(map[string]bool, len(out.EnabledExtensions))
	exts := make([]string, 0, len(out.EnabledExtensions))
	for _, ext := range out.EnabledExtensions {
		ext = strings.ToLower(strings.TrimSpace(ext))
		if ext == "" {
			continue
		}
		if !strings.HasPrefix(ext, ".") {
			ext = "." + ext
		}
		if !allowedExtensions[ext] || seen[ext] {
			continue
		}
		seen[ext] = true
		exts = append(exts, ext)
	}
	out.EnabledExtensions = exts

	out.BrowserBinaryPath = strings.TrimSpace(out.BrowserBinaryPath)
	out.BrowserProfileDir = strings.TrimSpace(out.BrowserProfileDir)
	out.CustomClientID = strings.TrimSpace(out.CustomClientID)
	out.CustomClientSecret = strings.TrimSpace(out.CustomClientSecret)
	// Only the stable channel exists for now; beta is planned for a later milestone.
	out.UpdateChannel = update.DefaultChannel
	return out
}

// RecentHistory is a lightweight view of a history row for the frontend.
type RecentHistory struct {
	FileName     string `json:"fileName"`
	AccountEmail string `json:"accountEmail"`
	WebViewLink  string `json:"webViewLink"`
	UploadedAt   string `json:"uploadedAt"`
}

// GetRecentFiles returns the last five uploaded files.
func (s *Service) GetRecentFiles() ([]RecentHistory, error) {
	if s.store == nil {
		return nil, errors.New("history is not available")
	}
	rows, err := s.store.RecentFiles(5)
	if err != nil {
		return nil, err
	}
	out := make([]RecentHistory, 0, len(rows))
	for _, row := range rows {
		out = append(out, RecentHistory{
			FileName:     row.FileName,
			AccountEmail: row.AccountEmail,
			WebViewLink:  row.WebViewLink,
			UploadedAt:   row.UploadedAt.Format(time.RFC3339),
		})
	}
	return out, nil
}
