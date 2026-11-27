package db

import (
	"database/sql"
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

	// Upsert same (sha256, account_email, file_name) -> should update existing row.
	uf.DriveFileID = "drive1-updated"
	if err := store.Upsert(uf); err != nil {
		t.Fatalf("Upsert update: %v", err)
	}
	updated, err := store.LookupByHashAndName("abc123", "report.docx", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHashAndName after update: %v", err)
	}
	if updated == nil || updated.DriveFileID != "drive1-updated" {
		t.Fatalf("expected updated DriveFileID, got %+v", updated)
	}

	// Renaming the same content must create a separate record instead of
	// replacing the previous one, so the rename is re-uploaded and opened from
	// the new Drive copy.
	renamed := *uf
	renamed.FileName = "report_v2.docx"
	renamed.DriveFileID = "drive-renamed"
	if err := store.Upsert(&renamed); err != nil {
		t.Fatalf("Upsert renamed copy: %v", err)
	}

	original, err := store.LookupByHashAndName("abc123", "report.docx", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHashAndName original: %v", err)
	}
	if original == nil || original.DriveFileID != "drive1-updated" {
		t.Fatalf("expected original record to survive a rename, got %+v", original)
	}

	newName, err := store.LookupByHashAndName("abc123", "report_v2.docx", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHashAndName renamed: %v", err)
	}
	if newName == nil || newName.DriveFileID != "drive-renamed" {
		t.Fatalf("expected renamed record, got %+v", newName)
	}

	// A different name with the same bytes is not a cache hit.
	missName, err := store.LookupByHashAndName("abc123", "otro-nombre.docx", "user@example.com")
	if err != nil {
		t.Fatalf("LookupByHashAndName miss: %v", err)
	}
	if missName != nil {
		t.Fatalf("expected nil for a different file name, got %+v", missName)
	}
}

func TestOpenMigratesLegacySchemaForRenamedFiles(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")

	legacy, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}
	const legacySchema = `
CREATE TABLE uploaded_files (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    sha256 TEXT NOT NULL,
    account_email TEXT NOT NULL,
    file_name TEXT NOT NULL,
    original_ext TEXT NOT NULL,
    file_size INTEGER NOT NULL,
    target_folder_id TEXT NOT NULL,
    drive_file_id TEXT NOT NULL,
    web_view_link TEXT NOT NULL,
    converted INTEGER NOT NULL DEFAULT 0,
    uploaded_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(sha256, account_email)
);`
	if _, err := legacy.Exec(legacySchema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if _, err := legacy.Exec(`INSERT INTO uploaded_files
	    (sha256, account_email, file_name, original_ext, file_size, target_folder_id, drive_file_id, web_view_link, converted)
	    VALUES ('hash-legacy', 'user@example.com', 'viejo.docx', '.docx', 10, 'folder1', 'drive-legacy', 'https://drive/legacy', 0);`); err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatalf("close legacy db: %v", err)
	}

	store, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open after legacy schema: %v", err)
	}
	defer store.Close()

	preserved, err := store.LookupByHashAndName("hash-legacy", "viejo.docx", "user@example.com")
	if err != nil {
		t.Fatalf("lookup migrated row: %v", err)
	}
	if preserved == nil || preserved.DriveFileID != "drive-legacy" {
		t.Fatalf("legacy row was not preserved by the migration: %+v", preserved)
	}

	// After the migration the same bytes under a new name are allowed.
	if err := store.Upsert(&UploadedFile{
		SHA256:         "hash-legacy",
		AccountEmail:   "user@example.com",
		FileName:       "nuevo.docx",
		OriginalExt:    ".docx",
		FileSize:       10,
		TargetFolderID: "folder1",
		DriveFileID:    "drive-nuevo",
		WebViewLink:    "https://drive/nuevo",
	}); err != nil {
		t.Fatalf("insert renamed row after migration: %v", err)
	}

	recent, err := store.RecentFiles(10)
	if err != nil {
		t.Fatalf("RecentFiles: %v", err)
	}
	if len(recent) != 2 {
		t.Fatalf("expected 2 rows after rename, got %d", len(recent))
	}
}

func TestLookupByNameFolderAccount(t *testing.T) {	dbPath := filepath.Join(t.TempDir(), "test.db")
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
