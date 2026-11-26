//go:build windows

package main

import (
	"embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"go2drive/internal/cli"
	"go2drive/internal/config"
	"go2drive/internal/ipc"
	"go2drive/internal/tray"
	"go2drive/internal/win32"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/windows/icon.ico
var trayIcon []byte

const (
	fileOpenMaxRetries = 3
	fileOpenRetryDelay = 300 * time.Millisecond
)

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

	var pipeServer *ipc.Server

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
		if pipeServer != nil {
			if closeErr := pipeServer.Close(); closeErr != nil {
				logger.Error("close named pipe server", "error", closeErr)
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

	pipeServer, err = ipc.NewServer(ipc.PipeName, ipc.Handlers{
		OnOpenFile: func(path string) error {
			if trayMgr.IsPaused() {
				logger.Info("interception paused; ignoring file", "path", path)
				return nil
			}
			return acquireSourceFileForAck(path, logger)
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

	if err := app.Run(); err != nil {
		logger.Error("application run failed", "error", err)
		os.Exit(1)
	}
}

// acquireSourceFileForAck validates and opens the incoming file before the Named Pipe
// server returns ACK, protecting temporary attachments from premature deletion.
func acquireSourceFileForAck(path string, logger *slog.Logger) error {
	base := strings.ToLower(filepath.Base(path))
	if strings.HasPrefix(base, "~$") ||
		strings.HasSuffix(base, ".tmp") ||
		strings.HasSuffix(base, ".crdownload") ||
		strings.HasSuffix(base, ".part") {
		logger.Debug("ignoring temporary file", "path", path)
		return nil
	}

	var lastErr error
	for attempt := 0; attempt < fileOpenMaxRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(fileOpenRetryDelay)
		}
		f, err := os.Open(path)
		if err != nil {
			lastErr = err
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			continue
		}
		info, statErr := f.Stat()
		_ = f.Close()
		if statErr != nil {
			lastErr = statErr
			continue
		}
		if info.Size() == 0 {
			logger.Debug("ignoring 0-byte file", "path", path)
			return nil
		}
		logger.Info("IPC file acquired before ACK", "path", path, "size", info.Size())
		return nil
	}

	logger.Error("failed to open IPC file", "path", path, "error", lastErr)
	return fmt.Errorf("open source file %q: %w", path, lastErr)
}
