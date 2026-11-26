package db

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAndMigrate(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	var journalMode string
	if err := store.db.QueryRow("PRAGMA journal_mode;").Scan(&journalMode); err != nil {
		t.Fatalf("query journal_mode: %v", err)
	}
	if !strings.EqualFold(journalMode, "wal") {
		t.Fatalf("expected WAL journal_mode, got %q", journalMode)
	}

	// Should be able to call migrate again (IF NOT EXISTS).
	if err := migrate(store.db); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
}

func TestUpsertAndLookup(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	uf := &UploadedFile{
		SHA256:         "abc123",
		AccountEmail:   "user@example.com",
		FileName:       "report.docx",
		OriginalExt:    ".docx",
		FileSize:       1024,
		TargetFolderID: "folder1",
		DriveFileID:    "drive1",
		WebViewLink:    "https://docs.google.com/document/d/drive1",
		Converted:      true,
	}

	if err := store.Upsert(uf); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	// Same sha256 for a different account should coexist without conflict.
	ufOther := *uf
	ufOther.AccountEmail = "other@example.com"
	ufOther.DriveFileID = "drive2"
	if err := store.Upsert(&ufOther); err != nil {
		t.Fatalf("Upsert second account: %v", err)
	}

	found, err := store.LookupByHash("abc123", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHash: %v", err)
	}
	if found == nil {
		t.Fatal("expected non-nil result from LookupByHash")
	}
	if found.FileName != "report.docx" || found.DriveFileID != "drive1" {
		t.Fatalf("unexpected record: %+v", found)
	}
	if !found.Converted {
		t.Fatal("expected Converted=true")
	}

	// Upsert same (sha256, account_email) -> should update existing row
	uf.FileName = "report_v2.docx"
	if err := store.Upsert(uf); err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	updated, err := store.LookupByHash("abc123", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHash after update: %v", err)
	}
	if updated.FileName != "report_v2.docx" {
		t.Fatalf("expected updated FileName, got %q", updated.FileName)
	}
}

func TestLookupByNameFolderAccount(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	uf := &UploadedFile{
		SHA256:         "hash1",
		AccountEmail:   "user@example.com",
		FileName:       "data.xlsx",
		OriginalExt:    ".xlsx",
		FileSize:       2048,
		TargetFolderID: "folderA",
		DriveFileID:    "driveA",
		WebViewLink:    "https://docs.google.com/spreadsheets/d/driveA",
		Converted:      false,
	}
	if err := store.Upsert(uf); err != nil {
		t.Fatalf("Upsert: %v", err)
	}

	found, err := store.LookupByNameFolderAccount("data.xlsx", "folderA", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByNameFolderAccount: %v", err)
	}
	if found == nil {
		t.Fatal("expected non-nil result")
	}

	if err := store.UpdateDriveFile(found.ID, "hash2", "driveA", "https://docs.google.com/spreadsheets/d/driveA", true); err != nil {
		t.Fatalf("UpdateDriveFile: %v", err)
	}
	afterUpdate, err := store.LookupByHash("hash2", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHash after UpdateDriveFile: %v", err)
	}
	if afterUpdate == nil || !afterUpdate.Converted {
		t.Fatalf("expected updated hash2 and Converted=true, got %+v", afterUpdate)
	}

	miss, err := store.LookupByNameFolderAccount("other.xlsx", "folderA", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByNameFolderAccount miss: %v", err)
	}
	if miss != nil {
		t.Fatal("expected nil for non-existing file")
	}
}

func TestRecentFilesAndDeleteAll(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	for i := 0; i < 10; i++ {
		uf := &UploadedFile{
			SHA256:         fmt.Sprintf("hash_%d", i),
			AccountEmail:   "user@example.com",
			FileName:       fmt.Sprintf("file_%d.docx", i),
			OriginalExt:    ".docx",
			FileSize:       int64(i * 100),
			TargetFolderID: "folder1",
			DriveFileID:    fmt.Sprintf("drive_%d", i),
			WebViewLink:    fmt.Sprintf("https://docs.google.com/d/%d", i),
		}
		if err := store.Upsert(uf); err != nil {
			t.Fatalf("Upsert %d: %v", i, err)
		}
	}

	recent, err := store.RecentFiles(5)
	if err != nil {
		t.Fatalf("RecentFiles: %v", err)
	}
	if len(recent) != 5 {
		t.Fatalf("expected 5 recent files, got %d", len(recent))
	}

	if err := store.DeleteAll(); err != nil {
		t.Fatalf("DeleteAll: %v", err)
	}
	recentAfter, err := store.RecentFiles(5)
	if err != nil {
		t.Fatalf("RecentFiles after DeleteAll: %v", err)
	}
	if len(recentAfter) != 0 {
		t.Fatalf("expected 0 recent files after DeleteAll, got %d", len(recentAfter))
	}
}
