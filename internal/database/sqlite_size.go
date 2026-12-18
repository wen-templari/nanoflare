package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/clas/nanoflare/internal/nanoflare"
	sqliteLib "modernc.org/sqlite/lib"
)

const (
	DefaultDatabaseMaxBytes int64 = 10_000_000_000
	MinDatabaseMaxBytes     int64 = 65_536 // SQLite's largest supported page size.
	restoreCeilingSuffix          = ".restore-ceiling"
	databaseSizeSQL               = `((SELECT page_count FROM pragma_page_count('main')) * (SELECT page_size FROM pragma_page_size('main')))`
)

func (m *SQLiteManager) SetDatabaseLookup(lookup func(string) (nanoflare.Database, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.databaseLookup = lookup
	m.databaseLimits = make(map[string]int64)
}

func (m *SQLiteManager) ValidateDatabaseMaxBytes(maxBytes int64) error {
	if maxBytes < MinDatabaseMaxBytes || maxBytes > m.maxBytes {
		return fmt.Errorf("%w: max_bytes must be between %d and %d", nanoflare.ErrDatabaseSizeLimit, MinDatabaseMaxBytes, m.maxBytes)
	}
	return nil
}

func (m *SQLiteManager) databaseMaxBytes(databaseID string) (int64, error) {
	m.mu.Lock()
	maxBytes, found := m.databaseLimits[databaseID]
	lookup := m.databaseLookup
	m.mu.Unlock()
	if found || lookup == nil {
		return maxBytes, nil
	}
	database, err := lookup(databaseID)
	if err != nil {
		return 0, err
	}
	if database.MaxBytes != 0 && database.MaxBytes < MinDatabaseMaxBytes {
		return 0, fmt.Errorf("%w: stored max_bytes is below %d", nanoflare.ErrDatabaseSizeLimit, MinDatabaseMaxBytes)
	}
	// Database limits are immutable after creation and evicted on deletion.
	m.mu.Lock()
	m.databaseLimits[databaseID] = database.MaxBytes
	m.mu.Unlock()
	return database.MaxBytes, nil
}

func (m *SQLiteManager) effectiveMaxBytes(maxBytes int64) int64 {
	if maxBytes == 0 {
		return m.maxBytes
	}
	return min(maxBytes, m.maxBytes)
}

func (m *SQLiteManager) applyDatabaseSizeLimit(ctx context.Context, conn *sql.Conn, path string, maxBytes int64) error {
	var pageSize int64
	if err := conn.QueryRowContext(ctx, `PRAGMA main.page_size`).Scan(&pageSize); err != nil {
		return err
	}
	maxPages := min(m.effectiveMaxBytes(maxBytes)/pageSize, sqliteLib.SQLITE_MAX_PAGE_COUNT)
	var effectivePages int64
	if err := conn.QueryRowContext(ctx, fmt.Sprintf(`PRAGMA main.max_page_count = %d`, maxPages)).Scan(&effectivePages); err != nil {
		return err
	}
	// SQLite clamps the requested limit to the current page count for databases
	// already above the cap. Reapplying it lets the limit fall after compaction.
	if effectivePages > maxPages && maxBytes == 0 && m.litestream.Enabled() {
		if err := m.recordRestoreCeiling(path, effectivePages*pageSize); err != nil {
			log.Printf("record SQLite recovery ceiling for %s: %v", filepath.Base(path), err)
		}
	}
	return nil
}

func (m *SQLiteManager) recordExistingRestoreCeiling(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	// Every page added since the last checkpoint has at least one WAL frame.
	if info.Size() <= m.maxBytes && databaseFileSize(path+"-wal") <= m.maxBytes-info.Size() {
		return nil
	}
	size, err := sqliteSizeAtPath(path)
	if err != nil {
		return err
	}
	if size <= m.maxBytes {
		return nil
	}
	return m.recordRestoreCeiling(path, size)
}

func (m *SQLiteManager) recordRestoreCeiling(path string, size int64) error {
	ceiling, err := m.restoreCeiling(path)
	if err != nil || size <= ceiling {
		return err
	}
	// Keep the recovery allowance beside the database so Litestream can recover
	// the same database after the main file is lost or the server restarts.
	file, err := os.CreateTemp(m.dir, ".restore-ceiling-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := fmt.Fprintln(file, size)
	syncErr := file.Sync()
	if err := errors.Join(writeErr, syncErr, file.Close()); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), path+restoreCeilingSuffix); err != nil {
		return err
	}
	log.Printf("SQLite database %s exceeds %d bytes. Recorded a recovery ceiling of %d bytes", filepath.Base(path), m.maxBytes, size)
	return nil
}

func (m *SQLiteManager) restoreCeiling(path string) (int64, error) {
	data, err := os.ReadFile(path + restoreCeilingSuffix)
	if errors.Is(err, os.ErrNotExist) {
		return m.maxBytes, nil
	}
	if err != nil {
		return 0, err
	}
	ceiling, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || ceiling < MinDatabaseMaxBytes {
		return 0, fmt.Errorf("invalid SQLite recovery ceiling for %s", filepath.Base(path))
	}
	return max(m.maxBytes, ceiling), nil
}

func (m *SQLiteManager) checkRestoreSize(path, stagedPath string, maxBytes int64) error {
	ceiling := m.effectiveMaxBytes(maxBytes)
	if maxBytes == 0 {
		var err error
		ceiling, err = m.restoreCeiling(path)
		if err != nil {
			return err
		}
	}
	size, err := sqliteSizeAtPath(stagedPath)
	if err != nil {
		return err
	}
	if size > ceiling {
		return fmt.Errorf("SQLite restore is %d bytes and exceeds the %d-byte recovery limit", size, ceiling)
	}
	return nil
}

func sqliteSizeAtPath(path string) (int64, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return 0, err
	}
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(absolute), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var size int64
	err = db.QueryRow(`SELECT ` + databaseSizeSQL).Scan(&size)
	if err != nil {
		return 0, fmt.Errorf("read SQLite size for %s: %w", filepath.Base(path), err)
	}
	return size, nil
}
