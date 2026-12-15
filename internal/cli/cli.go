//go:build windows

package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"go2drive/internal/config"
	"go2drive/internal/db"
	"go2drive/internal/ipc"
	"go2drive/internal/version"
	"go2drive/internal/win32"
)

// Mode identifies the execution role selected via command-line arguments.
type Mode int

const (
	ModeDaemon Mode = iota
	ModeFile
	ModeUninstall
	ModeVersion
	ModeSelfTest
)

// Action describes the parsed CLI invocation.
type Action struct {
	Mode      Mode
	FilePath  string
	Minimized bool
}

// ParseArgs inspects os.Args[1:] without touching Wails, SQLite, or config.
func ParseArgs(args []string) Action {
	for _, arg := range args {
		trimmed := strings.TrimSpace(arg)
		if trimmed == "" {
			continue
		}
		switch trimmed {
		case "--version":
			return Action{
				Mode: ModeVersion,
			}
		case "--self-test":
			return Action{
				Mode: ModeSelfTest,
			}
		case "--minimized":
			return Action{
				Mode:      ModeDaemon,
				Minimized: true,
			}
		case "--uninstall":
			return Action{
				Mode: ModeUninstall,
			}
		case "-Embedding", "/Embedding":
			// COM activation launched by a Windows toast: never treat this as
			// a document path.
			continue
		default:
			if strings.HasPrefix(trimmed, "--") {
				continue
			}
			return Action{
				Mode:     ModeFile,
				FilePath: trimmed,
			}
		}
	}
	return Action{
		Mode:      ModeDaemon,
		Minimized: false,
	}
}

// HandleEarlyExit executes fast-path CLI actions (file trigger or uninstall)
// before any Wails v3 application, WebView2, or SQLite component is initialized.
func HandleEarlyExit(args []string) (handled bool, minimized bool, err error) {
	action := ParseArgs(args)
	switch action.Mode {
	case ModeFile:
		return true, false, ipc.SendFileAndWaitAck(action.FilePath)
	case ModeUninstall:
		return true, false, runUninstall()
	case ModeVersion:
		fmt.Println(version.Version)
		return true, false, nil
	case ModeSelfTest:
		if err := runSelfTest(); err != nil {
			return true, false, fmt.Errorf("self-test: %w", err)
		}
		fmt.Println("self-test ok")
		return true, false, nil
	default:
		return false, action.Minimized, nil
	}
}

// runSelfTest validates the core runtime dependencies in an isolated temporary
// directory without touching the user's data, Wails, or the running daemon.
func runSelfTest() error {
	dir, err := os.MkdirTemp("", "go2drive-self-test-*")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	cfgPath := config.ConfigPath(dir)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("config load: %w", err)
	}
	if !cfg.AutoCheckUpdates || cfg.UpdateChannel != "stable" {
		return fmt.Errorf("config defaults not initialized: auto_check_updates=%v update_channel=%q", cfg.AutoCheckUpdates, cfg.UpdateChannel)
	}
	cfg.RootFolderName = "Go2Drive Self Test"
	if err := config.Save(cfgPath, cfg); err != nil {
		return fmt.Errorf("config save: %w", err)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("config reload: %w", err)
	}
	if reloaded.RootFolderName != cfg.RootFolderName {
		return fmt.Errorf("config round-trip mismatch: got %q", reloaded.RootFolderName)
	}

	store, err := db.Open(config.DBPath(dir))
	if err != nil {
		return fmt.Errorf("sqlite open: %w", err)
	}
	if err := store.Close(); err != nil {
		return fmt.Errorf("sqlite close: %w", err)
	}

	pipeName := fmt.Sprintf(`\\.\pipe\Go2DriveSelfTest_%d_%d`, os.Getpid(), time.Now().UnixNano())
	shown := make(chan struct{}, 1)
	srv, err := ipc.NewServer(pipeName, ipc.Handlers{
		OnShowConfig: func() {
			select {
			case shown <- struct{}{}:
			default:
			}
		},
	}, nil)
	if err != nil {
		return fmt.Errorf("pipe server: %w", err)
	}
	defer func() { _ = srv.Close() }()

	if err := ipc.SendMessage(pipeName, ipc.Message{
		Type:    ipc.MsgCommand,
		Command: ipc.CmdShowConfig,
	}, 2*time.Second, 2*time.Second); err != nil {
		return fmt.Errorf("pipe round-trip: %w", err)
	}
	select {
	case <-shown:
	case <-time.After(2 * time.Second):
		return errors.New("pipe handler was not invoked")
	}
	return nil
}

// runUninstall asks a running daemon to quit, waits for it to release its
// files, removes every HKCU integration entry and offers to delete the local
// data directory. It runs before any Wails/webview/SQLite initialization.
func runUninstall() error {
	// The daemon may not be running; a failed dial is expected and not fatal.
	quitErr := ipc.SendCommand(ipc.CmdQuit)
	if quitErr == nil || !errors.Is(quitErr, os.ErrNotExist) {
		waitForDaemonExit(5 * time.Second)
	}

	var errs []error
	if err := win32.RemoveAllIntegration(config.SupportedExtensions); err != nil {
		errs = append(errs, err)
	}

	dataDir, dirErr := config.DataDir()
	if dirErr != nil {
		errs = append(errs, fmt.Errorf("resolve data directory: %w", dirErr))
	} else if _, statErr := os.Stat(dataDir); statErr == nil {
		removeData := win32.Confirm(
			"Desinstalar Go2Drive",
			"Se eliminó la integración con Windows (inicio automático, menú contextual, \"Enviar a\", AUMID y programa predeterminado).\n\n"+
				"¿Querés eliminar también la carpeta de datos local?\n\n"+
				"%LOCALAPPDATA%\\Go2Drive contiene la configuración, el historial y la sesión de Google.\n\n"+
				"«Sí» = borrar los datos · «No» = conservarlos",
		)
		if removeData {
			if err := win32.RemoveDataDir(dataDir, 3*time.Second); err != nil {
				errs = append(errs, err)
			}
		} else if err := disableIntegrationFlags(config.ConfigPath(dataDir)); err != nil {
			errs = append(errs, err)
		}
	}

	joined := errors.Join(errs...)
	if joined != nil {
		_ = win32.Info("Go2Drive", "La desinstalación terminó con advertencias:\n\n"+joined.Error())
	} else {
		_ = win32.Info("Go2Drive", "Se eliminó la integración de Go2Drive con Windows.")
	}
	return joined
}

// waitForDaemonExit blocks until the single-instance mutex is free or timeout
// expires. Acquiring and releasing the mutex has no side effects once the
// daemon has exited.
func waitForDaemonExit(timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for {
		mutex, err := win32.AcquireSingleInstanceMutex(win32.SingleInstanceMutexName)
		if err == nil {
			_ = mutex.Release()
			return
		}
		if !errors.Is(err, win32.ErrAlreadyRunning) {
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// disableIntegrationFlags turns the three Windows integration checkboxes off so
// a later manual launch does not silently recreate the entries just removed.
func disableIntegrationFlags(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return fmt.Errorf("load config for uninstall: %w", err)
	}
	if !cfg.StartWithWindows && !cfg.ContextMenuEnabled && !cfg.SendToShortcutEnabled {
		return nil
	}
	cfg.StartWithWindows = false
	cfg.ContextMenuEnabled = false
	cfg.SendToShortcutEnabled = false
	if err := config.Save(cfgPath, cfg); err != nil {
		return fmt.Errorf("persist disabled integration flags: %w", err)
	}
	return nil
}
