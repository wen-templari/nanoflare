package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/lib/pq"
)

// Run the actual entry point so a fatal exit or unhandled signal fails the test.
func TestDaemonProcess(t *testing.T) {
	if os.Getenv("NANOFLARE_TEST_DAEMON") != "1" {
		return
	}
	os.Args = append([]string{os.Args[0]}, flag.Args()...)
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	main()
}

func TestDaemonShutdown(t *testing.T) {
	for _, scenario := range []string{"reconcile failure", "SIGTERM during reconcile", "control bind failure", "SIGTERM during request"} {
		t.Run(scenario, func(t *testing.T) {
			dsn, checkRows := participantDatabase(t)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			preparing, release := make(chan struct{}, 1), make(chan struct{})
			runner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/generations/test/commit" {
					return
				}
				if r.URL.Path != "/v1/generations/prepare" {
					http.NotFound(w, r)
					return
				}
				preparing <- struct{}{}
				select {
				case <-release:
				case <-ctx.Done():
					return
				}
				if scenario == "reconcile failure" {
					http.Error(w, "forced reconcile failure", 500)
					return
				}
				fmt.Fprint(w, `{"generation":"test"}`)
			}))
			defer runner.Close()
			control := testListener(t)
			private := testListener(t)
			addr, runtimeAddr := control.Addr().String(), private.Addr().String()
			private.Close()
			if scenario != "control bind failure" {
				control.Close()
			}
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDaemonProcess$", "--",
				"-workerd", "./workerd", "-runner-url", runner.URL, "-runner-token", "test", "-addr", addr, "-runtime-addr", runtimeAddr,
				"-ingress-addr", "127.0.0.1:0", "-workerd-egress-addr", "127.0.0.1:0")
			cmd.Dir = t.TempDir()
			if err := os.WriteFile(filepath.Join(cmd.Dir, "workerd"), []byte("#!/bin/sh\necho workerd 2026-01-01\n"), 0700); err != nil {
				t.Fatal(err)
			}
			cmd.Env = []string{"NANOFLARE_TEST_DAEMON=1", "DATABASE_URL=" + dsn}
			var output bytes.Buffer
			cmd.Stdout, cmd.Stderr = &output, &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var exitErr error
			go func() { exitErr = cmd.Wait(); close(done) }()
			defer func() {
				cancel()
				<-done
				if t.Failed() {
					t.Log(output.String())
				}
			}()
			select {
			case <-preparing:
			case <-done:
				t.Fatalf("exited before reconciliation: %v", exitErr)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			checkRows(1)
			terminate := func() {
				if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "SIGTERM during reconcile" {
				terminate()
			}
			close(release)
			if scenario == "SIGTERM during request" {
				holdControlRequest(t, addr, runtimeAddr, terminate, checkRows)
			}
			<-done
			if ctx.Err() != nil {
				t.Fatal(ctx.Err())
			}
			checkRows(0)
			switch scenario {
			case "reconcile failure":
				if exitErr == nil || !strings.Contains(output.String(), "forced reconcile failure") {
					t.Fatalf("expected reconciliation failure, got %v", exitErr)
				}
			case "control bind failure":
				if exitErr == nil || !strings.Contains(output.String(), "control API: listen") {
					t.Fatalf("expected bind failure, got %v", exitErr)
				}
			default:
				if exitErr != nil {
					t.Fatal(exitErr)
				}
			}
		})
	}
}

func testListener(t *testing.T) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// Wait for the handler to start reading a request, then hold its body until
// Shutdown stops accepting connections. Runtime callbacks must still work.
func holdControlRequest(t *testing.T, addr, runtimeAddr string, terminate func(), checkRows func(int)) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	waitFor := func(listening bool) net.Conn {
		for time.Now().Before(deadline) {
			conn, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
			if (err == nil) == listening {
				return conn
			}
			if conn != nil {
				conn.Close()
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for listening=%v", listening)
		return nil
	}
	conn := waitFor(true)
	defer conn.Close()
	conn.SetDeadline(deadline)
	fmt.Fprint(conn, "POST /v1/auth/login HTTP/1.1\r\nHost: localhost\r\nContent-Length: 1\r\nExpect: 100-continue\r\n\r\n")
	reader := bufio.NewReader(conn)
	readStatus := func(want int) {
		resp, err := http.ReadResponse(reader, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("got %s, want %d", resp.Status, want)
		}
	}
	readStatus(http.StatusContinue)
	terminate()
	waitFor(false)
	checkRows(1)
	client := http.Client{Timeout: time.Second}
	resp, err := client.Get("http://" + runtimeAddr + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	fmt.Fprint(conn, "{")
	readStatus(http.StatusBadRequest)
}

// Always exercise process shutdown. With PostgreSQL configured, also verify
// actual registration and removal in a fresh schema for each process.
func participantDatabase(t *testing.T) (string, func(int)) {
	t.Helper()
	url := os.Getenv("NANOFLARE_TEST_POSTGRES_URL")
	if url == "" {
		return "", func(int) {}
	}
	dsn, err := pq.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("postgres", url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	schema := fmt.Sprintf("daemon_shutdown_%d", time.Now().UnixNano())
	if _, err = db.Exec("CREATE SCHEMA " + schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	})
	return dsn + " search_path=" + schema, func(want int) {
		t.Helper()
		var got int
		if err := db.QueryRow("SELECT count(*) FROM " + schema + ".deployment_cleanup_participants").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("cleanup participants = %d, want %d", got, want)
		}
	}
}
