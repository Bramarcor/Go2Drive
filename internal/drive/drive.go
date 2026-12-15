//go:build windows

package drive

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"

	"go2drive/internal/auth"
	"go2drive/internal/config"
	"go2drive/internal/db"
)

const (
	connectivityHost    = "www.googleapis.com:443"
	connectivityTimeout = 1500 * time.Millisecond
	multipartThreshold  = 5 * 1024 * 1024 // 5 MB
)

// ErrNoConnectivity indicates the fast TCP check to www.googleapis.com:443 failed.
var ErrNoConnectivity = errors.New("sin conexión a internet")

// MIME type mapping for conversion to Google formats.
var convertibleMIME = map[string]string{
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".doc":  "application/msword",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".xls":  "application/vnd.ms-excel",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".ppt":  "application/vnd.ms-powerpoint",
	".csv":  "text/csv",
	".ods":  "application/vnd.oasis.opendocument.spreadsheet",
	".odt":  "application/vnd.oasis.opendocument.text",
	".odp":  "application/vnd.oasis.opendocument.presentation",
	".rtf":  "application/rtf",
}

// Google Workspace target MIME types for conversion.
const (
	googleDocsMIME   = "application/vnd.google-apps.document"
	googleSheetsMIME = "application/vnd.google-apps.spreadsheet"
	googleSlidesMIME = "application/vnd.google-apps.presentation"
)

var extToGoogleMIME = map[string]string{
	".docx": googleDocsMIME,
	".doc":  googleDocsMIME,
	".odt":  googleDocsMIME,
	".rtf":  googleDocsMIME,
	".xlsx": googleSheetsMIME,
	".xls":  googleSheetsMIME,
	".csv":  googleSheetsMIME,
	".ods":  googleSheetsMIME,
	".pptx": googleSlidesMIME,
	".ppt":  googleSlidesMIME,
	".odp":  googleSlidesMIME,
}

// Legacy formats that auto_convert_legacy_formats applies to.
var legacyExts = map[string]bool{
	".doc": true,
	".xls": true,
	".ppt": true,
}

// Client wraps the Google Drive API with Go2Drive's business logic.
type Client struct {
	authMgr     *auth.Manager
	store       *db.Store
	cfgMu       sync.RWMutex
	cfg         *config.Config
	cfgPath     string
	logger      *slog.Logger
	folderGroup singleflight.Group
	// singleFileMu serializes single-file mode uploads so at most one
	// "create + trash previous" cycle runs at a time.
	singleFileMu sync.Mutex

	// Injectable dependencies for testing.
	connectivityCheck func() error
	driveServiceFn    func(ctx context.Context) (*drive.Service, error)
}

// NewClient creates a Drive client with the given dependencies.
func NewClient(authMgr *auth.Manager, store *db.Store, cfg *config.Config, cfgPath string, logger *slog.Logger) *Client {
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	c := &Client{
		authMgr:           authMgr,
		store:             store,
		cfg:               cfg,
		cfgPath:           cfgPath,
		logger:            logger,
		connectivityCheck: CheckConnectivity,
	}
	if authMgr != nil {
		c.driveServiceFn = authMgr.NewDriveService
	}
	return c
}

// UpdateConfig replaces the in-memory config reference safely.
func (c *Client) UpdateConfig(cfg *config.Config) {
	c.cfgMu.Lock()
	c.cfg = cfg
	c.cfgMu.Unlock()
}

func (c *Client) snapshotConfig() config.Config {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	if c.cfg == nil {
		return *config.DefaultConfig()
	}
	return *c.cfg
}

// CheckConnectivity performs a quick TCP connect to googleapis.com with a 1.5s timeout.
func CheckConnectivity() error {
	conn, err := net.DialTimeout("tcp", connectivityHost, connectivityTimeout)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrNoConnectivity, err)
	}
	_ = conn.Close()
	return nil
}

// HashFile computes the SHA-256 hex digest of a local file.
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open file for hashing: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, fmt.Errorf("hash file: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// UploadResult is returned after a successful upload or cache hit.
type UploadResult struct {
	DriveFileID      string
	WebViewLink      string
	Converted        bool
	FromCache        bool // true if the file was already in Drive (hash match)
	FallbackOriginal bool // true if conversion failed due to limits and file was uploaded unconverted
}

// ProcessFile handles the full upload lifecycle for a single file per SPEC.md §5.
func (c *Client) ProcessFile(ctx context.Context, filePath string) (*UploadResult, error) {
	cfg := c.snapshotConfig()
	if cfg.SingleFileMode {
		return c.processSingleFile(ctx, filePath, &cfg)
	}

	// Step 1: Compute SHA-256 and resolve account email.
	hash, fileSize, err := HashFile(filePath)
	if err != nil {
		return nil, err
	}

	accountEmail := ""
	if c.authMgr != nil {
		accountEmail = c.authMgr.AccountEmail()
	}
	fileName := filepath.Base(filePath)
	ext := strings.ToLower(filepath.Ext(filePath))

	// Step 2: Cache lookup by (sha256, file_name, account_email). The file name is
	// part of the key: renaming a file must be treated as a brand new upload
	// instead of re-opening the previous Drive copy.
	if c.store != nil {
		cached, lookupErr := c.store.LookupByHashAndName(hash, fileName, accountEmail)
		if lookupErr != nil {
			c.logger.Error("cache lookup failed", "error", lookupErr)
		}
		if cached != nil {
			c.logger.Info("file already in Drive (cache hit)", "file", fileName, "driveID", cached.DriveFileID)
			return &UploadResult{
				DriveFileID: cached.DriveFileID,
				WebViewLink: cached.WebViewLink,
				Converted:   cached.Converted,
				FromCache:   true,
			}, nil
		}
	}

	// Step 3: Fast TCP connectivity check before invoking Google APIs.
	if c.connectivityCheck != nil {
		if err := c.connectivityCheck(); err != nil {
			return nil, err
		}
	}

	// Step 4: Get Drive service.
	if c.driveServiceFn == nil {
		return nil, errors.New("drive service provider not configured")
	}
	srv, err := c.driveServiceFn(ctx)
	if err != nil {
		return nil, fmt.Errorf("create drive service: %w", err)
	}

	// Step 5: Resolve target folder (with singleflight).
	targetFolderID, err := c.resolveTargetFolder(ctx, srv, accountEmail, &cfg)
	if err != nil {
		return nil, fmt.Errorf("resolve target folder: %w", err)
	}

	// Step 6: Check overwrite policy — lookup by (file_name, target_folder_id, account_email).
	var existingRecord *db.UploadedFile
	if cfg.OverwriteModifiedFiles && c.store != nil {
		existingRecord, err = c.store.LookupByNameFolderAccount(fileName, targetFolderID, accountEmail)
		if err != nil {
			c.logger.Error("lookup by name/folder/account failed", "error", err)
		}
	}

	// Step 7: Determine conversion.
	shouldConvert := ShouldConvert(ext, &cfg)

	// Step 8: Upload.
	var result *UploadResult
	if existingRecord != nil {
		result, err = c.updateFile(ctx, srv, filePath, fileName, ext, fileSize, existingRecord.DriveFileID, shouldConvert)
	} else {
		result, err = c.createFile(ctx, srv, filePath, fileName, ext, fileSize, targetFolderID, shouldConvert)
	}
	if err != nil {
		return nil, err
	}

	// Step 9: Upsert history record.
	if c.store != nil {
		if existingRecord != nil {
			if updateErr := c.store.UpdateDriveFile(existingRecord.ID, hash, result.DriveFileID, result.WebViewLink, result.Converted); updateErr != nil {
				c.logger.Error("failed to update history record", "error", updateErr)
			}
		} else {
			if upsertErr := c.store.Upsert(&db.UploadedFile{
				SHA256:         hash,
				AccountEmail:   accountEmail,
				FileName:       fileName,
				OriginalExt:    ext,
				FileSize:       fileSize,
				TargetFolderID: targetFolderID,
				DriveFileID:    result.DriveFileID,
				WebViewLink:    result.WebViewLink,
				Converted:      result.Converted,
			}); upsertErr != nil {
				c.logger.Error("failed to upsert history record", "error", upsertErr)
			}
		}
	}

	return result, nil
}

// processSingleFile implements single-file mode: every opened document is
// uploaded to a dedicated subfolder inside the root folder, and the previous
// file in that subfolder is sent to the Google Drive trash. SHA-256 hashing
// and every SQLite read/write are intentionally skipped (SPEC.md §5).
func (c *Client) processSingleFile(ctx context.Context, filePath string, cfg *config.Config) (*UploadResult, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("stat file for single-file mode: %w", err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("cannot upload directory %q", filePath)
	}

	fileName := filepath.Base(filePath)
	ext := strings.ToLower(filepath.Ext(filePath))

	// Fast connectivity check before invoking Google APIs.
	if c.connectivityCheck != nil {
		if err := c.connectivityCheck(); err != nil {
			return nil, err
		}
	}

	if c.driveServiceFn == nil {
		return nil, errors.New("drive service provider not configured")
	}
	srv, err := c.driveServiceFn(ctx)
	if err != nil {
		return nil, fmt.Errorf("create drive service: %w", err)
	}

	accountEmail := ""
	if c.authMgr != nil {
		accountEmail = c.authMgr.AccountEmail()
	}

	rootID, err := c.ensureRootFolder(ctx, srv, accountEmail, cfg.RootFolderName, cfg.RootFolderID)
	if err != nil {
		return nil, fmt.Errorf("resolve target folder: %w", err)
	}

	folderName := strings.TrimSpace(cfg.SingleFileFolderName)
	if folderName == "" {
		folderName = config.DefaultSingleFileFolderName
	}
	folderID, err := c.ensureSingleFileFolder(ctx, srv, accountEmail, rootID, folderName)
	if err != nil {
		return nil, err
	}

	// Only one create+trash cycle may run at a time, even with several workers.
	c.singleFileMu.Lock()
	defer c.singleFileMu.Unlock()

	previous, listErr := c.listFolderFiles(ctx, srv, folderID)
	if listErr != nil {
		// Keep going: the new upload is still useful even if cleanup fails.
		c.logger.Error("single-file mode: list previous files failed", "folder", folderName, "error", listErr)
	}

	result, err := c.createFile(ctx, srv, filePath, fileName, ext, info.Size(), folderID, ShouldConvert(ext, cfg))
	if err != nil {
		return nil, err
	}

	for _, f := range previous {
		if f.Id == result.DriveFileID {
			continue
		}
		if trashErr := c.trashDriveFile(ctx, srv, f.Id); trashErr != nil {
			c.logger.Error("single-file mode: trash previous file failed",
				"fileID", f.Id, "name", f.Name, "error", trashErr)
			continue
		}
		c.logger.Info("single-file mode: previous file sent to Drive trash",
			"fileID", f.Id, "name", f.Name)
	}

	return result, nil
}

// ensureSingleFileFolder resolves (or creates) the dedicated single-file
// subfolder under the root folder, protected with singleflight.
func (c *Client) ensureSingleFileFolder(ctx context.Context, srv *drive.Service, accountEmail, rootID, name string) (string, error) {
	key := accountEmail + ":single-file:" + rootID + "/" + name
	result, err, _ := c.folderGroup.Do(key, func() (interface{}, error) {
		return c.findOrCreateFolder(ctx, srv, name, rootID)
	})
	if err != nil {
		return "", fmt.Errorf("resolve single-file folder %q: %w", name, err)
	}
	return result.(string), nil
}

// listFolderFiles returns every non-folder file directly inside folderID.
func (c *Client) listFolderFiles(ctx context.Context, srv *drive.Service, folderID string) ([]*drive.File, error) {
	q := fmt.Sprintf("'%s' in parents and trashed=false and mimeType != 'application/vnd.google-apps.folder'",
		escapeDriveQuery(folderID))

	var files []*drive.File
	pageToken := ""
	for {
		call := srv.Files.List().
			Q(q).
			Fields("nextPageToken, files(id, name)").
			PageSize(100).
			Context(ctx)
		if pageToken != "" {
			call = call.PageToken(pageToken)
		}
		list, err := call.Do()
		if err != nil {
			return nil, fmt.Errorf("list folder %q: %w", folderID, err)
		}
		files = append(files, list.Files...)
		if list.NextPageToken == "" {
			break
		}
		pageToken = list.NextPageToken
	}
	return files, nil
}

// trashDriveFile moves a Drive file to the trash (recoverable), unlike
// files.Delete which removes it permanently.
func (c *Client) trashDriveFile(ctx context.Context, srv *drive.Service, fileID string) error {
	if fileID == "" {
		return nil
	}
	_, err := srv.Files.Update(fileID, &drive.File{Trashed: true}).
		Fields("id, trashed").
		Context(ctx).
		Do()
	if err != nil {
		return fmt.Errorf("trash drive file %q: %w", fileID, err)
	}
	return nil
}

// ShouldConvert decides whether to upload with conversion to Google Workspace format based on config.
func ShouldConvert(ext string, cfg *config.Config) bool {
	if cfg == nil {
		return false
	}
	ext = strings.ToLower(ext)
	if _, convertible := extToGoogleMIME[ext]; !convertible {
		return false
	}
	if cfg.ConvertToGoogleFormat {
		return true
	}
	if cfg.AutoConvertLegacyFormats && legacyExts[ext] {
		return true
	}
	return false
}

// resolveTargetFolder ensures the root folder exists (not trashed) and optionally
// creates date-based subfolders. Protected with singleflight by accountEmail + ":" + folderPath.
func (c *Client) resolveTargetFolder(ctx context.Context, srv *drive.Service, accountEmail string, cfg *config.Config) (string, error) {
	rootID, err := c.ensureRootFolder(ctx, srv, accountEmail, cfg.RootFolderName, cfg.RootFolderID)
	if err != nil {
		return "", err
	}

	if !cfg.DateSubfoldersEnabled {
		return rootID, nil
	}

	subName := DateSubfolderName(cfg.DateSubfolderMode, time.Now())
	key := accountEmail + ":" + cfg.RootFolderName + "/" + subName

	result, err, _ := c.folderGroup.Do(key, func() (interface{}, error) {
		return c.findOrCreateFolder(ctx, srv, subName, rootID)
	})
	if err != nil {
		return "", fmt.Errorf("resolve date subfolder %q: %w", subName, err)
	}
	return result.(string), nil
}

// ensureRootFolder verifies root_folder_id exists and is not trashed. If missing/trashed,
// creates a new one (or reuses an existing untrashed folder by name) and updates config.json.
func (c *Client) ensureRootFolder(ctx context.Context, srv *drive.Service, accountEmail, rootName, currentRootID string) (string, error) {
	key := accountEmail + ":" + rootName

	result, err, _ := c.folderGroup.Do(key, func() (interface{}, error) {
		if currentRootID != "" {
			f, getErr := srv.Files.Get(currentRootID).
				Fields("id, trashed").
				Context(ctx).Do()
			if getErr == nil && !f.Trashed {
				return f.Id, nil
			}
			c.logger.Warn("root folder missing or trashed, recreating",
				"oldID", currentRootID, "error", getErr)
		}

		// Search for an existing non-trashed root folder by name or create one.
		folderID, findErr := c.findOrCreateFolder(ctx, srv, rootName, "root")
		if findErr != nil {
			return "", fmt.Errorf("ensure root folder %q: %w", rootName, findErr)
		}

		// Persist to config.json atomically under cfgMu.
		c.cfgMu.Lock()
		if c.cfg != nil {
			c.cfg.RootFolderID = folderID
			if c.cfgPath != "" {
				if saveErr := config.Save(c.cfgPath, c.cfg); saveErr != nil {
					c.logger.Error("failed to persist root_folder_id", "error", saveErr)
				}
			}
		}
		c.cfgMu.Unlock()

		return folderID, nil
	})
	if err != nil {
		return "", err
	}
	return result.(string), nil
}

// findOrCreateFolder looks for or creates a child folder under parentID.
func (c *Client) findOrCreateFolder(ctx context.Context, srv *drive.Service, name, parentID string) (string, error) {
	q := fmt.Sprintf("mimeType='application/vnd.google-apps.folder' and name='%s' and '%s' in parents and trashed=false",
		escapeDriveQuery(name), parentID)
	list, err := srv.Files.List().
		Q(q).
		Fields("files(id)").
		PageSize(1).
		Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("search folder %q: %w", name, err)
	}
	if len(list.Files) > 0 {
		return list.Files[0].Id, nil
	}

	meta := &drive.File{
		Name:     name,
		MimeType: "application/vnd.google-apps.folder",
		Parents:  []string{parentID},
	}
	f, err := srv.Files.Create(meta).Fields("id").Context(ctx).Do()
	if err != nil {
		return "", fmt.Errorf("create folder %q: %w", name, err)
	}
	c.logger.Info("created folder in Drive", "name", name, "parent", parentID, "id", f.Id)
	return f.Id, nil
}

// DateSubfolderName returns the subfolder name for the given mode and time.
func DateSubfolderName(mode string, t time.Time) string {
	switch mode {
	case "daily":
		return t.Format("2006-01-02")
	case "weekly":
		year, week := t.ISOWeek()
		return fmt.Sprintf("%d-W%02d", year, week)
	case "monthly":
		return t.Format("2006-01")
	default:
		return t.Format("2006-01")
	}
}

func mediaOptionsForUpload(ext string, fileSize int64) []googleapi.MediaOption {
	opts := []googleapi.MediaOption{
		googleapi.ContentType(mimeForExt(ext)),
	}
	if fileSize >= multipartThreshold {
		// Force resumable upload at 5 MB threshold (5 MB is a multiple of 256 KB).
		opts = append(opts, googleapi.ChunkSize(multipartThreshold))
	} else {
		// Force single-request multipart upload below 5 MB.
		opts = append(opts, googleapi.ChunkSize(0))
	}
	return opts
}

// createFile uploads a new file to Drive via files.Create.
func (c *Client) createFile(ctx context.Context, srv *drive.Service, filePath, fileName, ext string, fileSize int64, parentID string, convert bool) (*UploadResult, error) {
	result, err := c.doCreateFile(ctx, srv, filePath, fileName, ext, fileSize, parentID, convert)
	if err != nil && convert && isConversionLimitError(err) {
		c.logger.Warn("conversion failed due to limits, retrying without conversion", "file", fileName, "error", err)
		fallbackRes, fallbackErr := c.doCreateFile(ctx, srv, filePath, fileName, ext, fileSize, parentID, false)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		fallbackRes.FallbackOriginal = true
		return fallbackRes, nil
	}
	return result, err
}

func (c *Client) doCreateFile(ctx context.Context, srv *drive.Service, filePath, fileName, ext string, fileSize int64, parentID string, convert bool) (*UploadResult, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file for upload: %w", err)
	}
	defer f.Close()

	meta := &drive.File{
		Name:    fileName,
		Parents: []string{parentID},
	}
	if convert {
		if gMIME, ok := extToGoogleMIME[ext]; ok {
			meta.MimeType = gMIME
		}
	}

	result, err := srv.Files.Create(meta).
		Fields("id, webViewLink").
		Media(f, mediaOptionsForUpload(ext, fileSize)...).
		Context(ctx).
		Do()
	if err != nil {
		return nil, fmt.Errorf("upload file %q: %w", fileName, err)
	}

	if result.WebViewLink == "" {
		result.WebViewLink = c.webViewLinkFor(ctx, srv, result.Id)
	}

	c.logger.Info("file uploaded to Drive", "file", fileName, "driveID", result.Id, "converted", convert, "webViewLink", result.WebViewLink)
	return &UploadResult{
		DriveFileID: result.Id,
		WebViewLink: result.WebViewLink,
		Converted:   convert,
	}, nil
}

// webViewLinkFor resolves a webViewLink that the create/update response omitted.
// Some Drive responses (notably the first upload of certain files) do not include
// webViewLink even when requested, which previously left the file "uploaded but
// never opened". If the extra lookup fails we fall back to the generic open URL.
func (c *Client) webViewLinkFor(ctx context.Context, srv *drive.Service, fileID string) string {
	if fileID == "" {
		return ""
	}
	fetched, err := srv.Files.Get(fileID).Fields("webViewLink").Context(ctx).Do()
	if err == nil && fetched.WebViewLink != "" {
		c.logger.Info("resolved missing webViewLink", "fileID", fileID)
		return fetched.WebViewLink
	}
	if err != nil {
		c.logger.Warn("could not fetch webViewLink, using generic link", "fileID", fileID, "error", err)
	} else {
		c.logger.Warn("Drive returned an empty webViewLink, using generic link", "fileID", fileID)
	}
	return "https://drive.google.com/open?id=" + fileID
}

// updateFile overwrites an existing Drive file via files.Update.
func (c *Client) updateFile(ctx context.Context, srv *drive.Service, filePath, fileName, ext string, fileSize int64, driveFileID string, convert bool) (*UploadResult, error) {
	result, err := c.doUpdateFile(ctx, srv, filePath, fileName, ext, fileSize, driveFileID, convert)
	if err != nil && convert && isConversionLimitError(err) {
		c.logger.Warn("conversion failed on update, retrying without conversion", "file", fileName, "error", err)
		fallbackRes, fallbackErr := c.doUpdateFile(ctx, srv, filePath, fileName, ext, fileSize, driveFileID, false)
		if fallbackErr != nil {
			return nil, fallbackErr
		}
		fallbackRes.FallbackOriginal = true
		return fallbackRes, nil
	}
	return result, err
}

func (c *Client) doUpdateFile(ctx context.Context, srv *drive.Service, filePath, fileName, ext string, fileSize int64, driveFileID string, convert bool) (*UploadResult, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("open file for update: %w", err)
	}
	defer f.Close()

	meta := &drive.File{}
	if convert {
		if gMIME, ok := extToGoogleMIME[ext]; ok {
			meta.MimeType = gMIME
		}
	}

	result, err := srv.Files.Update(driveFileID, meta).
		Fields("id, webViewLink").
		Media(f, mediaOptionsForUpload(ext, fileSize)...).
		Context(ctx).
		Do()
	if err != nil {
		return nil, fmt.Errorf("update file %q: %w", fileName, err)
	}

	if result.WebViewLink == "" {
		result.WebViewLink = c.webViewLinkFor(ctx, srv, result.Id)
	}

	c.logger.Info("file updated in Drive", "file", fileName, "driveID", result.Id, "converted", convert, "webViewLink", result.WebViewLink)
	return &UploadResult{
		DriveFileID: result.Id,
		WebViewLink: result.WebViewLink,
		Converted:   convert,
	}, nil
}

// mimeForExt returns the MIME type for a file extension.
func mimeForExt(ext string) string {
	if m, ok := convertibleMIME[ext]; ok {
		return m
	}
	return "application/octet-stream"
}

// isConversionLimitError checks if an API error is a 400 or 403 indicating conversion limits.
func isConversionLimitError(err error) bool {
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) {
		return apiErr.Code == http.StatusBadRequest || apiErr.Code == http.StatusForbidden
	}
	return false
}

// IsInvalidGrantError reports whether an error means the user's grant is no
// longer valid (revoked consent, expired refresh token, password change), which
// requires a new login. Only Google's invalid_grant qualifies: other 401s such
// as invalid_client are configuration problems, and treating them as a
// revocation would delete a token that is still perfectly usable.
func IsInvalidGrantError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *googleapi.Error
	if errors.As(err, &apiErr) && apiErr.Code == http.StatusUnauthorized {
		return true
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		return retrieveErr.ErrorCode == "invalid_grant"
	}
	return strings.Contains(err.Error(), "invalid_grant")
}

// IsInvalidClientError reports whether an error means Google does not know the
// OAuth client used to refresh the token. That happens when the running binary
// was built without credentials (placeholder client_id) or with a client that
// was deleted from the Cloud console. The stored token is still valid, so the
// session must be preserved and the user told to use a properly built binary.
func IsInvalidClientError(err error) bool {
	if err == nil {
		return false
	}
	var retrieveErr *oauth2.RetrieveError
	if errors.As(err, &retrieveErr) {
		return retrieveErr.ErrorCode == "invalid_client"
	}
	return strings.Contains(err.Error(), "invalid_client")
}

// escapeDriveQuery escapes single quotes in a Drive API query string value.
func escapeDriveQuery(s string) string {
	return strings.ReplaceAll(s, "'", "\\'")
}
