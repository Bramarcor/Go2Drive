package drive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
	gapi "google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"go2drive/internal/config"
	"go2drive/internal/db"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, payload any) *http.Response {
	b, _ := json.Marshal(payload)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(b)),
	}
}

func TestDateSubfolderName(t *testing.T) {
	tests := []struct {
		mode string
		t    time.Time
		want string
	}{
		{"daily", time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC), "2026-11-26"},
		{"weekly", time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC), "2026-W48"},
		{"monthly", time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC), "2026-03"},
		{"unknown", time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), "2026-07"},
	}
	for _, tt := range tests {
		got := DateSubfolderName(tt.mode, tt.t)
		if got != tt.want {
			t.Errorf("DateSubfolderName(%q, %v) = %q, want %q", tt.mode, tt.t, got, tt.want)
		}
	}
}

func TestMimeForExt(t *testing.T) {
	tests := []struct {
		ext  string
		want string
	}{
		{".docx", "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{".doc", "application/msword"},
		{".xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
		{".pptx", "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
		{".csv", "text/csv"},
		{".unknown", "application/octet-stream"},
	}
	for _, tt := range tests {
		got := mimeForExt(tt.ext)
		if got != tt.want {
			t.Errorf("mimeForExt(%q) = %q, want %q", tt.ext, got, tt.want)
		}
	}
}

func TestShouldConvert(t *testing.T) {
	cfgOriginalOnly := &config.Config{ConvertToGoogleFormat: false, AutoConvertLegacyFormats: false}
	cfgLegacyAuto := &config.Config{ConvertToGoogleFormat: false, AutoConvertLegacyFormats: true}
	cfgAlways := &config.Config{ConvertToGoogleFormat: true, AutoConvertLegacyFormats: false}

	if ShouldConvert(".docx", cfgOriginalOnly) {
		t.Error("expected .docx not converted when both flags false")
	}
	if ShouldConvert(".doc", cfgOriginalOnly) {
		t.Error("expected .doc not converted when both flags false")
	}
	if ShouldConvert(".docx", cfgLegacyAuto) {
		t.Error("expected .docx not converted when only AutoConvertLegacyFormats is true")
	}
	for _, legacy := range []string{".doc", ".xls", ".ppt", ".DOC"} {
		if !ShouldConvert(legacy, cfgLegacyAuto) {
			t.Errorf("expected %s converted when AutoConvertLegacyFormats is true", legacy)
		}
	}
	for _, modern := range []string{".docx", ".xlsx", ".pptx", ".csv", ".odt"} {
		if !ShouldConvert(modern, cfgAlways) {
			t.Errorf("expected %s converted when ConvertToGoogleFormat is true", modern)
		}
	}
	if ShouldConvert(".pdf", cfgAlways) {
		t.Error("expected unsupported .pdf not marked for conversion")
	}
}

func TestEscapeDriveQuery(t *testing.T) {
	input := "it's a test"
	want := "it\\'s a test"
	got := escapeDriveQuery(input)
	if got != want {
		t.Errorf("escapeDriveQuery(%q) = %q, want %q", input, got, want)
	}
}

func TestIsInvalidGrantError(t *testing.T) {
	if !IsInvalidGrantError(&oauth2.RetrieveError{ErrorCode: "invalid_grant"}) {
		t.Error("expected oauth2.RetrieveError(invalid_grant) to return true")
	}
	// invalid_client arrives as a 401 from the token endpoint, but it means the
	// binary's OAuth client is wrong, not that the user's grant was revoked.
	invalidClient := &oauth2.RetrieveError{
		ErrorCode: "invalid_client",
		Response:  &http.Response{StatusCode: http.StatusUnauthorized},
	}
	if IsInvalidGrantError(invalidClient) {
		t.Error("expected invalid_client to not be treated as invalid_grant")
	}
	if IsInvalidGrantError(errors.New("some random error")) {
		t.Error("expected unrelated error to return false")
	}
}

func TestIsInvalidClientError(t *testing.T) {
	invalidClient := &oauth2.RetrieveError{
		ErrorCode: "invalid_client",
		Response:  &http.Response{StatusCode: http.StatusUnauthorized},
	}
	if !IsInvalidClientError(invalidClient) {
		t.Error("expected oauth2.RetrieveError(invalid_client) to return true")
	}
	if IsInvalidClientError(&oauth2.RetrieveError{ErrorCode: "invalid_grant"}) {
		t.Error("expected invalid_grant to not be treated as invalid_client")
	}
	if IsInvalidClientError(errors.New("some random error")) {
		t.Error("expected unrelated error to return false")
	}
}

func TestProcessFileCacheHitSkipsNetwork(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "cached.docx")
	if err := os.WriteFile(filePath, []byte("cached content"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, size, err := HashFile(filePath)
	if err != nil {
		t.Fatal(err)
	}

	store, err := db.Open(filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.Upsert(&db.UploadedFile{
		SHA256:         hash,
		AccountEmail:   "",
		FileName:       "cached.docx",
		OriginalExt:    ".docx",
		FileSize:       size,
		TargetFolderID: "folder1",
		DriveFileID:    "drive-cached-id",
		WebViewLink:    "https://docs.google.com/document/d/drive-cached-id",
		Converted:      true,
	}); err != nil {
		t.Fatal(err)
	}

	client := NewClient(nil, store, config.DefaultConfig(), "", nil)
	client.connectivityCheck = func() error {
		return errors.New("should not check connectivity on cache hit")
	}
	client.driveServiceFn = func(_ context.Context) (*gapi.Service, error) {
		return nil, errors.New("should not call Drive API on cache hit")
	}

	res, err := client.ProcessFile(context.Background(), filePath)
	if err != nil {
		t.Fatalf("ProcessFile cache hit failed: %v", err)
	}
	if !res.FromCache || res.DriveFileID != "drive-cached-id" {
		t.Fatalf("unexpected cache result: %+v", res)
	}
}

func TestProcessFileRenameIsNotCacheHit(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "report.docx")
	content := []byte("same bytes, different name")
	if err := os.WriteFile(original, content, 0o644); err != nil {
		t.Fatal(err)
	}
	hash, size, err := HashFile(original)
	if err != nil {
		t.Fatal(err)
	}

	store, err := db.Open(filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	if err := store.Upsert(&db.UploadedFile{
		SHA256:         hash,
		AccountEmail:   "",
		FileName:       "report.docx",
		OriginalExt:    ".docx",
		FileSize:       size,
		TargetFolderID: "folder1",
		DriveFileID:    "drive-original",
		WebViewLink:    "https://docs.google.com/document/d/drive-original",
	}); err != nil {
		t.Fatal(err)
	}

	// Same content under a new name: must not reuse the cached Drive copy.
	renamed := filepath.Join(dir, "report-renamed.docx")
	if err := os.WriteFile(renamed, content, 0o644); err != nil {
		t.Fatal(err)
	}

	noNetwork := errors.New("network disabled in test")
	client := NewClient(nil, store, config.DefaultConfig(), "", nil)
	client.connectivityCheck = func() error { return noNetwork }
	client.driveServiceFn = func(_ context.Context) (*gapi.Service, error) {
		return nil, errors.New("should not be reached")
	}

	if _, err := client.ProcessFile(context.Background(), renamed); !errors.Is(err, noNetwork) {
		t.Fatalf("expected renamed file to skip the cache and reach the connectivity check, got %v", err)
	}
}

func TestConcurrentSingleflightFolders(t *testing.T) {
	var createCalls atomic.Int32

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/files"):
				return jsonResponse(http.StatusOK, map[string]any{"files": []any{}}), nil
			case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/files"):
				time.Sleep(30 * time.Millisecond) // widen race window
				n := createCalls.Add(1)
				return jsonResponse(http.StatusOK, map[string]any{
					"id": "folder-" + string(rune('0'+n)),
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{}), nil
			}
		}),
	}

	driveSvc, err := gapi.NewService(context.Background(), option.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.RootFolderID = ""
	cfg.DateSubfoldersEnabled = true
	cfg.DateSubfolderMode = "monthly"

	client := NewClient(nil, nil, cfg, "", nil)

	const workers = 6
	var wg sync.WaitGroup
	ids := make([]string, workers)
	errs := make([]error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c := client.snapshotConfig()
			ids[idx], errs[idx] = client.resolveTargetFolder(context.Background(), driveSvc, "user@example.com", &c)
		}(i)
	}
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Fatalf("worker %d failed: %v", i, e)
		}
		if ids[i] != ids[0] {
			t.Fatalf("expected all workers to get same folder ID %q, worker %d got %q", ids[0], i, ids[i])
		}
	}
	if got := createCalls.Load(); got != 2 {
		t.Fatalf("expected 2 folder creations (root + subfolder) via singleflight, got %d", got)
	}
}

func TestCreateFileConversionFallbackOn400(t *testing.T) {
	var uploadAttempts atomic.Int32
	var mu sync.Mutex
	var receivedBodies []string

	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			bodyBytes, _ := io.ReadAll(r.Body)
			mu.Lock()
			receivedBodies = append(receivedBodies, string(bodyBytes))
			mu.Unlock()

			attempt := uploadAttempts.Add(1)
			if attempt == 1 {
				return jsonResponse(http.StatusBadRequest, map[string]any{
					"error": map[string]any{
						"code":    400,
						"message": "Conversion limit exceeded",
					},
				}), nil
			}
			return jsonResponse(http.StatusOK, map[string]any{
				"id":          "uploaded-original-id",
				"webViewLink": "https://drive.google.com/file/d/uploaded-original-id/view",
			}), nil
		}),
	}

	driveSvc, err := gapi.NewService(context.Background(), option.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	filePath := filepath.Join(dir, "huge.xlsx")
	if err := os.WriteFile(filePath, []byte("fake xlsx bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	client := NewClient(nil, nil, config.DefaultConfig(), "", nil)
	res, err := client.createFile(context.Background(), driveSvc, filePath, "huge.xlsx", ".xlsx", 15, "parent1", true)
	if err != nil {
		t.Fatalf("expected fallback upload to succeed, got error: %v", err)
	}
	if uploadAttempts.Load() != 2 {
		t.Fatalf("expected 2 upload attempts, got %d", uploadAttempts.Load())
	}
	if res.Converted {
		t.Fatal("expected Converted=false after fallback")
	}
	if !res.FallbackOriginal {
		t.Fatal("expected FallbackOriginal=true")
	}
	if !strings.Contains(receivedBodies[0], googleSheetsMIME) {
		t.Fatalf("expected first attempt to request Google Sheets MIME conversion")
	}
	if strings.Contains(receivedBodies[1], googleSheetsMIME) {
		t.Fatalf("expected fallback attempt NOT to include Google Sheets MIME")
	}
}

func TestProcessFileSingleFileModeTrashesPrevious(t *testing.T) {
	dir := t.TempDir()
	filePath := filepath.Join(dir, "nuevo.xlsx")
	if err := os.WriteFile(filePath, []byte("xlsx bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	var createCalls atomic.Int32
	var trashedMu sync.Mutex
	var trashedIDs []string
	var uploadBody string

	httpClient := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query().Get("q")
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/files/root1"):
			return jsonResponse(http.StatusOK, map[string]any{"id": "root1", "trashed": false}), nil
		case r.Method == http.MethodGet && strings.Contains(q, "name='Archivo actual'"):
			return jsonResponse(http.StatusOK, map[string]any{
				"files": []any{map[string]any{"id": "single-folder"}},
			}), nil
		case r.Method == http.MethodGet && strings.Contains(q, "'single-folder' in parents"):
			return jsonResponse(http.StatusOK, map[string]any{
				"files": []any{
					map[string]any{"id": "old1", "name": "viejo.docx"},
					map[string]any{"id": "old2", "name": "viejo.pptx"},
				},
			}), nil
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/files"):
			body, _ := io.ReadAll(r.Body)
			uploadBody = string(body)
			createCalls.Add(1)
			return jsonResponse(http.StatusOK, map[string]any{
				"id":          "new-id",
				"webViewLink": "https://drive.google.com/file/d/new-id/view",
			}), nil
		case (r.Method == http.MethodPatch || r.Method == http.MethodPut) && strings.Contains(r.URL.Path, "/files/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			trashedMu.Lock()
			trashedIDs = append(trashedIDs, id)
			trashedMu.Unlock()
			return jsonResponse(http.StatusOK, map[string]any{"id": id, "trashed": true}), nil
		default:
			return jsonResponse(http.StatusNotFound, map[string]any{}), nil
		}
	})}

	driveSvc, err := gapi.NewService(context.Background(), option.WithHTTPClient(httpClient))
	if err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.SingleFileMode = true
	cfg.RootFolderID = "root1"
	// These must be ignored in single-file mode.
	cfg.OverwriteModifiedFiles = true
	cfg.DateSubfoldersEnabled = true

	client := NewClient(nil, nil, cfg, "", nil)
	client.connectivityCheck = func() error { return nil }
	client.driveServiceFn = func(context.Context) (*gapi.Service, error) { return driveSvc, nil }

	res, err := client.ProcessFile(context.Background(), filePath)
	if err != nil {
		t.Fatalf("ProcessFile single-file mode failed: %v", err)
	}
	if res.DriveFileID != "new-id" {
		t.Fatalf("unexpected upload result: %+v", res)
	}
	if createCalls.Load() != 1 {
		t.Fatalf("expected exactly one upload, got %d", createCalls.Load())
	}
	if !strings.Contains(uploadBody, "single-folder") {
		t.Fatal("expected the new file to be created inside the single-file subfolder")
	}
	if !strings.Contains(uploadBody, "nuevo.xlsx") {
		t.Fatal("expected the upload metadata to contain the file name")
	}

	trashedMu.Lock()
	defer trashedMu.Unlock()
	if len(trashedIDs) != 2 {
		t.Fatalf("expected the two previous files to be trashed, got %v", trashedIDs)
	}
	for _, id := range []string{"old1", "old2"} {
		found := false
		for _, got := range trashedIDs {
			if got == id {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected %q to be trashed, got %v", id, trashedIDs)
		}
	}
}

func TestUploadThresholdMultipartVsResumable(t *testing.T) {
	small := googleapi.ProcessMediaOptions(mediaOptionsForUpload(".docx", 1024))
	if small.ChunkSize != 0 {
		t.Fatalf("expected ChunkSize=0 (multipart) for <5MB, got %d", small.ChunkSize)
	}

	large := googleapi.ProcessMediaOptions(mediaOptionsForUpload(".docx", multipartThreshold))
	if large.ChunkSize != multipartThreshold {
		t.Fatalf("expected ChunkSize=%d (resumable) for >=5MB, got %d", multipartThreshold, large.ChunkSize)
	}
}
