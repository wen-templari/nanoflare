package objects

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/clas/nanoflare/internal/nanoflare"
)

var _ nanoflare.ContextObjectStore = (*S3)(nil)

func TestS3CancellationStopsStalledTransport(t *testing.T) {
	for _, operation := range []string{"get", "head", "put", "delete", "list"} {
		t.Run(operation, func(t *testing.T) {
			entered, cancelled, release := make(chan struct{}, 1), make(chan struct{}, 1), make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				io.Copy(io.Discard, r.Body)
				entered <- struct{}{}
				select {
				case <-r.Context().Done():
					cancelled <- struct{}{}
				case <-release:
				}
			}))
			defer server.Close()
			defer close(release)
			client := newS3Client(aws.Config{
				Credentials: credentials.NewStaticCredentialsProvider("fixture", "fixture-secret", ""),
				Region:      "us-east-1",
			}, server.URL, nil)
			store := &S3{client: client, bucket: "fixture", timeout: time.Second}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() {
				var err error
				switch operation {
				case "get":
					_, err = store.GetContext(ctx, "app", "data")
				case "head":
					_, err = store.HeadContext(ctx, "app", "data")
				case "put":
					_, err = store.PutContext(ctx, "app", "data", "text/plain", []byte("body"))
				case "delete":
					err = store.DeleteContext(ctx, "app", "data")
				case "list":
					_, err = store.ListContext(ctx, "app", "data")
				}
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("storage request not started")
			}
			cancel()
			select {
			case err := <-done:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("operation did not return cancellation: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("cancelled operation kept running")
			}
			select {
			case <-cancelled:
			case <-time.After(time.Second):
				t.Fatal("S3 request remained open after cancellation")
			}
		})
	}
}

func TestS3OperationDeadlineIncludesBodyRead(t *testing.T) {
	release, cancelled := make(chan struct{}), make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		w.Header().Set("Last-Modified", "Wed, 21 Oct 2026 00:00:00 GMT")
		w.Header().Set("ETag", `"fixture"`)
		w.WriteHeader(200)
		if r.Method == http.MethodHead {
			return
		}
		w.Write([]byte("first"))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			cancelled <- struct{}{}
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	client := newS3Client(aws.Config{
		Credentials: credentials.NewStaticCredentialsProvider("fixture", "fixture-secret", ""),
		Region:      "us-east-1",
	}, server.URL, nil)
	store := &S3{client: client, bucket: "fixture", timeout: 50 * time.Millisecond}
	// Legacy callers are finite too; the deadline spans headers and full body.
	done := make(chan error, 1)
	go func() { _, err := store.Get("app", "data"); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected deadline, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("stalled body exceeded operation budget")
	}
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("body transport not cancelled")
	}
}

func TestS3OpenHasOperationDeadline(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	_, err := Open(context.Background(), S3Config{Endpoint: strings.TrimPrefix(server.URL, "http://"), AccessKey: "fixture", SecretKey: "fixture-secret", Bucket: "fixture", OperationTimeout: 50 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("startup storage deadline: %v", err)
	}
}

func TestS3DiscoversBucketRegion(t *testing.T) {
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_CONFIG_FILE", t.TempDir()+"/missing-aws-config")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", t.TempDir()+"/missing-aws-credentials")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Amz-Bucket-Region", "eu-west-1")
		if !strings.Contains(r.Header.Get("Authorization"), "/eu-west-1/s3/aws4_request") {
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	store, err := Open(context.Background(), S3Config{
		Endpoint: server.URL, Bucket: "fixture", AccessKey: "fixture", SecretKey: "fixture-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	signed, err := store.PresignDownload("app", "data", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(signed, "%2Feu-west-1%2Fs3%2F") {
		t.Fatalf("download was not signed for the bucket region: %s", signed)
	}
}
