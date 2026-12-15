//go:build windows

package main

import (
	"embed"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
	"github.com/wailsapp/wails/v3/pkg/updater"

	"go2drive/internal/auth"
	"go2drive/internal/browser"
	"go2drive/internal/cli"
	"go2drive/internal/config"
	"go2drive/internal/db"
	"go2drive/internal/drive"
	"go2drive/internal/ipc"
	"go2drive/internal/notify"
	"go2drive/internal/processor"
	"go2drive/internal/tray"
	"go2drive/internal/ui"
	"go2drive/internal/update"
	"go2drive/internal/version"
	"go2drive/internal/win32"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/windows/icon.ico
var trayIcon []byte

func main() {
	// The updater re-executes this binary as a swap helper while the parent
	// daemon is still alive. It must run before the single-instance mutex and
	// before the CLI fast path.
	updater.HandleHelperMode()

	// Evaluate CLI arguments before initializing Wails, WebView2, SQLite, or SystemTray.
	handled, minimized, err := cli.HandleEarlyExit(os.Args[1:])
	if handled {
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}

	// Enforce single daemon instance via global Windows Mutex.
	mutex, err := win32.AcquireSingleInstanceMutex(win32.SingleInstanceMutexName)
	if err != nil {
		if errors.Is(err, win32.ErrAlreadyRunning) {
			_ = ipc.SendCommand(ipc.CmdShowConfig)
			os.Exit(0)
		}
		os.Exit(1)
	}
	defer func() {
		_ = mutex.Release()
	}()

	dataDir, err := config.EnsureDataDir()
	if err != nil {
		os.Exit(1)
	}

	// Capture runtime/goroutine crashes that would otherwise be invisible under
	// -H windowsgui (no console attached).
	if crashFile, crashErr := os.OpenFile(filepath.Join(dataDir, "crash.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); crashErr == nil {
		if setErr := debug.SetCrashOutput(crashFile, debug.CrashOptions{}); setErr == nil {
			defer func() { _ = crashFile.Close() }()
		} else {
			_ = crashFile.Close()
		}
	}

	logger, logCloser, err := config.NewLogger(config.LogPath(dataDir))
	if err != nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	} else {
		defer func() {
			_ = logCloser.Close()
		}()
	}

	defer func() {
		if r := recover(); r != nil {
			logger.Error("fatal panic in main", "panic", r, "stack", string(debug.Stack()))
			os.Exit(1)
		}
	}()

	cfg, err := config.Load(config.ConfigPath(dataDir))
	if err != nil {
		logger.Error("failed to load configuration, using defaults", "error", err)
		cfg = config.DefaultConfig()
	}
	logger.Info("Go2Drive daemon starting",
		"version", version.Version,
		"minimized", minimized,
		"root_folder", cfg.RootFolderName,
	)

	// Persist the icon next to the configuration. Registry associations,
	// shortcuts and toasts point at this file instead of an index inside the
	// executable, which keeps the shell icon correct after rebuilds or moves.
	appIconPath := config.IconPath(dataDir)
	if writeErr := os.WriteFile(appIconPath, trayIcon, 0o644); writeErr != nil {
		logger.Warn("failed to write application icon", "error", writeErr)
		appIconPath = ""
	}

	// Keep HKCU integration entries (Run key, context menu, SendTo, default app)
	// in sync with the persisted configuration.
	if err := ui.ApplyWindowsIntegration(*cfg, dataDir); err != nil {
		logger.Warn("failed to apply Windows integration on startup", "error", err)
	}

	// Initialize SQLite history store (WAL mode).
	store, err := db.Open(config.DBPath(dataDir))
	if err != nil {
		logger.Error("failed to open history database", "error", err)
		os.Exit(1)
	}

	// Initialize OAuth manager.
	authMgr := auth.NewManager(
		config.TokenPath(dataDir),
		cfg.CustomClientID,
		cfg.CustomClientSecret,
		logger,
	)

	// Initialize Drive client.
	driveClient := drive.NewClient(authMgr, store, cfg, config.ConfigPath(dataDir), logger)

	// The UI service is declared up-front so Wails can bind it, then wired with
	// its runtime dependencies below (queue, tray, app).
	uiSvc := ui.NewService(ui.Deps{})
	wailsNotify := notifications.New()
	notifySvc := notify.NewWailsService(wailsNotify, logger)

	var pipeServer *ipc.Server
	var procQueue *processor.Queue
	var updateMgr *update.Manager

	app := application.New(application.Options{
		// Name doubles as the AppUserModelID used by the Wails notifications
		// service. DisplayName stays "Go2Drive" via win32.RegisterAUMID.
		Name:        notify.AUMID,
		Description: "Intercepta documentos locales y los abre en Google Drive",
		Logger:      logger,
		LogLevel:    slog.LevelWarn,
		// Icon is Wails' fallback when no window icon resource is available.
		Icon: trayIcon,
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
		// Never let a panic inside Wails' event/tray machinery kill the daemon.
		PanicHandler: func(details *application.PanicDetails) {
			logger.Error("wails recovered a panic",
				"error", details.Error,
				"stack", details.StackTrace,
			)
		},
		Services: []application.Service{
			application.NewService(notifySvc),
			application.NewService(uiSvc),
		},
	})

	cleanup := func() {
		if updateMgr != nil {
			updateMgr.Close()
		}
		if procQueue != nil {
			procQueue.Close()
		}
		if pipeServer != nil {
			if closeErr := pipeServer.Close(); closeErr != nil {
				logger.Error("close named pipe server", "error", closeErr)
			}
		}
		if store != nil {
			if closeErr := store.Close(); closeErr != nil {
				logger.Error("close sqlite store", "error", closeErr)
			}
		}
		_ = mutex.Release()
		if logCloser != nil {
			_ = logCloser.Close()
		}
	}
	// Registered before cleanup so it runs while the log file is still open.
	app.OnShutdown(func() {
		// Log the shutdown path so a spontaneous exit leaves a trace instead of
		// silently dropping the tray icon.
		logger.Info("application shutting down", "stack", string(debug.Stack()))
	})
	app.OnShutdown(cleanup)

	// Interactive Windows toast notifications (AUMID Go2Drive.App).
	notifier, notifyErr := notify.New(dataDir, trayIcon, logger)
	if notifyErr != nil {
		logger.Warn("toast notifications unavailable", "error", notifyErr)
	}
	if notifier != nil {
		notifier.Attach(wailsNotify)
	}

	trayMgr := tray.NewManager(app, trayIcon, appIconPath, logger, func() {
		logger.Info("exit requested from system tray")
	})

	// configSnapshot is swapped to the UI service once it exists so browser
	// launches always use the latest saved configuration.
	configSnapshot := func() config.Config { return *cfg }

	openAuthBrowser := func(url string) error {
		c := configSnapshot()
		return browser.Open(url, c.BrowserBinaryPath, c.BrowserProfileDir)
	}

	loadRecent := func() []tray.RecentFile {
		rows, err := store.RecentFiles(5)
		if err != nil {
			logger.Error("failed to load recent files", "error", err)
			return nil
		}
		out := make([]tray.RecentFile, 0, len(rows))
		for _, row := range rows {
			out = append(out, tray.RecentFile{
				Name: row.FileName,
				URL:  browser.BuildDriveURL(row.WebViewLink, row.AccountEmail),
			})
		}
		return out
	}

	refreshRecent := func() {
		files := loadRecent()
		trayMgr.UpdateRecentFiles(files)
		app.Event.Emit("history:updated", files)
	}

	// Set up processor with post-actions.
	postActions := processor.PostAction{
		OpenInBrowser: func(url string, _ string) error {
			c := configSnapshot()
			return browser.Open(url, c.BrowserBinaryPath, c.BrowserProfileDir)
		},
		CopyToClipboard: func(text string) error {
			return win32.CopyToClipboard(text)
		},
		OpenAuthBrowser: openAuthBrowser,
		Notify: func(title, message string) {
			logger.Info("notification", "title", title, "message", message)
		},
		NotifyInfo: func(title, message string) {
			logger.Info("notification", "title", title, "message", message)
			if notifier != nil {
				_ = notifier.Info(title, message)
			}
		},
		NotifyProgress: func(fileName string) {
			if notifier != nil {
				_ = notifier.Progress(fileName)
			}
		},
		NotifySuccess: func(fileName, webViewLink, _ string) {
			if notifier != nil {
				_ = notifier.Success(fileName, webViewLink)
			}
		},
		NotifyError: func(title, message, filePath string, retryable bool) {
			if notifier != nil {
				_ = notifier.Failure(title, message, filePath, retryable)
			}
		},
		OnHistoryChanged: refreshRecent,
	}

	procQueue = processor.NewQueue(authMgr, driveClient, cfg, logger, postActions)

	// Initialize the native Wails updater in headless mode. Background polling
	// is owned by update.Manager with CheckInterval=0 so auto_check_updates can
	// be toggled at runtime.
	feedProvider, feedErr := update.NewFeed(update.DefaultFeedURL, update.PublicKey)
	if feedErr != nil {
		logger.Warn("updater feed configuration failed", "error", feedErr)
	} else if initErr := app.Updater.Init(updater.Config{
		CurrentVersion: version.Version,
		Providers:      []updater.Provider{feedProvider.WithChannel(update.DefaultChannel)},
		CheckInterval:  0,
		Window:         updater.WindowNone,
	}); initErr != nil {
		logger.Warn("updater initialization failed", "error", initErr)
	} else {
		updateMgr = update.NewManager(update.ManagerConfig{
			Updater:        app.Updater,
			StatePath:      update.StatePath(dataDir),
			CurrentVersion: version.Version,
			Logger:         logger,
			Emit: func(name string, data any) {
				app.Event.Emit(name, data)
			},
			Subscribe: func(name string, cb func(any)) func() {
				return app.Event.On(name, func(e *application.CustomEvent) {
					cb(e.Data)
				})
			},
			QueueBusy: procQueue.Busy,
			OnState: func(state update.UpdateState) {
				if state.Release != nil && (state.State == "available" || state.State == "ready") {
					label := "Actualizar a v" + state.Release.Version + "…"
					if state.State == "ready" {
						label = "Reiniciar para actualizar a v" + state.Release.Version + "…"
					}
					trayMgr.SetUpdate(label)
				} else {
					trayMgr.SetUpdate("")
				}
			},
			OnNotify: func(rel update.ReleaseInfo) {
				if notifier == nil {
					return
				}
				go func(ver string) {
					if err := notifier.UpdateAvailable(ver); err != nil {
						logger.Warn("update notification failed", "error", err)
					}
				}(rel.Version)
			},
		})
		updateMgr.SetAutoCheck(cfg.AutoCheckUpdates)
	}

	// Wire the UI service and tray/notifications to the live config.
	uiSvc.Configure(ui.Deps{
		App:             app,
		Auth:            authMgr,
		Store:           store,
		Tray:            trayMgr,
		Queue:           procQueue,
		Updates:         updateMgr,
		Config:          cfg,
		ConfigPath:      config.ConfigPath(dataDir),
		DataDir:         dataDir,
		Logger:          logger,
		OpenAuthBrowser: openAuthBrowser,
	})
	configSnapshot = uiSvc.GetConfig
	trayMgr.SetOpenURLHandler(uiSvc.OpenURL)
	trayMgr.SetOnUpdateClick(func() {
		uiSvc.FocusUpdates()
		app.Event.Emit("update:open")
		trayMgr.ShowConfigWindow()
	})
	trayMgr.SetOnPauseChange(func(paused bool) {
		app.Event.Emit("interception:changed", map[string]any{"paused": paused})
	})
	if notifier != nil {
		notifier.SetCopyLinkHandler(win32.CopyToClipboard)
		notifier.SetOpenLinkHandler(uiSvc.OpenURL)
		notifier.SetUpdateClickHandler(func() error {
			uiSvc.FocusUpdates()
			app.Event.Emit("update:open")
			trayMgr.ShowConfigWindow()
			return nil
		})
		notifier.SetRetryHandler(func(path string) error {
			return procQueue.AcquireAndEnqueue(path)
		})
	}
	trayMgr.SetInitialRecentFiles(loadRecent())

	// Drain any files queued during onboarding/re-auth once OAuth login completes.
	authMgr.SetOnLoginSuccess(func() {
		procQueue.DrainOnboardingFiles()
		app.Event.Emit("auth:changed", map[string]any{
			"logged_in":     true,
			"account_email": authMgr.AccountEmail(),
		})
	})

	pipeServer, err = ipc.NewServer(ipc.PipeName, ipc.Handlers{
		OnOpenFile: func(path string) error {
			if trayMgr.IsPaused() {
				logger.Info("interception paused; ignoring file", "path", path)
				return nil
			}
			// Acquire open handle before IPC ACK to protect temporary attachments.
			return procQueue.AcquireAndEnqueue(path)
		},
		OnShowConfig: func() {
			trayMgr.ShowConfigWindow()
		},
		OnQuit: func() {
			logger.Info("quit requested via named pipe")
			app.Quit()
		},
	}, logger)
	if err != nil {
		logger.Error("failed to start named pipe server", "error", err)
		os.Exit(1)
	}

	// If not logged in and started interactively, trigger OAuth login flow.
	if !authMgr.IsLoggedIn() && !minimized {
		authMgr.TriggerLoginAsync(openAuthBrowser)
	}

	if err := app.Run(); err != nil {
		logger.Error("application run failed", "error", err)
		os.Exit(1)
	}
	logger.Info("application run loop exited")
}
