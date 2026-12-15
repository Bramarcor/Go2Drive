//go:build windows

package processor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go2drive/internal/auth"
	"go2drive/internal/browser"
	"go2drive/internal/config"
	"go2drive/internal/drive"
	"go2drive/internal/win32"
)

const (
	maxWorkers     = 3
	fileRetries    = 3
	fileRetryDelay = 300 * time.Millisecond
)

// PostAction defines callbacks invoked after a successful upload.
type PostAction struct {
	// OpenInBrowser opens the webViewLink in the user's configured browser.
	OpenInBrowser func(url string, accountEmail string) error
	// CopyToClipboard copies a string to the Windows clipboard.
	CopyToClipboard func(text string) error
	// OpenAuthBrowser opens the system browser for OAuth consent.
	OpenAuthBrowser func(url string) error
	// Notify sends a generic toast notification (fallback when the specific
	// callbacks below are not configured).
	Notify func(title, message string)
	// NotifyInfo sends a neutral informational toast (no action buttons).
	NotifyInfo func(title, message string)
	// NotifyProgress is invoked when a file starts uploading.
	NotifyProgress func(fileName string)
	// NotifySuccess is invoked after a successful upload or cache hit.
	NotifySuccess func(fileName, webViewLink, filePath string)
	// NotifyError is invoked when a file cannot be uploaded. retryable indicates
	// whether the toast should offer a "Reintentar" action.
	NotifyError func(title, message, filePath string, retryable bool)
	// OnHistoryChanged is invoked after a successful upload so the tray menu
	// and frontend can be refreshed from history.db.
	OnHistoryChanged func()
}

type fileJob struct {
	path string
	file *os.File // kept open until upload finishes to protect %TEMP% attachments
}

// Queue is a FIFO queue with a bounded worker pool for processing uploads.
type Queue struct {
	authMgr     *auth.Manager
	driveClient *drive.Client
	cfgMu       sync.RWMutex
	cfg         *config.Config
	logger      *slog.Logger
	post        PostAction

	jobs   chan fileJob
	wg     sync.WaitGroup
	cancel context.CancelFunc
	ctx    context.Context

	// singleSlot guarantees at most one single-file-mode upload at a time.
	singleSlot chan struct{}

	// active counts jobs currently being processed by a worker.
	active atomic.Int64

	// Holds open file handles for jobs deferred during OAuth onboarding.
	heldMu    sync.Mutex
	heldFiles map[string]*os.File

	// Injectable file processor for unit tests.
	processFn func(ctx context.Context, filePath string) (*drive.UploadResult, error)
}

// NewQueue creates and starts the FIFO processing queue with maxWorkers goroutines.
func NewQueue(authMgr *auth.Manager, driveClient *drive.Client, cfg *config.Config,
	logger *slog.Logger, post PostAction) *Queue {

	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	ctx, cancel := context.WithCancel(context.Background())
	q := &Queue{
		authMgr:     authMgr,
		driveClient: driveClient,
		cfg:         cfg,
		logger:      logger,
		post:        post,
		jobs:        make(chan fileJob, 256),
		cancel:      cancel,
		ctx:         ctx,
		heldFiles:   make(map[string]*os.File),
		singleSlot:  make(chan struct{}, 1),
	}
	if driveClient != nil {
		q.processFn = driveClient.ProcessFile
	}

	for i := 0; i < maxWorkers; i++ {
		q.wg.Add(1)
		go q.worker(i)
	}

	return q
}

// UpdateConfig replaces the in-memory config reference safely.
func (q *Queue) UpdateConfig(cfg *config.Config) {
	q.cfgMu.Lock()
	q.cfg = cfg
	q.cfgMu.Unlock()
	if q.driveClient != nil {
		q.driveClient.UpdateConfig(cfg)
	}
}

func (q *Queue) snapshotConfig() config.Config {
	q.cfgMu.RLock()
	defer q.cfgMu.RUnlock()
	if q.cfg == nil {
		return *config.DefaultConfig()
	}
	return *q.cfg
}

// IsTempFile reports whether the filename matches Office temp or partial download patterns.
func IsTempFile(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	return strings.HasPrefix(base, "~$") ||
		strings.HasSuffix(base, ".tmp") ||
		strings.HasSuffix(base, ".crdownload") ||
		strings.HasSuffix(base, ".part")
}

// AcquireAndEnqueue filters temporary/0-byte/disabled files, acquires an open read handle
// with 3x300ms lock retries (so Named Pipe ACK can be returned safely afterwards),
// and either queues the job for onboarding or sends it to the FIFO worker pool.
func (q *Queue) AcquireAndEnqueue(filePath string) error {
	if IsTempFile(filePath) {
		q.logger.Debug("processor: ignoring temporary file", "path", filePath)
		return nil
	}

	ext := strings.ToLower(filepath.Ext(filePath))
	if !q.isExtEnabled(ext) {
		q.logger.Debug("processor: extension not enabled", "path", filePath, "ext", ext)
		return nil
	}

	f, size, err := q.acquireFileWithRetry(filePath)
	if err != nil {
		q.logger.Error("processor: file acquisition failed", "path", filePath, "error", err)
		msg := fmt.Sprintf("No se pudo acceder al archivo: %s", filepath.Base(filePath))
		if q.post.NotifyError != nil {
			q.post.NotifyError("Error", msg, filePath, true)
		} else if q.post.Notify != nil {
			q.post.Notify("Error", msg)
		}
		return err
	}
	if size == 0 {
		_ = f.Close()
		q.logger.Debug("processor: ignoring 0-byte file", "path", filePath)
		return nil
	}

	// Onboarding: if not logged in, hold file open, store path, and trigger login flow.
	if q.authMgr != nil && !q.authMgr.IsLoggedIn() {
		q.holdFile(filePath, f)
		q.authMgr.EnqueuePendingFile(filePath)
		q.logger.Info("processor: file queued for onboarding", "path", filePath)
		q.triggerOAuthLogin()
		return nil
	}

	q.enqueueJob(fileJob{path: filePath, file: f})
	return nil
}

func (q *Queue) enqueueJob(job fileJob) {
	select {
	case q.jobs <- job:
		q.logger.Info("processor: file enqueued", "path", job.path)
	default:
		if job.file != nil {
			_ = job.file.Close()
		}
		q.logger.Warn("processor: queue full, dropping file", "path", job.path)
		if q.post.NotifyError != nil {
			q.post.NotifyError("Cola llena", "Demasiados archivos en espera, intentá más tarde", job.path, true)
		} else if q.post.Notify != nil {
			q.post.Notify("Cola llena", "Demasiados archivos en espera, intentá más tarde")
		}
	}
}

func (q *Queue) holdFile(path string, f *os.File) {
	q.heldMu.Lock()
	if prev, ok := q.heldFiles[path]; ok && prev != nil {
		_ = prev.Close()
	}
	q.heldFiles[path] = f
	q.heldMu.Unlock()
}

func (q *Queue) releaseHeldFile(path string) *os.File {
	q.heldMu.Lock()
	f := q.heldFiles[path]
	delete(q.heldFiles, path)
	q.heldMu.Unlock()
	return f
}

// DrainOnboardingFiles re-enqueues all files that were held during the login flow.
func (q *Queue) DrainOnboardingFiles() {
	if q.authMgr == nil {
		return
	}
	pending := q.authMgr.DrainPendingFiles()
	for _, p := range pending {
		q.logger.Info("processor: re-enqueuing onboarding file", "path", p)
		f := q.releaseHeldFile(p)
		q.enqueueJob(fileJob{path: p, file: f})
	}
}

func (q *Queue) triggerOAuthLogin() {
	if q.authMgr == nil {
		return
	}
	openFn := q.post.OpenAuthBrowser
	if openFn == nil {
		openFn = func(url string) error {
			return browser.Open(url, "", "")
		}
	}
	q.authMgr.TriggerLoginAsync(openFn)
}

func (q *Queue) notifyError(title, message, filePath string, retryable bool) {
	if q.post.NotifyError != nil {
		q.post.NotifyError(title, message, filePath, retryable)
		return
	}
	if q.post.Notify != nil {
		q.post.Notify(title, message)
	}
}

func (q *Queue) notifyInfo(title, message string) {
	if q.post.NotifyInfo != nil {
		q.post.NotifyInfo(title, message)
		return
	}
	if q.post.Notify != nil {
		q.post.Notify(title, message)
	}
}

// tryAcquireSingleSlot reserves the single-file-mode upload slot. It returns
// false when another single-file upload is already in progress.
func (q *Queue) tryAcquireSingleSlot() bool {
	select {
	case q.singleSlot <- struct{}{}:
		return true
	default:
		return false
	}
}

func (q *Queue) releaseSingleSlot() {
	select {
	case <-q.singleSlot:
	default:
	}
}

func (q *Queue) isExtEnabled(ext string) bool {
	cfg := q.snapshotConfig()
	for _, e := range cfg.EnabledExtensions {
		if strings.EqualFold(e, ext) {
			return true
		}
	}
	return false
}

func (q *Queue) acquireFileWithRetry(path string) (*os.File, int64, error) {
	var lastErr error
	for attempt := 0; attempt < fileRetries; attempt++ {
		if attempt > 0 {
			time.Sleep(fileRetryDelay)
		}
		f, err := os.Open(path)
		if err != nil {
			lastErr = err
			if errors.Is(err, os.ErrNotExist) {
				return nil, 0, err
			}
			continue
		}
		info, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			lastErr = statErr
			continue
		}
		return f, info.Size(), nil
	}
	return nil, 0, fmt.Errorf("file locked after %d retries: %w", fileRetries, lastErr)
}

func (q *Queue) worker(id int) {
	defer q.wg.Done()
	for {
		select {
		case <-q.ctx.Done():
			return
		case job, ok := <-q.jobs:
			if !ok {
				return
			}
			q.active.Add(1)
			q.processOneSafe(job, id)
			q.active.Add(-1)
		}
	}
}

// processOneSafe isolates each job: a panic in a post-action (toast, tray menu,
// browser, clipboard) must never take down the resident daemon.
func (q *Queue) processOneSafe(job fileJob, workerID int) {
	defer func() {
		if r := recover(); r != nil {
			q.logger.Error("processor: recovered panic", "worker", workerID, "path", job.path,
				"panic", r, "stack", string(debug.Stack()))
		}
	}()
	q.processOne(job, workerID)
}

func (q *Queue) processOne(job fileJob, workerID int) {
	filePath := job.path
	closeJobFile := func() {
		if job.file != nil {
			_ = job.file.Close()
			job.file = nil
		}
	}
	defer closeJobFile()

	q.logger.Info("processor: processing file", "worker", workerID, "path", filePath)
	if q.post.NotifyProgress != nil {
		q.post.NotifyProgress(filepath.Base(filePath))
	}

	if q.processFn == nil {
		q.logger.Error("processor: processFn not configured", "path", filePath)
		return
	}

	// Single-file mode: at most one upload at a time. A file opened while
	// another upload is running is dropped with a visible notice instead of
	// racing to replace the previous Drive copy mid-upload.
	modeCfg := q.snapshotConfig()
	if modeCfg.SingleFileMode {
		if !q.tryAcquireSingleSlot() {
			q.logger.Info("processor: single-file mode busy, dropping file", "path", filePath)
			q.notifyInfo("Modo archivo único",
				fmt.Sprintf("Ya se está subiendo otro archivo; se ignoró %s. Esperá a que termine y volvé a abrirlo.",
					filepath.Base(filePath)))
			return
		}
		defer q.releaseSingleSlot()
	}

	result, err := q.processFn(q.ctx, filePath)
	if err != nil {
		// A build without real OAuth credentials is rejected by Google with
		// invalid_client. The stored token is still valid, so never invalidate it:
		// tell the user to use a properly built binary instead of re-authenticating.
		if drive.IsInvalidClientError(err) {
			q.logger.Error("processor: Google rejected the OAuth client, build has no usable credentials",
				"path", filePath, "error", err)
			q.notifyError("Credenciales de Google faltantes",
				"Esta compilación de Go2Drive no tiene credenciales de Google válidas. Usá un build hecho con wails3 task build.",
				filePath, false)
			return
		}
		if drive.IsInvalidGrantError(err) && q.authMgr != nil {
			q.authMgr.HandleInvalidGrant()
			// Keep file handle held until re-auth completes.
			if job.file != nil {
				q.holdFile(filePath, job.file)
				job.file = nil
			}
			q.authMgr.EnqueuePendingFile(filePath)
			q.notifyError("Sesión expirada", "Tu sesión de Google expiró", filePath, false)
			q.logger.Warn("processor: invalid grant, file re-queued for re-auth", "path", filePath)
			q.triggerOAuthLogin()
			return
		}
		if errors.Is(err, drive.ErrNoConnectivity) {
			q.logger.Warn("processor: no internet connectivity", "path", filePath, "error", err)
			q.notifyError("Sin conexión a internet", fmt.Sprintf("No se pudo subir %s", filepath.Base(filePath)), filePath, true)
			return
		}
		q.logger.Error("processor: upload failed", "path", filePath, "error", err)
		q.notifyError("Error de subida", fmt.Sprintf("No se pudo subir %s: %v", filepath.Base(filePath), err), filePath, true)
		return
	}

	fileName := filepath.Base(filePath)
	accountEmail := ""
	if q.authMgr != nil {
		accountEmail = q.authMgr.AccountEmail()
	}

	if q.post.NotifySuccess != nil {
		q.post.NotifySuccess(fileName, result.WebViewLink, filePath)
	} else if q.post.Notify != nil {
		switch {
		case result.FromCache:
			q.post.Notify("Abriendo desde Drive...", fileName)
		case result.FallbackOriginal:
			q.post.Notify("Subido sin convertir por límite de tamaño de Google", fileName)
		default:
			q.post.Notify("Subida completada", fileName)
		}
	}

	if q.post.OnHistoryChanged != nil {
		q.post.OnHistoryChanged()
	}

	// Post-action: open in browser with ?authuser=<email>.
	link := result.WebViewLink
	if link == "" && result.DriveFileID != "" {
		link = "https://drive.google.com/open?id=" + result.DriveFileID
		q.logger.Warn("processor: empty webViewLink, using generic Drive link", "driveID", result.DriveFileID)
	}
	if link != "" && q.post.OpenInBrowser != nil {
		targetURL := browser.BuildDriveURL(link, accountEmail)
		q.logger.Info("processor: opening file in browser", "url", targetURL, "email", accountEmail)
		if err := q.post.OpenInBrowser(targetURL, accountEmail); err != nil {
			q.logger.Error("processor: open browser failed, retrying with system default", "url", targetURL, "error", err)
			if fallbackErr := browser.Open(targetURL, "", ""); fallbackErr != nil {
				q.logger.Error("processor: system default browser also failed", "url", targetURL, "error", fallbackErr)
			}
		}
	} else if link == "" {
		q.logger.Error("processor: file uploaded but no link was returned", "path", filePath)
	}

	cfg := q.snapshotConfig()

	// Post-action: copy clean webViewLink to clipboard.
	if cfg.CopyLinkToClipboard && result.WebViewLink != "" && q.post.CopyToClipboard != nil {
		if err := q.post.CopyToClipboard(result.WebViewLink); err != nil {
			q.logger.Error("processor: copy to clipboard failed", "error", err)
		}
	}

	// Post-action: move local file to Windows Recycle Bin.
	// Close the open file handle before SHFileOperationW so Windows does not reject deletion.
	if cfg.TrashLocalAfterUpload {
		closeJobFile()
		if err := win32.TrashFile(filePath); err != nil {
			q.logger.Error("processor: trash local file failed", "path", filePath, "error", err)
		} else {
			q.logger.Info("processor: local file sent to recycle bin", "path", filePath)
		}
	}
}

// Busy reports whether there are uploads currently being processed or waiting
// in the FIFO queue. Files held for OAuth onboarding are not counted: they are
// already protected on disk and resume after login.
func (q *Queue) Busy() bool {
	if q == nil {
		return false
	}
	return q.active.Load() > 0 || len(q.jobs) > 0
}

// Close stops the worker pool and closes any held onboarding file handles.
func (q *Queue) Close() {
	q.cancel()
	close(q.jobs)
	q.wg.Wait()

	q.heldMu.Lock()
	for p, f := range q.heldFiles {
		if f != nil {
			_ = f.Close()
		}
		delete(q.heldFiles, p)
	}
	q.heldMu.Unlock()
}
