package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/objects"
)

func TestBucketJobsAPI(t *testing.T) {
	repo := newAPIObjectBackedRepo()
	storage := newAPIObjectStore()
	service := nanoflare.NewServiceWithObjects(repo, discardWriter{}, storage)
	auth := nanoflare.NewControlAuthService(repo, "bucket-jobs")
	auth.SetTestHashCost(4)
	control := newTestServerWithRuntimeAndOAuth(service, nil, auth, nanoflare.NewOAuthService(repo), nil)
	session := signupControlUser(t, control)
	addPaidOrgForSession(t, repo.Store, session, "test-org")
	addPaidOrgForSession(t, repo.Store, session, "other-org")
	server := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("Authorization", "Bearer "+session.Token)
		control.ServeHTTP(w, r)
	})
	const base = "/v1/organizations/test-org/object-storage-buckets"
	const empty = `{"jobType":"prefixDelete","prefix":""}`
	const partial = `{"jobType":"prefixDelete","prefix":"logs/"}`
	var bucket, other nanoflare.ObjectStorageBucket
	requestJSONBytes(t, server, "POST", base, []byte(`{"name":"jobs"}`), 201, &bucket)
	requestJSONBytes(t, server, "POST", base, []byte(`{"name":"other"}`), 201, &other)
	url := base + "/" + bucket.ID
	jobs := url + "/jobs"
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	worker, err := service.CreateApp(nanoflare.CreateAppInput{OrgID: "test-org", Name: "uploader", Hostname: "upload.example.test"})
	must(err)
	_, err = service.Deploy(worker.ID, nanoflare.DeployInput{Files: []nanoflare.WorkerFile{{Path: "worker.js", Content: "export default {}"}}, CompatibilityDate: "2025-12-10", ObjectStorageBuckets: []nanoflare.ObjectStorageBucketBinding{{Binding: "OBJECTS", BucketID: bucket.ID}}})
	must(err)
	put := func(key string) error {
		_, err := service.ObjectPut(worker.RuntimeToken, bucket.ID, key, "text/plain", []byte("abc"))
		return err
	}
	must(put("logs/a"))
	must(put("logs2/b"))
	_, err = storage.Put("object-storage-buckets", "buckets/"+other.ID+"/logs/a", "text/plain", nil)
	must(err)
	for _, body := range []string{`{"jobType":"prefixDelete"}`, `{"jobType":"prefixDelete","prefix":null}`, `{"jobType":"prefixDelete","prefix":"logs"}`, `{"jobType":"prefixDelete","prefix":"/"}`, `{"jobType":"prefixDelete","prefix":"foo/../"}`, `{"jobType":"other","prefix":""}`, `{"jobType":"prefixDelete","prefix":"logs/","prefix":""}`, empty + empty} {
		requestJSONBytes(t, server, "POST", jobs, []byte(body), 400, nil)
	}
	requestJSONBytes(t, server, "POST", strings.Replace(jobs, "test-org", "other-org", 1), []byte(empty), 404, nil)
	submit := func(body, key string, status int) nanoflare.BucketJob {
		t.Helper()
		handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Idempotency-Key", key)
			server.ServeHTTP(w, r)
		})
		var j nanoflare.BucketJob
		requestJSONBytes(t, handler, "POST", jobs, []byte(body), status, &j)
		return j
	}
	j := submit(partial, "first", 200)
	if j.Status != "ENQUEUED" || j.ID == "" || submit(partial, "first", 200).ID != j.ID {
		t.Fatal(j)
	}
	submit(empty, "first", 409)
	submit(empty, "second", 409)
	if !errors.Is(put("logs/new"), nanoflare.ErrBucketJobActive) {
		t.Fatal("accepted overlapping write")
	}
	must(put("live/c"))
	requestJSON(t, server, "DELETE", url, 409, nil)
	requestJSON(t, server, "GET", base+"/"+other.ID+"/jobs/"+j.ID, 404, nil)
	drain := func(id string) {
		t.Helper()
		for range 5 {
			more, err := service.RunBucketJobs(context.Background())
			must(err)
			if !more {
				break
			}
		}
		var result nanoflare.BucketJob
		requestJSON(t, server, "GET", jobs+"/"+id, 200, &result)
		if result.Status != "COMPLETED" {
			t.Fatal(result)
		}
	}
	drain(j.ID)
	if _, err := storage.Head("object-storage-buckets", "buckets/"+bucket.ID+"/logs/a"); !errors.Is(err, nanoflare.ErrObjectNotFound) {
		t.Fatal("prefix remained")
	}
	must(put("logs/new"))
	if submit(partial, "first", 200).Status != "COMPLETED" {
		t.Fatal("replayed job")
	}
	must(service.DeleteApp(worker.ID))
	rr := httptest.NewRecorder()
	server.ServeHTTP(rr, httptest.NewRequest("DELETE", url, nil))
	var problem struct{ Code string }
	must(json.Unmarshal(rr.Body.Bytes(), &problem))
	if rr.Code != 409 || problem.Code != "bucket_not_empty" {
		t.Fatal(rr.Body.String())
	}
	metrics, err := repo.ObjectStorageBucketMetrics(bucket.ID)
	must(err)
	if metrics.Size != 9 || metrics.ObjectCount != 3 {
		t.Fatal(metrics)
	}
	full := submit(empty, "second", 200)
	drain(full.ID)
	var history struct{ Jobs []nanoflare.BucketJob }
	requestJSON(t, server, "GET", jobs, 200, &history)
	if len(history.Jobs) != 2 {
		t.Fatal(history)
	}
	requestJSON(t, server, "DELETE", url, 204, nil)
	_, err = storage.Head("object-storage-buckets", "buckets/"+other.ID+"/logs/a")
	must(err)
}

func TestBucketJobsScopes(t *testing.T) {
	repo := newAPIObjectBackedRepo()
	service := nanoflare.NewServiceWithObjects(repo, discardWriter{}, newAPIObjectStore())
	auth := nanoflare.NewControlAuthService(repo, "bucket-jobs")
	auth.SetTestHashCost(4)
	server := newTestServerWithRuntimeAndOAuth(service, nil, auth, nanoflare.NewOAuthService(repo), nil)
	session := signupControlUser(t, server)
	org := addPaidOrgForSession(t, repo.Store, session, "jobs-org")
	for _, scope := range []string{"objects:read", "objects:write"} {
		scopes := []string{scope}
		client := createOAuthClient(t, server, session.Token, org, scopes)
		token := authorizeOAuthClient(t, server, session.Token, org, client, scopes)
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Authorization", "Bearer "+token.AccessToken)
			server.ServeHTTP(w, r)
		})
		method := "POST"
		if scope == "objects:write" {
			method = "GET"
		}
		requestJSON(t, h, method, "/v1/organizations/"+org+"/object-storage-buckets/missing/jobs", 403, nil)
	}
}

func TestBucketJobsPostgresMinio(t *testing.T) {
	repo := runtimePostgres(t)
	endpoint := os.Getenv("NANOFLARE_TEST_MINIO_ENDPOINT")
	if endpoint == "" {
		t.Skip("MinIO not configured")
	}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	storage, err := objects.Open(ctx, objects.S3Config{Endpoint: endpoint, Bucket: os.Getenv("NANOFLARE_TEST_MINIO_BUCKET"), AccessKey: os.Getenv("NANOFLARE_TEST_MINIO_ACCESS_KEY"), SecretKey: os.Getenv("NANOFLARE_TEST_MINIO_SECRET_KEY")})
	must(err)
	service := nanoflare.NewServiceWithObjects(repo, discardWriter{}, storage)
	b, err := service.CreateObjectStorageBucket(nanoflare.CreateObjectStorageBucketInput{Name: "restart"})
	must(err)
	root := "buckets/" + b.ID
	const scope = "object-storage-buckets"
	for i := range 257 {
		_, err := storage.Put(scope, fmt.Sprintf("%s/old/%03d", root, i), "text/plain", []byte("a"))
		must(err)
	}
	_, err = storage.Put(scope, root, "text/plain", []byte("root"))
	must(err)
	db := repo.(interface {
		ReconcileObjectUsage(context.Context, string, int64, int64) error
		BeginObjectUsageChange(context.Context, string) (bool, error)
		SaveObjectTransfer(nanoflare.ObjectTransfer) error
		DeleteObjectTransfer(string) error
	})
	must(db.ReconcileObjectUsage(ctx, b.ID, 261, 258))
	prefix := "old/"
	must(db.SaveObjectTransfer(nanoflare.ObjectTransfer{ID: "session", BucketID: b.ID, Key: root + "/old/foo", ExpiresAt: time.Now().Add(time.Hour)}))
	if _, err := service.CreateBucketJob(ctx, "", b.ID, "prefixDelete", &prefix, "once"); !errors.Is(err, nanoflare.ErrObjectTransferConflict) {
		t.Fatal(err)
	}
	must(db.DeleteObjectTransfer("session"))
	j, err := service.CreateBucketJob(ctx, "", b.ID, "prefixDelete", &prefix, "once")
	must(err)
	more, err := service.RunBucketJobs(ctx)
	must(err)
	if !more {
		t.Fatal("expected another page")
	}
	metrics, err := repo.ObjectStorageBucketMetrics(b.ID)
	must(err)
	if metrics.Size != 5 || metrics.ObjectCount != 2 {
		t.Fatal(metrics)
	}
	// Simulate a crash after provider success but before committing the delta.
	_, err = db.BeginObjectUsageChange(ctx, b.ID)
	must(err)
	page, err := storage.PrepareBucketDelete(ctx, scope, root, prefix)
	must(err)
	err = page.Delete(ctx)
	must(err)
	restarted := nanoflare.NewServiceWithObjects(repo, discardWriter{}, storage)
	_, err = restarted.RunBucketJobs(ctx)
	must(err)
	replay, err := restarted.CreateBucketJob(ctx, "", b.ID, "prefixDelete", &prefix, "once")
	must(err)
	if replay.ID != j.ID || replay.Status != "COMPLETED" {
		t.Fatal(replay)
	}
	metrics, err = repo.ObjectStorageBucketMetrics(b.ID)
	must(err)
	if metrics.Size != 4 || metrics.ObjectCount != 1 {
		t.Fatal(metrics)
	}
	prefix = ""
	_, err = restarted.CreateBucketJob(ctx, "", b.ID, "prefixDelete", &prefix, "empty")
	must(err)
	for range 2 {
		_, err = restarted.RunBucketJobs(ctx)
		must(err)
	}
	must(restarted.DeleteObjectStorageBucket(b.ID))
	history, err := repo.BucketJobs(ctx, nanoflare.BucketJobQuery{BucketID: b.ID})
	must(err)
	if len(history) != 0 {
		t.Fatal(history)
	}
}

type failedBucketDelete struct{ *apiObjectStore }

func (f failedBucketDelete) PrepareBucketDelete(ctx context.Context, scope, root, prefix string) (nanoflare.BucketDeletePage, error) {
	return nanoflare.BucketDeletePage{Size: 6, Count: 2, Delete: func(context.Context) error {
		if err := f.Delete(scope, root+"/a"); err != nil {
			return err
		}
		return errors.New("private provider detail")
	}}, nil
}

func TestBucketJobsPartialFailure(t *testing.T) {
	for _, database := range []bool{false, true} {
		t.Run(fmt.Sprintf("postgres=%v", database), func(t *testing.T) {
			var repo nanoflare.Repository = newAPIObjectBackedRepo()
			if database {
				repo = runtimePostgres(t)
			}
			storage := failedBucketDelete{newAPIObjectStore()}
			service := nanoflare.NewServiceWithObjects(repo, discardWriter{}, storage)
			b, err := service.CreateObjectStorageBucket(nanoflare.CreateObjectStorageBucketInput{Name: "partial"})
			if err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"a", "b"} {
				if _, err := storage.Put("object-storage-buckets", "buckets/"+b.ID+"/"+key, "text/plain", []byte("abc")); err != nil {
					t.Fatal(err)
				}
			}
			if err := repo.AdjustObjectStorageBucketSize(b.ID, 6); err != nil {
				t.Fatal(err)
			}
			if err := repo.SetObjectStorageBucketObjectCount(b.ID, 2); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			prefix := ""
			job, err := service.CreateBucketJob(ctx, "", b.ID, "prefixDelete", &prefix, "retry")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := service.RunBucketJobs(ctx); err == nil {
				t.Fatal("expected partial failure")
			}
			if err := service.DeleteObjectStorageBucket(b.ID); !errors.Is(err, nanoflare.ErrBucketJobActive) {
				t.Fatal(err)
			}
			restarted := nanoflare.NewServiceWithObjects(repo, discardWriter{}, storage)
			if _, err := restarted.RunBucketJobs(ctx); err != nil {
				t.Fatal(err)
			}
			result, err := restarted.CreateBucketJob(ctx, "", b.ID, "prefixDelete", &prefix, "retry")
			if err != nil || result.ID != job.ID || result.Status != "FAILED" || result.Failure == "" || strings.Contains(result.Failure, "private") {
				t.Fatal(result, err)
			}
			m, err := repo.ObjectStorageBucketMetrics(b.ID)
			if err != nil || m.Size != 3 || m.ObjectCount != 1 {
				t.Fatal(m, err)
			}
		})
	}
}
