//go:build windows

package db

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Store wraps a SQLite database in WAL mode for the uploaded_files history.
type Store struct {
	db *sql.DB
}

// UploadedFile mirrors one row in the uploaded_files table.
type UploadedFile struct {
	ID             int64
	SHA256         string
	AccountEmail   string
	FileName       string
	OriginalExt    string
	FileSize       int64
	TargetFolderID string
	DriveFileID    string
	WebViewLink    string
	Converted      bool
	UploadedAt     time.Time
}

// Open creates or opens history.db with the required PRAGMA settings and schema.
func Open(path string) (*Store, error) {
	sqlDB, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// Serialize all writes through a single connection (WAL + busy_timeout).
	sqlDB.SetMaxOpenConns(1)

	if _, err := sqlDB.Exec(`PRAGMA journal_mode = WAL; PRAGMA synchronous = NORMAL; PRAGMA busy_timeout = 5000;`); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("configure sqlite pragmas: %w", err)
	}

	if err := migrate(sqlDB); err != nil {
		_ = sqlDB.Close()
		return nil, err
	}
	return &Store{db: sqlDB}, nil
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow("PRAGMA user_version;").Scan(&version); err != nil {
		return fmt.Errorf("read sqlite schema version: %w", err)
	}

	const schema = `
CREATE TABLE IF NOT EXISTS uploaded_files (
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
    UNIQUE(sha256, account_email, file_name)
);

CREATE INDEX IF NOT EXISTS idx_hash_account ON uploaded_files(sha256, account_email);
CREATE INDEX IF NOT EXISTS idx_name_folder_account ON uploaded_files(file_name, target_folder_id, account_email);
CREATE INDEX IF NOT EXISTS idx_uploaded_at ON uploaded_files(uploaded_at DESC);
`
	if _, err := db.Exec(schema); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}

	if version >= schemaVersion {
		return nil
	}
	if err := upgradeToSchemaVersion1(db); err != nil {
		return err
	}
	return nil
}

// schemaVersion 1 changed the dedup key from (sha256, account_email) to
// (sha256, account_email, file_name) so renaming a file is treated as a new
// upload instead of re-opening the previous Drive copy.
const schemaVersion = 1

// upgradeToSchemaVersion1 rebuilds legacy tables whose UNIQUE constraint does
// not include file_name. Rebuilding is safe and idempotent because the source
// rows are copied before the old table is dropped.
func upgradeToSchemaVersion1(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin schema upgrade: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	stmts := []string{
		`DROP TABLE IF EXISTS uploaded_files_v1;`,
		`CREATE TABLE uploaded_files_v1 (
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
		    UNIQUE(sha256, account_email, file_name)
		);`,
		`INSERT OR IGNORE INTO uploaded_files_v1
		    (id, sha256, account_email, file_name, original_ext, file_size,
		     target_folder_id, drive_file_id, web_view_link, converted, uploaded_at)
		    SELECT id, sha256, account_email, file_name, original_ext, file_size,
		           target_folder_id, drive_file_id, web_view_link, converted, uploaded_at
		    FROM uploaded_files;`,
		`DROP TABLE uploaded_files;`,
		`ALTER TABLE uploaded_files_v1 RENAME TO uploaded_files;`,
		`CREATE INDEX IF NOT EXISTS idx_hash_account ON uploaded_files(sha256, account_email);`,
		`CREATE INDEX IF NOT EXISTS idx_name_folder_account ON uploaded_files(file_name, target_folder_id, account_email);`,
		`CREATE INDEX IF NOT EXISTS idx_uploaded_at ON uploaded_files(uploaded_at DESC);`,
		`PRAGMA user_version = 1;`,
	}
	for _, stmt := range stmts {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("upgrade sqlite schema to v1: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit schema upgrade: %w", err)
	}
	return nil
}

// LookupByHash finds a record matching the exact (sha256, account_email) pair.
// Because the same content may live under several names, the most recent row
// is returned. Returns nil, nil if no match is found.
func (s *Store) LookupByHash(sha256, accountEmail string) (*UploadedFile, error) {
	const q = `SELECT id, sha256, account_email, file_name, original_ext, file_size,
	           target_folder_id, drive_file_id, web_view_link, converted, uploaded_at
	           FROM uploaded_files WHERE sha256 = ? AND account_email = ?
	           ORDER BY uploaded_at DESC LIMIT 1`
	row := s.db.QueryRow(q, sha256, accountEmail)
	uf := &UploadedFile{}
	var converted int
	err := row.Scan(&uf.ID, &uf.SHA256, &uf.AccountEmail, &uf.FileName, &uf.OriginalExt,
		&uf.FileSize, &uf.TargetFolderID, &uf.DriveFileID, &uf.WebViewLink, &converted, &uf.UploadedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup by hash: %w", err)
	}
	uf.Converted = converted != 0
	return uf, nil
}

// LookupByHashAndName finds a record by (sha256, file_name, account_email).
// This is the anti-duplicate cache key: the exact same bytes under a different
// name must be uploaded as a new file (and opened from its own Drive copy).
// Returns nil, nil if no match is found.
func (s *Store) LookupByHashAndName(sha256, fileName, accountEmail string) (*UploadedFile, error) {
	const q = `SELECT id, sha256, account_email, file_name, original_ext, file_size,
	           target_folder_id, drive_file_id, web_view_link, converted, uploaded_at
	           FROM uploaded_files WHERE sha256 = ? AND file_name = ? AND account_email = ?
	           ORDER BY uploaded_at DESC LIMIT 1`
	row := s.db.QueryRow(q, sha256, fileName, accountEmail)
	uf := &UploadedFile{}
	var converted int
	err := row.Scan(&uf.ID, &uf.SHA256, &uf.AccountEmail, &uf.FileName, &uf.OriginalExt,
		&uf.FileSize, &uf.TargetFolderID, &uf.DriveFileID, &uf.WebViewLink, &converted, &uf.UploadedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup by hash/name: %w", err)
	}
	uf.Converted = converted != 0
	return uf, nil
}

// LookupByNameFolderAccount finds a record by (file_name, target_folder_id, account_email).
// Returns nil, nil if no match.
func (s *Store) LookupByNameFolderAccount(fileName, targetFolderID, accountEmail string) (*UploadedFile, error) {
	const q = `SELECT id, sha256, account_email, file_name, original_ext, file_size,
	           target_folder_id, drive_file_id, web_view_link, converted, uploaded_at
	           FROM uploaded_files WHERE file_name = ? AND target_folder_id = ? AND account_email = ?
	           ORDER BY uploaded_at DESC LIMIT 1`
	row := s.db.QueryRow(q, fileName, targetFolderID, accountEmail)
	uf := &UploadedFile{}
	var converted int
	err := row.Scan(&uf.ID, &uf.SHA256, &uf.AccountEmail, &uf.FileName, &uf.OriginalExt,
		&uf.FileSize, &uf.TargetFolderID, &uf.DriveFileID, &uf.WebViewLink, &converted, &uf.UploadedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup by name/folder/account: %w", err)
	}
	uf.Converted = converted != 0
	return uf, nil
}

// Upsert inserts or replaces (by UNIQUE(sha256, account_email, file_name)) an
// upload record. Renaming the same content creates a separate row, so both the
// old and the new Drive copy stay in history.
func (s *Store) Upsert(uf *UploadedFile) error {
	const q = `INSERT INTO uploaded_files (sha256, account_email, file_name, original_ext, file_size,
	           target_folder_id, drive_file_id, web_view_link, converted, uploaded_at)
	           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP)
	           ON CONFLICT(sha256, account_email, file_name) DO UPDATE SET
	               original_ext = excluded.original_ext,
	               file_size = excluded.file_size,
	               target_folder_id = excluded.target_folder_id,
	               drive_file_id = excluded.drive_file_id,
	               web_view_link = excluded.web_view_link,
	               converted = excluded.converted,
	               uploaded_at = CURRENT_TIMESTAMP`
	converted := 0
	if uf.Converted {
		converted = 1
	}
	_, err := s.db.Exec(q, uf.SHA256, uf.AccountEmail, uf.FileName, uf.OriginalExt,
		uf.FileSize, uf.TargetFolderID, uf.DriveFileID, uf.WebViewLink, converted)
	if err != nil {
		return fmt.Errorf("upsert uploaded file: %w", err)
	}
	return nil
}

// UpdateDriveFile updates drive_file_id, web_view_link, converted, and sha256 for an existing
// record (used when overwriting a modified file on Drive via files.Update).
func (s *Store) UpdateDriveFile(id int64, sha256, driveFileID, webViewLink string, converted bool) error {
	const q = `UPDATE uploaded_files SET sha256 = ?, drive_file_id = ?, web_view_link = ?,
	           converted = ?, uploaded_at = CURRENT_TIMESTAMP WHERE id = ?`
	conv := 0
	if converted {
		conv = 1
	}
	_, err := s.db.Exec(q, sha256, driveFileID, webViewLink, conv, id)
	if err != nil {
		return fmt.Errorf("update drive file record %d: %w", id, err)
	}
	return nil
}

// RecentFiles returns the last n uploaded files ordered by uploaded_at DESC.
func (s *Store) RecentFiles(n int) ([]*UploadedFile, error) {
	const q = `SELECT id, sha256, account_email, file_name, original_ext, file_size,
	           target_folder_id, drive_file_id, web_view_link, converted, uploaded_at
	           FROM uploaded_files ORDER BY uploaded_at DESC LIMIT ?`
	rows, err := s.db.Query(q, n)
	if err != nil {
		return nil, fmt.Errorf("recent files query: %w", err)
	}
	defer rows.Close()

	var files []*UploadedFile
	for rows.Next() {
		uf := &UploadedFile{}
		var converted int
		if err := rows.Scan(&uf.ID, &uf.SHA256, &uf.AccountEmail, &uf.FileName, &uf.OriginalExt,
			&uf.FileSize, &uf.TargetFolderID, &uf.DriveFileID, &uf.WebViewLink, &converted, &uf.UploadedAt); err != nil {
			return nil, fmt.Errorf("scan recent file row: %w", err)
		}
		uf.Converted = converted != 0
		files = append(files, uf)
	}
	return files, rows.Err()
}

// DeleteAll removes all records from the uploaded_files table.
func (s *Store) DeleteAll() error {
	if _, err := s.db.Exec("DELETE FROM uploaded_files"); err != nil {
		return fmt.Errorf("delete all uploaded files: %w", err)
	}
	return nil
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}
