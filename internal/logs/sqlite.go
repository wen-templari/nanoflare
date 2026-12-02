package logs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

const (
	defaultOutputLimit = 500
	queueSize          = 1024
	batchSize          = 128
	pruneSize          = 4096
	flushInterval      = 100 * time.Millisecond
	maintenancePeriod  = time.Minute
)

// SQLite stores attributed Worker output with a bounded, nonblocking write queue.
type SQLite struct {
	db        *sql.DB
	retention time.Duration
	queue     chan nanoflare.WorkerOutputLine
	done      chan struct{}
	mu        sync.RWMutex
	closed    bool
	closeOnce sync.Once
	closeErr  error
	dropped   atomic.Uint64
}

func OpenSQLite(path string, retention time.Duration, maxMiB int) (*SQLite, error) {
	if retention <= 0 || maxMiB < 1 || maxMiB > 16384 {
		return nil, errors.New("Worker log retention must be positive and database size must be 1–16384 MiB")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: path}
	// A single connection serializes transactions and bounds contention between
	// pruning, writes, and the deadline-limited queries. Use a rollback journal
	// so a long read cannot retain an accumulating WAL.
	uri.RawQuery = url.Values{"_pragma": {
		"busy_timeout(1000)",
		"journal_mode(DELETE)",
		"secure_delete(ON)",
		"page_size(4096)",
		fmt.Sprintf("max_page_count(%d)", maxMiB*256),
	}}.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS worker_output (
			id INTEGER PRIMARY KEY,
			timestamp_ns INTEGER NOT NULL,
			app_id TEXT NOT NULL,
			deployment_id TEXT NOT NULL,
			level TEXT NOT NULL,
			record TEXT NOT NULL
		);
		CREATE INDEX IF NOT EXISTS worker_output_app_time ON worker_output(app_id, timestamp_ns, id);
		CREATE INDEX IF NOT EXISTS worker_output_time ON worker_output(timestamp_ns, id);
	`); err != nil {
		db.Close()
		return nil, err
	}
	file, err := os.Stat(path)
	if err != nil {
		db.Close()
		return nil, err
	}
	if file.Size() > int64(maxMiB)<<20 {
		db.Close()
		return nil, errors.New("existing Worker log database exceeds -worker-log-max-mib; increase the limit or rotate the database")
	}
	s := &SQLite{db: db, retention: retention, queue: make(chan nanoflare.WorkerOutputLine, queueSize), done: make(chan struct{})}
	go s.run()
	return s, nil
}

// Append queues a scoped log without waiting for storage.
func (s *SQLite) Append(line nanoflare.WorkerOutputLine) {
	if line.AppID == "" || line.DeploymentID == "" {
		return
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.closed {
		select {
		case s.queue <- line:
			return
		default:
		}
	}
	s.dropped.Add(1)
}

func (s *SQLite) Dropped() uint64 { return s.dropped.Load() }

// Close stops accepting records and flushes the bounded queue before closing the database.
func (s *SQLite) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.queue)
		s.mu.Unlock()
		<-s.done
		s.closeErr = s.db.Close()
	})
	return s.closeErr
}

func (s *SQLite) run() {
	defer close(s.done)
	flush := time.NewTicker(flushInterval)
	defer flush.Stop()
	prune := time.NewTicker(maintenancePeriod)
	defer prune.Stop()

	s.pruneExpired()
	batch := make([]nanoflare.WorkerOutputLine, 0, batchSize)
	write := func() {
		if len(batch) != 0 && s.write(batch) != nil {
			s.dropped.Add(uint64(len(batch)))
		}
		clear(batch)
		batch = batch[:0]
	}
	for {
		select {
		case line, ok := <-s.queue:
			if !ok {
				write()
				return
			}
			batch = append(batch, line)
			if len(batch) == batchSize {
				write()
			}
		case <-flush.C:
			write()
		case <-prune.C:
			s.pruneExpired()
		}
	}
}

func (s *SQLite) pruneExpired() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cutoff := time.Now().Add(-s.retention).UnixNano()
	for {
		result, err := s.db.ExecContext(ctx, `DELETE FROM worker_output WHERE id IN (
			SELECT id FROM worker_output WHERE timestamp_ns < ? ORDER BY timestamp_ns, id LIMIT ?
		)`, cutoff, pruneSize)
		if err != nil {
			return
		}
		count, err := result.RowsAffected()
		if err != nil || count < pruneSize {
			return
		}
	}
}

func (s *SQLite) write(batch []nanoflare.WorkerOutputLine) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := s.insert(ctx, batch, false)
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != sqlite3.SQLITE_FULL {
		return err
	}
	return s.insert(ctx, batch, true)
}

func (s *SQLite) insert(ctx context.Context, batch []nanoflare.WorkerOutputLine, evict bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if evict {
		// Reclaim pages from older records in the same transaction as the replacement batch.
		if _, err := tx.ExecContext(ctx, `DELETE FROM worker_output WHERE id IN (
			SELECT id FROM worker_output ORDER BY timestamp_ns, id LIMIT ?
		)`, 4*batchSize); err != nil {
			return err
		}
	}
	insert, err := tx.PrepareContext(ctx, `INSERT INTO worker_output
		(timestamp_ns, app_id, deployment_id, level, record) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, line := range batch {
		record, err := json.Marshal(line)
		if err != nil {
			return err
		}
		if _, err := insert.ExecContext(ctx, line.Timestamp.UnixNano(), line.AppID, line.DeploymentID, line.Level, string(record)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) Output(appID string) []nanoflare.WorkerOutputLine {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	lines, _ := s.Query(ctx, appID, nanoflare.WorkerOutputQuery{})
	return lines
}

func (s *SQLite) Query(ctx context.Context, appID string, query nanoflare.WorkerOutputQuery) ([]nanoflare.WorkerOutputLine, error) {
	if cutoff := time.Now().Add(-s.retention); query.Since.Before(cutoff) {
		query.Since = cutoff
	}
	where := []string{"app_id = ?", "timestamp_ns >= ?"}
	args := []any{appID, query.Since.UnixNano()}
	if !query.Until.IsZero() {
		where = append(where, "timestamp_ns <= ?")
		args = append(args, query.Until.UnixNano())
	}
	if query.DeploymentID != "" {
		where = append(where, "deployment_id = ?")
		args = append(args, query.DeploymentID)
	}
	if query.Level != "" {
		where = append(where, "level = ?")
		args = append(args, query.Level)
	}
	if query.Text != "" {
		where = append(where, "instr(json_extract(record, '$.message'), ?) > 0")
		args = append(args, query.Text)
	}
	if query.Limit <= 0 {
		query.Limit = defaultOutputLimit
	}
	args = append(args, query.Limit)

	// Limit the newest records first, then return them in chronological order.
	rows, err := s.db.QueryContext(ctx, `SELECT record FROM (
		SELECT record, timestamp_ns, id FROM worker_output WHERE `+strings.Join(where, " AND ")+`
		ORDER BY timestamp_ns DESC, id DESC LIMIT ?
	) ORDER BY timestamp_ns, id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lines := []nanoflare.WorkerOutputLine{}
	for rows.Next() {
		var record string
		if err := rows.Scan(&record); err != nil {
			return nil, err
		}
		var line nanoflare.WorkerOutputLine
		if err := json.Unmarshal([]byte(record), &line); err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	return lines, rows.Err()
}
