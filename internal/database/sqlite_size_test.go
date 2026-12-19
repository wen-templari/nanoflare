package database

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/clas/nanoflare/internal/nanoflare"
	sqliteDriver "modernc.org/sqlite"
	sqliteLib "modernc.org/sqlite/lib"
)

func TestSQLiteDatabaseSizeLimit(t *testing.T) {
	dir := t.TempDir()
	manager, err := NewSQLiteManagerWithSizeLimit(dir, nil, MinDatabaseMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	const largeInsert = `INSERT INTO items VALUES (zeroblob(100000))`
	if _, err := executeSizeTestSQL(manager, "capped", "exec", `CREATE TABLE items (data BLOB)`); err != nil {
		t.Fatal(err)
	}
	stats, err := manager.Stats("capped")
	if fileBytes := databaseFileSize(manager.path("capped")); err != nil || stats.StorageBytes <= fileBytes {
		t.Fatalf("storage with uncheckpointed WAL = %d, main file = %d, err = %v", stats.StorageBytes, fileBytes, err)
	}
	if _, err := executeSizeTestSQL(manager, "capped", "batch", `INSERT INTO items VALUES (X'01')`, largeInsert); !isSQLiteFull(err) {
		t.Fatalf("batch error = %v, want SQLITE_FULL", err)
	}
	result, err := executeSizeTestSQL(manager, "capped", "first", `SELECT count(*) AS n FROM items`)
	if err != nil || result.First.(map[string]any)["n"] != int64(0) {
		t.Fatalf("rows after rejected batch = %+v, err = %v", result, err)
	}
	if _, err := manager.ApplyMigration("capped", "oversized", largeInsert); !isSQLiteFull(err) {
		t.Fatalf("migration error = %v, want SQLITE_FULL", err)
	}
	if _, err := manager.ApplyMigration("capped", "oversized", `INSERT INTO items VALUES (X'01')`); err != nil {
		t.Fatalf("retry migration: %v", err)
	}
	if err := manager.dbs["capped"].Close(); err != nil {
		t.Fatal(err)
	}
	manager, err = NewSQLiteManagerWithSizeLimit(dir, nil, MinDatabaseMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := executeSizeTestSQL(manager, "capped", "run", largeInsert); !isSQLiteFull(err) {
		t.Fatalf("write after reopening = %v, want SQLITE_FULL", err)
	}
	if err := manager.Delete("capped"); err != nil {
		t.Fatal(err)
	}
}

func TestSQLiteGrandfatheredSizeAndRestore(t *testing.T) {
	dir := t.TempDir()
	live := filepath.Join(dir, "older.sqlite")
	backup := filepath.Join(dir, "backup.db")
	tooLarge := filepath.Join(dir, "too-large.db")
	for _, fixture := range []struct {
		path string
		blob int
	}{{live, 100000}, {backup, 100000}, {tooLarge, 200000}} {
		db, err := sql.Open("sqlite", fixture.path)
		if err != nil {
			t.Fatal(err)
		}
		_, err = db.Exec(`PRAGMA page_size=8192; CREATE TABLE items (data BLOB);`)
		if err == nil {
			_, err = db.Exec(`INSERT INTO items VALUES (zeroblob(?))`, fixture.blob)
		}
		if err := errors.Join(err, db.Close()); err != nil {
			t.Fatal(err)
		}
	}
	fake := filepath.Join(dir, "litestream")
	script := `#!/bin/sh
while [ "$#" -gt 0 ]; do
  case "$1" in
    -dry-run) exit 0 ;;
    -o) cp "$NANOFLARE_TEST_RESTORE_DB" "$2"; exit $? ;;
  esac
  shift
done
`
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	supervisor := NewLitestreamSupervisor(true, fake, "")
	manager, err := NewSQLiteManagerWithSizeLimit(dir, supervisor, MinDatabaseMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	stats, err := manager.Stats("older")
	if err != nil || stats.StorageBytes <= MinDatabaseMaxBytes || stats.StorageBytes%8192 != 0 {
		t.Fatalf("legacy database stats = %+v, err = %v", stats, err)
	}
	if _, err := executeSizeTestSQL(manager, "older", "run", `INSERT INTO items VALUES (zeroblob(100000))`); !isSQLiteFull(err) {
		t.Fatalf("oversized database growth error = %v, want SQLITE_FULL", err)
	}
	if _, err := executeSizeTestSQL(manager, "older", "run", `DELETE FROM items`); err != nil {
		t.Fatalf("cleanup on oversized database: %v", err)
	}
	if _, err := executeSizeTestSQL(manager, "older", "run", `INSERT INTO items VALUES (zeroblob(90000))`); err != nil {
		t.Fatalf("reusing existing pages on oversized database: %v", err)
	}
	if _, err := executeSizeTestSQL(manager, "older", "run", `DELETE FROM items`); err != nil {
		t.Fatalf("cleanup on oversized database: %v", err)
	}
	t.Setenv("NANOFLARE_TEST_RESTORE_DB", tooLarge)
	if _, err := manager.Restore("older", nil); err == nil || !strings.Contains(err.Error(), "recovery limit") {
		t.Fatalf("restore above recorded ceiling = %v", err)
	}
	result, err := executeSizeTestSQL(manager, "older", "first", `SELECT count(*) AS n FROM items`)
	if err != nil || result.First.(map[string]any)["n"] != int64(0) {
		t.Fatalf("rows after rejected restore = %+v, err = %v", result, err)
	}
	if err := manager.dbs["older"].Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	manager, err = NewSQLiteManagerWithSizeLimit(dir, supervisor, MinDatabaseMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NANOFLARE_TEST_RESTORE_DB", backup)
	if err := manager.RestoreMissing("new"); err == nil || !strings.Contains(err.Error(), "recovery limit") {
		t.Fatalf("oversized restore for new database = %v", err)
	}
	if _, err := os.Stat(manager.path("new")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("rejected restore left a database file: %v", err)
	}
	if err := manager.RestoreMissing("older"); err != nil {
		t.Fatalf("recovering grandfathered database after restart: %v", err)
	}
	if err := manager.Delete("older"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(live + restoreCeilingSuffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted database left a restore ceiling: %v", err)
	}
	manager, err = NewSQLiteManagerWithSizeLimit(dir, supervisor, 262144)
	if err != nil {
		t.Fatal(err)
	}
	manager.SetDatabaseLookup(func(id string) (nanoflare.Database, error) {
		return nanoflare.Database{ID: id, MaxBytes: MinDatabaseMaxBytes}, nil
	})
	for _, restore := range []func(string) error{
		manager.RestoreMissing,
		func(id string) error { _, err := manager.Restore(id, nil); return err },
	} {
		if err := restore("capped"); err == nil || !strings.Contains(err.Error(), "65536-byte recovery limit") {
			t.Fatalf("restore exceeded explicit database cap: %v", err)
		}
	}
}

func executeSizeTestSQL(manager *SQLiteManager, databaseID, method string, queries ...string) (nanoflare.DBQueryResponse, error) {
	request := nanoflare.DBQueryRequest{Method: method}
	for _, query := range queries {
		request.Statements = append(request.Statements, nanoflare.DBStatementRequest{SQL: query})
	}
	return manager.Execute(databaseID, request)
}

func isSQLiteFull(err error) bool {
	var sqliteErr *sqliteDriver.Error
	return errors.As(err, &sqliteErr) && sqliteErr.Code() == sqliteLib.SQLITE_FULL
}
