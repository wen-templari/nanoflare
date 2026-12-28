package nanoflare

import (
	"context"
	"testing"
	"time"
)

func TestBucketJobsConcurrentRunners(t *testing.T) {
	store := newObjectBackedRepo()
	storage := newMemoryObjectStore()
	a := NewServiceWithObjects(store, &recordingWriter{}, storage)
	b := NewServiceWithObjects(store, &recordingWriter{}, storage)
	bucket, err := a.CreateObjectStorageBucket(CreateObjectStorageBucketInput{Name: "jobs"})
	if err != nil {
		t.Fatal(err)
	}
	key := objectStorageBucketPath(bucket.ID, "file")
	if _, err := storage.Put(objectStorageBucketScope, key, "text/plain", []byte("old")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	prefix := ""
	job, err := a.CreateBucketJob(ctx, "", bucket.ID, "prefixDelete", &prefix, "")
	if err != nil {
		t.Fatal(err)
	}
	same, err := b.CreateBucketJob(ctx, "", bucket.ID, "prefixDelete", &prefix, "")
	if err != nil || same.ID != job.ID {
		t.Fatal(same, err)
	}
	failures := make(chan error, 2)
	for _, runner := range []*Service{a, b} {
		stop := runner.StartBucketJobs(ctx, func(err error) {
			select {
			case failures <- err:
			default:
			}
		})
		defer stop()
	}
	for {
		jobs, err := store.BucketJobs(ctx, BucketJobQuery{ID: job.ID})
		if err != nil {
			t.Fatal(err)
		}
		if jobs[0].Status == "COMPLETED" {
			break
		}
		select {
		case err := <-failures:
			t.Fatal(err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	if _, err := storage.Put(objectStorageBucketScope, key, "text/plain", []byte("new")); err != nil {
		t.Fatal(err)
	}
	// A runner that fetched the original queue before completion must recheck it.
	if _, err := a.runBucketPage(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Head(objectStorageBucketScope, key); err != nil {
		t.Fatal(err)
	}
}
