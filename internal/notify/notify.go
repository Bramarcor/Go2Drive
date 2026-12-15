//go:build windows

// Package notify sends interactive Windows 10/11 toast notifications through
// the official Wails v3 notifications service (which wraps go-toast v2) using
// the Go2Drive.App AUMID.
package notify

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"go2drive/internal/config"
	"go2drive/internal/win32"
)

// AUMID is the AppUserModelID registered for Go2Drive toasts (SPEC.md §7).
// The Wails application Name is set to the same value in main.go.
const AUMID = win32.AppAUMID

const (
	categorySuccess = "go2drive.success"
	categoryError   = "go2drive.error"

	actionCopy  = "copy"
	actionRetry = "retry"
)

// Notifier is a thin adapter over the Wails notifications service that adds
// Go2Drive's AUMID, categories and action routing.
type Notifier struct {
	logger *slog.Logger
	svc    *notifications.NotificationService

	mu              sync.Mutex
	copyLink        func(link string) error
	openLink        func(link string) error
	retry           func(path string) error
	updateAvailable func() error

	categoriesOnce sync.Once
	seq            atomic.Uint64
}

// New installs the app icon and registers the AUMID. The Wails notifications
// service is attached later with Attach once the application exists.
func New(dataDir string, icon []byte, logger *slog.Logger) (*Notifier, error) {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	iconPath := config.IconPath(dataDir)
	if len(icon) > 0 {
		if err := os.WriteFile(iconPath, icon, 0o644); err != nil {
			return nil, fmt.Errorf("write app icon: %w", err)
		}
	}
	if err := win32.RegisterAUMID(iconPath); err != nil {
		logger.Warn("failed to register AUMID", "error", err)
	}

	return &Notifier{logger: logger}, nil
}

// Attach wires the Wails notifications service and its response callback.
func (n *Notifier) Attach(svc *notifications.NotificationService) {
	if n == nil || svc == nil {
		return
	}
	n.svc = svc
	svc.OnNotificationResponse(n.onResponse)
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

// SetUpdateClickHandler registers the callback invoked when the update toast
// body is clicked.
func (n *Notifier) SetUpdateClickHandler(fn func() error) {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.updateAvailable = fn
	n.mu.Unlock()
}

// UpdateAvailable shows an informational toast about a new version. Clicking
// it opens the Updates card in the settings window.
func (n *Notifier) UpdateAvailable(version string) error {
	if n == nil || n.svc == nil {
		return nil
	}
	return n.send(notifications.NotificationOptions{
		ID:    n.nextID("update"),
		Title: "Actualización disponible",
		Body:  fmt.Sprintf("Go2Drive v%s está listo para descargar. Hacé clic para ver los detalles.", version),
		Data:  map[string]interface{}{"update": version},
	})
}

// Progress shows the "Subiendo archivo..." toast.
func (n *Notifier) Progress(fileName string) error {
	if n == nil || n.svc == nil {
		return nil
	}
	return n.send(notifications.NotificationOptions{
		ID:    n.nextID("progress"),
		Title: "Subiendo archivo...",
		Body:  fileName,
	})
}

// Info shows a plain informational toast without action buttons.
func (n *Notifier) Info(title, message string) error {
	if n == nil || n.svc == nil {
		return nil
	}
	return n.send(notifications.NotificationOptions{
		ID:    n.nextID("info"),
		Title: title,
		Body:  message,
	})
}

// Success shows the "Listo: archivo" toast with a "Copiar enlace" action.
func (n *Notifier) Success(fileName, webViewLink string) error {
	if n == nil || n.svc == nil {
		return nil
	}
	n.ensureCategories()

	opts := notifications.NotificationOptions{
		ID:    n.nextID("success"),
		Title: "Listo: " + fileName,
		Body:  "Se abrió en Google Drive",
		Data:  map[string]interface{}{},
	}
	if webViewLink != "" {
		opts.CategoryID = categorySuccess
		opts.Data["link"] = webViewLink
		return n.sendWithActions(opts)
	}
	return n.send(opts)
}

// Failure shows an error toast. When retryable and filePath are set, a
// "Reintentar" button is attached that re-enqueues the file.
func (n *Notifier) Failure(title, message, filePath string, retryable bool) error {
	if n == nil || n.svc == nil {
		return nil
	}
	n.ensureCategories()

	opts := notifications.NotificationOptions{
		ID:    n.nextID("error"),
		Title: title,
		Body:  message,
		Data:  map[string]interface{}{},
	}
	if retryable && filePath != "" {
		opts.CategoryID = categoryError
		opts.Data["path"] = filePath
		return n.sendWithActions(opts)
	}
	return n.send(opts)
}

func (n *Notifier) send(opts notifications.NotificationOptions) error {
	return n.sendWithRetry(opts.Title, func() error { return n.svc.SendNotification(opts) })
}

func (n *Notifier) sendWithActions(opts notifications.NotificationOptions) error {
	return n.sendWithRetry(opts.Title, func() error { return n.svc.SendNotificationWithActions(opts) })
}

// sendWithRetry works around go-toast's one-shot COM initialisation: the first
// toast in a process can fail with "cannot change thread mode after it is set"
// and the next call skips RoInitialize and succeeds. Retrying on the calling
// (worker) goroutine keeps that failure off the UI thread.
func (n *Notifier) sendWithRetry(title string, send func() error) error {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if err = send(); err == nil {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	n.logger.Warn("toast notification failed", "title", title, "error", err)
	return err
}

// ensureCategories registers the action categories lazily: the notifications
// service only knows its AUMID once its ServiceStartup has run.
func (n *Notifier) ensureCategories() {
	if n == nil || n.svc == nil {
		return
	}
	n.categoriesOnce.Do(func() {
		if err := n.svc.RegisterNotificationCategory(notifications.NotificationCategory{
			ID:      categorySuccess,
			Actions: []notifications.NotificationAction{{ID: actionCopy, Title: "Copiar enlace"}},
		}); err != nil {
			n.logger.Warn("failed to register success notification category", "error", err)
		}
		if err := n.svc.RegisterNotificationCategory(notifications.NotificationCategory{
			ID:      categoryError,
			Actions: []notifications.NotificationAction{{ID: actionRetry, Title: "Reintentar"}},
		}); err != nil {
			n.logger.Warn("failed to register error notification category", "error", err)
		}
	})
}

func (n *Notifier) onResponse(result notifications.NotificationResult) {
	if result.Error != nil {
		n.logger.Warn("notification response error", "error", result.Error)
		return
	}

	n.mu.Lock()
	copyLink := n.copyLink
	openLink := n.openLink
	retry := n.retry
	updateAvailable := n.updateAvailable
	n.mu.Unlock()

	response := result.Response
	data := response.UserInfo

	switch response.ActionIdentifier {
	case actionCopy:
		link, _ := data["link"].(string)
		if link == "" || copyLink == nil {
			return
		}
		if err := copyLink(link); err != nil {
			n.logger.Error("toast copy link failed", "error", err)
		}
	case actionRetry:
		path, _ := data["path"].(string)
		if path == "" || retry == nil {
			return
		}
		if err := retry(path); err != nil {
			n.logger.Error("toast retry failed", "path", path, "error", err)
		}
	case notifications.DefaultActionIdentifier:
		if _, isUpdate := data["update"]; isUpdate {
			if updateAvailable != nil {
				if err := updateAvailable(); err != nil {
					n.logger.Error("toast open update failed", "error", err)
				}
			}
			return
		}
		link, _ := data["link"].(string)
		if link == "" || openLink == nil {
			return
		}
		if err := openLink(link); err != nil {
			n.logger.Error("toast open link failed", "error", err)
		}
	}
}

func (n *Notifier) nextID(kind string) string {
	return fmt.Sprintf("go2drive-%s-%d", kind, n.seq.Add(1))
}

// Service is a binding-free wrapper around the Wails notifications service.
// Registering the raw *notifications.NotificationService would expose its whole
// API to the frontend; this adapter only forwards the service lifecycle.
type Service struct {
	inner  *notifications.NotificationService
	logger *slog.Logger
}

// NewWailsService wraps the Wails notifications implementation.
func NewWailsService(inner *notifications.NotificationService, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{inner: inner, logger: logger}
}

//wails:ignore
func (s *Service) ServiceName() string { return "Go2DriveNotifications" }

//wails:ignore
func (s *Service) ServiceStartup(ctx context.Context, options application.ServiceOptions) error {
	// Toast setup is non-essential: a COM/registry hiccup must not prevent the
	// resident daemon from starting.
	if err := s.inner.ServiceStartup(ctx, options); err != nil {
		s.logger.Warn("notifications service startup failed; toasts disabled", "error", err)
	}
	return nil
}

//wails:ignore
func (s *Service) ServiceShutdown() error { return s.inner.ServiceShutdown() }
