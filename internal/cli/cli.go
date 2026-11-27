//go:build windows

package cli

import (
	"errors"
	"os"
	"strings"

	"go2drive/internal/ipc"
)

// Mode identifies the execution role selected via command-line arguments.
type Mode int

const (
	ModeDaemon Mode = iota
	ModeFile
	ModeUninstall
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
		quitErr := ipc.SendCommand(ipc.CmdQuit)
		if quitErr != nil && !errors.Is(quitErr, os.ErrNotExist) {
			return true, false, quitErr
		}
		return true, false, nil
	default:
		return false, action.Minimized, nil
	}
}
