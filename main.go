//go:build windows

package main

import (
	"embed"
	"errors"
	"io"
	"log/slog"
	"os"

	"github.com/wailsapp/wails/v3/pkg/application"

	"go2drive/internal/auth"
	"go2drive/internal/browser"
	"go2drive/internal/cli"
	"go2drive/internal/config"
	"go2drive/internal/db"
	"go2drive/internal/drive"
	"go2drive/internal/ipc"
	"go2drive/internal/processor"
	"go2drive/internal/tray"
	"go2drive/internal/win32"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/windows/icon.ico
var trayIcon []byte

func main() {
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

	logger, logCloser, err := config.NewLogger(config.LogPath(dataDir))
	if err != nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	} else {
		defer func() {
			_ = logCloser.Close()
		}()
	}

	cfg, err := config.Load(config.ConfigPath(dataDir))
	if err != nil {
		logger.Error("failed to load configuration, using defaults", "error", err)
		cfg = config.DefaultConfig()
	}
	logger.Info("Go2Drive daemon starting",
		"minimized", minimized,
		"root_folder", cfg.RootFolderName,
	)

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

	var pipeServer *ipc.Server
	var procQueue *processor.Queue

	app := application.New(application.Options{
		Name:        "Go2Drive",
		Description: "Intercepta documentos locales y los abre en Google Drive",
		Logger:      logger,
		LogLevel:    slog.LevelWarn,
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		Windows: application.WindowsOptions{
			DisableQuitOnLastWindowClosed: true,
		},
	})

	cleanup := func() {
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
	app.OnShutdown(cleanup)

	trayMgr := tray.NewManager(app, trayIcon, logger, func() {
		logger.Info("exit requested from system tray")
	})

	openAuthBrowser := func(url string) error {
		return browser.Open(url, cfg.BrowserBinaryPath, cfg.BrowserProfileDir)
	}

	// Set up processor with post-actions.
	postActions := processor.PostAction{
		OpenInBrowser: func(url string, _ string) error {
			return browser.Open(url, cfg.BrowserBinaryPath, cfg.BrowserProfileDir)
		},
		CopyToClipboard: func(text string) error {
			return win32.CopyToClipboard(text)
		},
		OpenAuthBrowser: openAuthBrowser,
		Notify: func(title, message string) {
			logger.Info("notification", "title", title, "message", message)
			// TODO: Hito 3 — integrate Wails v3 notifications service.
		},
	}

	procQueue = processor.NewQueue(authMgr, driveClient, cfg, logger, postActions)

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
}
