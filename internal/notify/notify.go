//go:build windows

// Package notify sends interactive Windows 10/11 toast notifications through
// go-toast v2 using the Go2Drive.App AUMID.
package notify

import (
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	toast "git.sr.ht/~jackmordaunt/go-toast/v2"
	"github.com/wailsapp/wails/v3/pkg/application"

	"go2drive/internal/win32"
)

// AUMID is the AppUserModelID registered for Go2Drive toasts (SPEC.md §7).
const AUMID = win32.AppAUMID

const (
	actionCopy  = "copy"
	actionRetry = "retry"
	actionOpen  = "open"

	payloadPrefix = "g2d"
)

// Notifier owns the toast activation callback and dispatches notification
// button presses back to Go2Drive.
type Notifier struct {
	logger   *slog.Logger
	iconPath string

	mu       sync.Mutex
	copyLink func(link string) error
	openLink func(link string) error
	retry    func(path string) error
}

// New registers the AUMID, installs the app icon, wires the activation callback
// and returns a ready-to-use Notifier.
func New(dataDir string, icon []byte, logger *slog.Logger) (*Notifier, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	iconPath := filepath.Join(dataDir, "app.ico")
	if len(icon) > 0 {
		if err := os.WriteFile(iconPath, icon, 0o644); err != nil {
			return nil, fmt.Errorf("write app icon: %w", err)
		}
	}

	n := &Notifier{logger: logger, iconPath: iconPath}

	if err := win32.RegisterAUMID(iconPath); err != nil {
		logger.Warn("failed to register AUMID", "error", err)
	}

	exePath, err := os.Executable()
	if err != nil {
		logger.Warn("failed to resolve executable path for toast registration", "error", err)
	}
	if err := toast.SetAppData(toast.AppData{
		AppID:         AUMID,
		ActivationExe: exePath,
		IconPath:      iconPath,
	}); err != nil {
		return n, fmt.Errorf("register toast app data: %w", err)
	}

	toast.SetActivationCallback(n.handleActivation)
	return n, nil
}

// SetCopyLinkHandler registers the callback invoked by the "Copiar enlace" button.
func (n *Notifier) SetCopyLinkHandler(fn func(link string) error) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.copyLink = fn
	n.mu.Unlock()
}

// SetOpenLinkHandler registers the callback invoked when the toast body is clicked.
func (n *Notifier) SetOpenLinkHandler(fn func(link string) error) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.openLink = fn
	n.mu.Unlock()
}

// SetRetryHandler registers the callback invoked by the "Reintentar" button.
// It receives the original local file path so it can be re-enqueued.
func (n *Notifier) SetRetryHandler(fn func(path string) error) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.retry = fn
	n.mu.Unlock()
}

// Progress shows the "Subiendo archivo..." toast.
func (n *Notifier) Progress(fileName string) error {
	return n.push(toast.Notification{
		AppID: AUMID,
		Title: "Subiendo archivo...",
		Body:  fileName,
		Audio: toast.Default,
	})
}

// Success shows the "Listo: archivo" toast with a "Copiar enlace" action.
func (n *Notifier) Success(fileName, webViewLink string) error {
	nft := toast.Notification{
		AppID: AUMID,
		Title: "Listo: " + fileName,
		Body:  "Se abrió en Google Drive",
		Audio: toast.Default,
	}
	if webViewLink != "" {
		nft.ActivationArguments = encodePayload(actionOpen, webViewLink)
		nft.Actions = []toast.Action{{
			Type:      toast.Foreground,
			Content:   "Copiar enlace",
			Arguments: encodePayload(actionCopy, webViewLink),
		}}
	}
	return n.push(nft)
}

// Failure shows an error toast. When retryable and filePath are set, a
// "Reintentar" button is attached that re-enqueues the file.
func (n *Notifier) Failure(title, message, filePath string, retryable bool) error {
	nft := toast.Notification{
		AppID: AUMID,
		Title: title,
		Body:  message,
		Audio: toast.Default,
	}
	if retryable && filePath != "" {
		nft.Actions = []toast.Action{{
			Type:      toast.Foreground,
			Content:   "Reintentar",
			Arguments: encodePayload(actionRetry, filePath),
		}}
	}
	return n.push(nft)
}

// push redirects the toast to the Wails main thread. go-toast registers its
// COM activation class factory on the calling thread, and the callback needs a
// thread with a Windows message pump; the application main loop provides both.
func (n *Notifier) push(nft toast.Notification) error {
	if n == nil {
		return nil
	}
	// A file can arrive through the named pipe in the tiny window before
	// app.Run() initialises the main loop. Skipping the toast is harmless;
	// panicking on a worker goroutine would take the daemon down.
	defer func() {
		if r := recover(); r != nil {
			n.logger.Warn("toast skipped because the UI loop is not ready", "error", r)
		}
	}()
	application.InvokeAsync(func() {
		if err := nft.Push(); err != nil {
			n.logger.Warn("toast notification failed", "title", nft.Title, "error", err)
		}
	})
	return nil
}

func (n *Notifier) handleActivation(args string, _ []toast.UserData) {
	// Run handlers off the COM activation thread: retry re-enqueues a file and
	// must never block the Windows message pump.
	go n.dispatch(args)
}

func (n *Notifier) dispatch(args string) {
	action, payload, ok := decodePayload(args)
	if !ok {
		return
	}

	n.mu.Lock()
	copyLink := n.copyLink
	openLink := n.openLink
	retry := n.retry
	n.mu.Unlock()

	switch action {
	case actionCopy:
		if copyLink == nil {
			return
		}
		if err := copyLink(payload); err != nil {
			n.logger.Error("toast copy link failed", "error", err)
		}
	case actionOpen:
		if openLink == nil {
			return
		}
		if err := openLink(payload); err != nil {
			n.logger.Error("toast open link failed", "error", err)
		}
	case actionRetry:
		if retry == nil {
			return
		}
		if err := retry(payload); err != nil {
			n.logger.Error("toast retry failed", "path", payload, "error", err)
		}
	}
}

func encodePayload(action, value string) string {
	return fmt.Sprintf("%s|%s|%s", payloadPrefix, action, base64.RawURLEncoding.EncodeToString([]byte(value)))
}

func decodePayload(args string) (action, value string, ok bool) {
	parts := strings.SplitN(args, "|", 3)
	if len(parts) != 3 || parts[0] != payloadPrefix {
		return "", "", false
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", "", false
	}
	return parts[1], string(decoded), true
}
