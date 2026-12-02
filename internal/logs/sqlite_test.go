package logs

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/runtime"
)

func TestSQLiteOutputSurvivesRestartAndRespectsFilters(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker-logs.sqlite")
	store, err := OpenSQLite(path, 7*24*time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	trace := nanoflare.WorkerOutputLine{
		AppID: "worker", DeploymentID: "revision", OrgID: "org", CustomerID: "customer",
		NamespaceID: "namespace", RequestChainID: "chain", ParentInvocationID: "parent", InvocationID: "invocation",
		Timestamp: now, Level: "error", Message: "request failed [redacted]",
	}
	for _, line := range []nanoflare.WorkerOutputLine{
		{AppID: "worker", DeploymentID: "revision", Timestamp: now.Add(-8 * 24 * time.Hour), Level: "error", Message: "expired"},
		{AppID: "worker", DeploymentID: "revision", Timestamp: now.Add(-time.Second), Level: "error", Message: "earlier failed"},
		{AppID: "worker", DeploymentID: "other", Timestamp: now, Level: "error", Message: "other revision failed"},
		{AppID: "worker", DeploymentID: "revision", Timestamp: now, Level: "info", Message: "ignored level failed"},
		{AppID: "other", DeploymentID: "revision", Timestamp: now, Level: "error", Message: "other Worker failed"},
		{Timestamp: now, Level: "error", Message: "unscoped process output"},
		trace,
		{AppID: "worker", DeploymentID: "revision", Timestamp: now, Level: "error", Message: "later failed"},
	} {
		store.Append(line)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if store.Dropped() != 0 {
		t.Fatalf("dropped %d events", store.Dropped())
	}
	store, err = OpenSQLite(path, 7*24*time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	lines, err := store.Query(context.Background(), "worker", nanoflare.WorkerOutputQuery{
		DeploymentID: "revision", Level: "error", Text: "failed", Limit: 2,
		Since: now.Add(-time.Second), Until: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0] != trace || lines[1].Message != "later failed" {
		t.Fatalf("unexpected filtered output: %+v", lines)
	}
	if all := store.Output("worker"); len(all) != 5 {
		t.Fatalf("unexpected retained Worker output: %+v", all)
	}
	if output := store.Output(""); len(output) != 0 {
		t.Fatalf("unscoped output reached SQLite: %+v", output)
	}
	store.pruneExpired()
	var expired int
	if err := store.db.QueryRow("SELECT count(*) FROM worker_output WHERE timestamp_ns < ?", now.Add(-7*24*time.Hour).UnixNano()).Scan(&expired); err != nil || expired != 0 {
		t.Fatalf("expired=%d, err=%v", expired, err)
	}
}

func TestSQLiteReusesSpaceAtCapacity(t *testing.T) {
	path := filepath.Join(t.TempDir(), "worker-logs.sqlite")
	store, err := OpenSQLite(path, 7*24*time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	now := time.Now().UTC()
	for i := range 6 {
		batch := make([]nanoflare.WorkerOutputLine, batchSize)
		for j := range batch {
			batch[j] = nanoflare.WorkerOutputLine{
				AppID: "worker", DeploymentID: "revision", Timestamp: now.Add(time.Duration(i*batchSize+j) * time.Millisecond),
				Level: "info", Message: fmt.Sprintf("%d:%d %s", i, j, strings.Repeat("x", 4000)),
			}
		}
		if err := store.write(batch); err != nil {
			t.Fatal(err)
		}
	}
	file, err := os.Stat(path)
	if err != nil || file.Size() > 1<<20 {
		t.Fatalf("file=%v, err=%v", file, err)
	}
	lines := store.Output("worker")
	if len(lines) == 0 || strings.HasPrefix(lines[0].Message, "0:0 ") ||
		!strings.HasPrefix(lines[len(lines)-1].Message, fmt.Sprintf("5:%d ", batchSize-1)) {
		t.Fatalf("expected capped output including the newest batch; got %d records", len(lines))
	}
}

func TestSQLiteShedsWritesWhenQueueIsFull(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "worker-logs.sqlite"), 7*24*time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	conn, err := store.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	line := nanoflare.WorkerOutputLine{
		AppID: "worker", DeploymentID: "revision", Timestamp: time.Now().UTC(), Level: "info", Message: "queued",
	}
	for range queueSize + batchSize + 32 {
		store.Append(line)
	}
	if store.Dropped() < 32 {
		t.Fatalf("expected at least 32 overflow drops, got %d", store.Dropped())
	}
}

func TestSQLiteReceivesOutputDespiteUnavailableVector(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenSQLite(filepath.Join(dir, "worker-logs.sqlite"), 7*24*time.Hour, 1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	forwarder := runtime.NewVectorForwarder(filepath.Join(dir, "absent.sock"), 1)
	t.Cleanup(forwarder.Close)
	output := runtime.NewOutputBuffer()
	output.SetStore(store)
	output.SetForwarder(forwarder)

	output.AppendScoped("worker", "revision", "info", "kept during collector outage")
	_, _ = output.Write([]byte("raw process output\n"))

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if forwarder.Dropped() == 1 {
			lines := store.Output("worker")
			if len(lines) == 1 && lines[0].Message == "kept during collector outage" {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("forwarder drops=%d, SQLite output=%+v", forwarder.Dropped(), store.Output("worker"))
}
