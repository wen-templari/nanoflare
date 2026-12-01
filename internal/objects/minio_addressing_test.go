package objects

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
)

type addressingTransport func(*http.Request) (*http.Response, error)

func (f addressingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestMinIOBucketAddressing(t *testing.T) {
	const (
		bucket      = "fixture"
		publicHost  = "public.example.test"
		region      = "fixture-region"
		objectPath  = "/apps/app/data"
		stagingPath = "/apps/object-storage-buckets/staged-uploads/transfer"
	)
	for _, tt := range []struct {
		name       string
		mode       string
		endpoint   string
		storageDNS bool
		publicDNS  bool
	}{
		{name: "default", endpoint: "storage.example.test"},
		{name: "default with recognized endpoint", endpoint: "s3.oss-cn-hangzhou.aliyuncs.com", storageDNS: true},
		{name: "explicit path", mode: "path", endpoint: "s3.oss-cn-hangzhou.aliyuncs.com"},
		{name: "virtual-hosted", mode: "virtual-hosted", endpoint: "storage.example.test", storageDNS: true, publicDNS: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checkAddress := func(u *url.URL, endpoint, object string, dns bool) {
				t.Helper()
				host, path := endpoint, "/"+bucket+object
				if dns {
					host, path = bucket+"."+endpoint, object
				}
				if u.Host != host || u.Path != path {
					t.Errorf("address = %s%s, want %s%s", u.Host, u.Path, host, path)
				}
			}
			var paths []string
			transport := addressingTransport(func(r *http.Request) (*http.Response, error) {
				paths = append(paths, r.URL.Path)
				if len(paths) == 1 {
					checkAddress(r.URL, tt.endpoint, "/", tt.storageDNS)
				} else {
					checkAddress(r.URL, tt.endpoint, objectPath, tt.storageDNS)
				}
				if r.Method != http.MethodHead || r.URL.RawQuery != "" {
					t.Errorf("unexpected storage request: %s %s", r.Method, r.URL)
				}
				if !strings.Contains(r.Header.Get("Authorization"), "/"+region+"/s3/aws4_request") {
					t.Errorf("storage request was not signed for %s", region)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Last-Modified": {"Tue, 01 Dec 2026 10:00:00 GMT"},
						"Etag":          {`"fixture"`},
					},
					Body: io.NopCloser(strings.NewReader("")),
				}, nil
			})

			ctx := context.Background()
			store, err := openMinIO(ctx, MinIOConfig{
				Endpoint: tt.endpoint, PublicEndpoint: "https://" + publicHost, Secure: true,
				Bucket: bucket, Region: region, BucketAddressing: tt.mode,
				AccessKey: "fixture", SecretKey: "fixture-secret",
				UploadAccessKey: "fixture-upload", UploadSecretKey: "fixture-upload-secret",
			}, transport)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.HeadContext(ctx, "app", "data"); err != nil {
				t.Fatal(err)
			}
			if len(paths) != 2 {
				t.Fatalf("storage requests = %v, want bucket and object HEAD requests", paths)
			}

			checkSigned := func(rawURL string, err error, endpoint, path string, dns bool) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
				u, err := url.Parse(rawURL)
				if err != nil {
					t.Fatal(err)
				}
				checkAddress(u, endpoint, path, dns)
				if !strings.Contains(u.Query().Get("X-Amz-Credential"), "/"+region+"/s3/aws4_request") {
					t.Errorf("URL was not signed for %s", region)
				}
			}

			rawURL, err := store.PresignDownload("app", "data", time.Minute)
			checkSigned(rawURL, err, tt.endpoint, objectPath, tt.storageDNS)
			rawURL, err = store.PresignPublicDownload(ctx, "app", "data", time.Minute)
			checkSigned(rawURL, err, publicHost, objectPath, tt.publicDNS)
			rawURL, err = store.SignObjectTransfer(ctx, nanoflare.ObjectTransfer{
				ID: "transfer", Size: 10, ExpiresAt: time.Now().Add(time.Minute),
			}, 0)
			checkSigned(rawURL, err, publicHost, stagingPath, tt.publicDNS)
		})
	}
}

func TestMinIORejectsInvalidBucketAddressing(t *testing.T) {
	_, err := Open(context.Background(), MinIOConfig{BucketAddressing: "unknown"})
	if err == nil || !strings.Contains(err.Error(), "invalid MINIO_BUCKET_ADDRESSING") {
		t.Fatalf("Open returned %v, want invalid addressing error", err)
	}
}

func TestMinIOVirtualHostedRequiresExistingBucket(t *testing.T) {
	transport := addressingTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodHead {
			t.Errorf("unexpected request to provision the bucket: %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody}, nil
	})
	_, err := openMinIO(context.Background(), MinIOConfig{
		Endpoint: "storage.example.test", Bucket: "fixture", Region: "fixture-region",
		BucketAddressing: "virtual-hosted", AccessKey: "fixture", SecretKey: "fixture-secret",
	}, transport)
	if err == nil || !strings.Contains(err.Error(), `bucket "fixture" must exist`) {
		t.Fatalf("Open returned %v, want missing bucket error", err)
	}
}
