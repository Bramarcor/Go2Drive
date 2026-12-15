package processor

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go2drive/internal/auth"
	"go2drive/internal/config"
	"go2drive/internal/drive"
)

func TestIsTempFile(t *testing.T) {
	temps := []string{
		`C:\docs\~$report.docx`,
		`C:\downloads\file.tmp`,
		`C:\downloads\file.crdownload`,
		`C:\downloads\file.part`,
	}
	for _, p := range temps {
		if !IsTempFile(p) {
			t.Errorf("expected %q to be detected as temp file", p)
		}
	}

	valid := []string{
		`C:\docs\report.docx`,
		`C:\docs\budget.xlsx`,
	}
	for _, p := range valid {
		if IsTempFile(p) {
			t.Errorf("expected %q NOT to be temp file", p)
		}
	}
}

func TestAcquireAndEnqueueFiltersAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.CopyLinkToClipboard = true

	var active atomic.Int32
	var maxObserved atomic.Int32
	var processedCount atomic.Int32
	var mu sync.Mutex
	var openedURLs []string
	var copiedLinks []string

	q := NewQueue(nil, nil, cfg, nil, PostAction{
		OpenInBrowser: func(url string, _ string) error {
			mu.Lock()
			openedURLs = append(openedURLs, url)
			mu.Unlock()
			return nil
		},
		CopyToClipboard: func(text string) error {
			mu.Lock()
			copiedLinks = append(copiedLinks, text)
			mu.Unlock()
			return nil
		},
	})
	defer q.Close()

	q.processFn = func(_ context.Context, filePath string) (*drive.UploadResult, error) {
		cur := active.Add(1)
		for {
			prev := maxObserved.Load()
			if cur <= prev || maxObserved.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
		active.Add(-1)
		processedCount.Add(1)
		return &drive.UploadResult{
			DriveFileID: "id-" + filepath.Base(filePath),
			WebViewLink: "https://docs.google.com/document/d/" + filepath.Base(filePath),
		}, nil
	}

	// Should ignore temp file, 0-byte file, and disabled extension.
	tempPath := filepath.Join(dir, "~$ignored.docx")
	_ = os.WriteFile(tempPath, []byte("temp"), 0o644)
	emptyPath := filepath.Join(dir, "empty.docx")
	_ = os.WriteFile(emptyPath, nil, 0o644)
	pdfPath := filepath.Join(dir, "notes.pdf")
	_ = os.WriteFile(pdfPath, []byte("pdf bytes"), 0o644)

	for _, ignored := range []string{tempPath, emptyPath, pdfPath} {
		if err := q.AcquireAndEnqueue(ignored); err != nil {
			t.Fatalf("unexpected error for ignored file %q: %v", ignored, err)
		}
	}

	// Enqueue 6 valid files concurrently to verify worker pool cap of 3.
	for i := 0; i < 6; i++ {
		p := filepath.Join(dir, "doc_"+string(rune('a'+i))+".docx")
		if err := os.WriteFile(p, []byte("hello world"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := q.AcquireAndEnqueue(p); err != nil {
			t.Fatalf("AcquireAndEnqueue(%q): %v", p, err)
		}
	}

	deadline := time.Now().Add(3 * time.Second)
	for processedCount.Load() < 6 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}

	if got := processedCount.Load(); got != 6 {
		t.Fatalf("expected 6 processed files, got %d", got)
	}
	if maxObserved.Load() > maxWorkers {
		t.Fatalf("expected max %d concurrent workers, observed %d", maxWorkers, maxObserved.Load())
	}
	mu.Lock()
	if len(openedURLs) != 6 || len(copiedLinks) != 6 {
		t.Fatalf("expected 6 opened URLs and 6 copied links, got %d and %d", len(openedURLs), len(copiedLinks))
	}
	mu.Unlock()
}

func TestOnboardingQueuesFileUntilLogin(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "pending.docx")
	if err := os.WriteFile(docPath, []byte("doc bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	authMgr := auth.NewManager(filepath.Join(dir, "token.json"), "cid", "csec", nil)
	loginTriggered := make(chan struct{}, 1)

	q := NewQueue(authMgr, nil, config.DefaultConfig(), nil, PostAction{
		OpenAuthBrowser: func(_ string) error {
			select {
			case loginTriggered <- struct{}{}:
			default:
			}
			return nil
		},
	})
	defer q.Close()

	var processed atomic.Bool
	q.processFn = func(_ context.Context, p string) (*drive.UploadResult, error) {
		if p == docPath {
			processed.Store(true)
		}
		return &drive.UploadResult{DriveFileID: "id1", WebViewLink: "https://docs.google.com/d/id1"}, nil
	}

	if err := q.AcquireAndEnqueue(docPath); err != nil {
		t.Fatalf("AcquireAndEnqueue: %v", err)
	}

	select {
	case <-loginTriggered:
	case <-time.After(2 * time.Second):
		t.Fatal("expected OAuth login flow to be triggered when not logged in")
	}

	if processed.Load() {
		t.Fatal("file should not process before login completes")
	}
	pending := authMgr.DrainPendingFiles()
	if len(pending) != 1 || pending[0] != docPath {
		t.Fatalf("expected %q in pending queue, got %v", docPath, pending)
	}
}

func TestSingleFileModeDropsConcurrentUploads(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "primero.docx")
	second := filepath.Join(dir, "segundo.docx")
	for _, p := range []string{first, second} {
		if err := os.WriteFile(p, []byte("document bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.DefaultConfig()
	cfg.SingleFileMode = true

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var processed atomic.Int32
	var infoCalls atomic.Int32
	notified := make(chan string, 2)

	q := NewQueue(nil, nil, cfg, nil, PostAction{
		NotifyInfo: func(_, message string) {
			infoCalls.Add(1)
			notified <- message
		},
	})
	defer q.Close()

	q.processFn = func(_ context.Context, p string) (*drive.UploadResult, error) {
		processed.Add(1)
		if p == first {
			started <- struct{}{}
			<-release
		}
		return &drive.UploadResult{DriveFileID: "id", WebViewLink: "https://drive.google.com/file/d/id/view"}, nil
	}

	if err := q.AcquireAndEnqueue(first); err != nil {
		t.Fatalf("AcquireAndEnqueue(first): %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first upload did not start")
	}

	if err := q.AcquireAndEnqueue(second); err != nil {
		t.Fatalf("AcquireAndEnqueue(second): %v", err)
	}

	select {
	case <-notified:
	case <-time.After(2 * time.Second):
		t.Fatal("expected a notice for the file dropped while the slot was busy")
	}

	close(release)

	// Give the workers time to pick up any remaining job before asserting.
	deadline := time.Now().Add(2 * time.Second)
	for processed.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	if got := processed.Load(); got != 1 {
		t.Fatalf("expected only one upload in single-file mode, got %d", got)
	}
	if got := infoCalls.Load(); got != 1 {
		t.Fatalf("expected exactly one informational notice, got %d", got)
	}
}

func TestBusyReflectsActiveAndQueuedJobs(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "busy.docx")
	if err := os.WriteFile(docPath, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{}, 1)
	release := make(chan struct{})
	q := NewQueue(nil, nil, config.DefaultConfig(), nil, PostAction{})
	defer q.Close()
	if q.Busy() {
		t.Fatal("fresh queue should not be busy")
	}
	q.processFn = func(_ context.Context, _ string) (*drive.UploadResult, error) {
		started <- struct{}{}
		<-release
		return &drive.UploadResult{WebViewLink: "https://example.invalid", DriveFileID: "id"}, nil
	}

	if err := q.AcquireAndEnqueue(docPath); err != nil {
		t.Fatalf("AcquireAndEnqueue: %v", err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("upload never started")
	}
	if !q.Busy() {
		t.Fatal("queue should be busy while uploading")
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for q.Busy() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if q.Busy() {
		t.Fatal("queue should be idle after upload finished")
	}
}
