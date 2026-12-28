package nanoflare

import (
	"context"
	"errors"
	"path"
	"sort"
	"strings"
	"time"
)

var (
	ErrBucketJobActive       = errors.New("a bucket deletion job is active")
	ErrBucketJobNotFound     = errors.New("bucket job not found")
	ErrBucketJobInput        = errors.New("expected prefixDelete with an explicit empty prefix or a canonical directory ending in /")
	ErrBucketJobsUnavailable = errors.New("bucket jobs are unavailable")
)

type BucketJob struct {
	ID           string       `json:"id"`
	BucketID     string       `json:"-"`
	RequestKey   string       `json:"-"`
	JobType      string       `json:"jobType" enum:"prefixDelete"`
	PrefixDelete PrefixDelete `json:"prefixDelete"`
	Status       string       `json:"status" enum:"ENQUEUED,RUNNING,COMPLETED,FAILED,CANCELLED"`
	CreatedAt    time.Time    `json:"createdAt"`
	Failure      string       `json:"failureReason,omitempty"`
}

type PrefixDelete struct {
	Prefix string `json:"prefix"`
}

func (j BucketJob) Active() bool { return j.Status == "ENQUEUED" || j.Status == "RUNNING" }

type BucketJobQuery struct {
	BucketID, ID, RequestKey string
	ActiveOnly               bool
}

func (s *Store) BucketJobs(ctx context.Context, q BucketJobQuery) ([]BucketJob, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	jobs := []BucketJob{}
	for _, j := range s.bucketJobs {
		if (q.BucketID != "" && j.BucketID != q.BucketID) ||
			(q.ID != "" && j.ID != q.ID) ||
			(q.RequestKey != "" && j.RequestKey != q.RequestKey) ||
			(q.ActiveOnly && !j.Active()) {
			continue
		}
		jobs = append(jobs, j)
	}
	sort.Slice(jobs, func(i, k int) bool { return jobs[i].CreatedAt.After(jobs[k].CreatedAt) })
	return jobs, ctx.Err()
}

func (s *Store) SaveBucketJob(ctx context.Context, j BucketJob) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := s.objectBuckets[j.BucketID]; !ok {
		return ErrObjectStorageBucketNotFound
	}
	if s.bucketJobs == nil {
		s.bucketJobs = make(map[string]BucketJob)
	}
	s.bucketJobs[j.ID] = j
	return nil
}

func (s *Service) ListBucketJobs(ctx context.Context, org, bucket, id string) ([]BucketJob, error) {
	b, err := s.GetObjectStorageBucketForOrg(org, bucket)
	if err != nil {
		return nil, err
	}
	jobs, err := s.store.BucketJobs(ctx, BucketJobQuery{BucketID: b.ID, ID: id})
	if err == nil && id != "" && len(jobs) == 0 {
		return nil, ErrBucketJobNotFound
	}
	return jobs, err
}

func validBucketPrefix(prefix string) bool {
	if prefix == "" {
		return true
	}
	return strings.HasSuffix(prefix, "/") && !strings.HasPrefix(prefix, "/") &&
		!strings.ContainsRune(prefix, 0) && !strings.Contains(prefix, "..") &&
		path.Clean(prefix)+"/" == prefix && prefix != "./"
}

func (s *Service) CreateBucketJob(ctx context.Context, org, bucket, kind string, prefix *string, key string) (BucketJob, error) {
	var job BucketJob
	if kind != "prefixDelete" || prefix == nil || !validBucketPrefix(*prefix) {
		return job, ErrBucketJobInput
	}
	if s.objects == nil {
		return job, ErrBucketJobsUnavailable
	}
	b, err := s.GetObjectStorageBucketForOrg(org, bucket)
	if err != nil {
		return job, err
	}
	release, err := s.lockObjectStorage(ctx, b.ID)
	if err != nil {
		return job, err
	}
	defer release()
	if _, err = s.GetObjectStorageBucketForOrg(org, b.ID); err != nil {
		return job, err
	}
	if key != "" {
		prior, err := s.store.BucketJobs(ctx, BucketJobQuery{BucketID: b.ID, RequestKey: key})
		if err != nil {
			return job, err
		}
		if len(prior) > 0 {
			if prior[0].PrefixDelete.Prefix != *prefix {
				return job, ErrIdempotencyConflict
			}
			return prior[0], nil
		}
	}
	active, err := s.store.BucketJobs(ctx, BucketJobQuery{BucketID: b.ID, ActiveOnly: true})
	if err != nil {
		return job, err
	}
	if len(active) > 0 {
		if key == "" && active[0].PrefixDelete.Prefix == *prefix {
			return active[0], nil
		}
		return job, ErrBucketJobActive
	}
	var transfers []ObjectTransfer
	if repo, ok := s.store.(objectTransferRepository); ok {
		transfers, err = repo.ListObjectTransfers(b.ID, "", "")
		if err != nil {
			return job, err
		}
	}
	job = BucketJob{BucketID: b.ID, JobType: kind, PrefixDelete: PrefixDelete{*prefix}, RequestKey: key, Status: "ENQUEUED", CreatedAt: time.Now().UTC()}
	for _, t := range transfers {
		if t.BucketID == b.ID && job.matches(t.Key) && (t.active(job.CreatedAt) || t.Buffered && t.holdsReservation()) {
			return BucketJob{}, ErrObjectTransferConflict
		}
	}
	job.ID, err = randomToken()
	if err != nil {
		return BucketJob{}, err
	}
	return job, s.store.SaveBucketJob(ctx, job)
}

func (j BucketJob) matches(storedPath string) bool {
	return j.PrefixDelete.Prefix == "" || strings.HasPrefix(storedPath, objectStorageBucketPath(j.BucketID, "")+"/"+j.PrefixDelete.Prefix)
}

// Called under the same storage lock as job creation and mutation admission.
func (s *Service) checkBucketJob(ctx context.Context, bucket, storedPath string) error {
	jobs, err := s.store.BucketJobs(ctx, BucketJobQuery{BucketID: bucket, ActiveOnly: true})
	if err != nil {
		return err
	}
	if len(jobs) > 0 && (storedPath == "" || jobs[0].matches(storedPath)) {
		return ErrBucketJobActive
	}
	return nil
}

// BucketDeletePage separates read-only enumeration from the mutation. The
// ledger only becomes dirty once there are actual keys to delete.
type BucketDeletePage struct {
	Size, Count int64
	Delete      func(context.Context) error
}

type bucketPageProvider interface {
	PrepareBucketDelete(context.Context, string, string, string) (BucketDeletePage, error)
}

func (s *Service) prepareBucketDelete(ctx context.Context, j BucketJob) (BucketDeletePage, error) {
	root := objectStorageBucketPath(j.BucketID, "")
	if provider, ok := s.objects.(bucketPageProvider); ok {
		return provider.PrepareBucketDelete(ctx, objectStorageBucketScope, root, j.PrefixDelete.Prefix)
	}
	// In-memory stores return keys relative to the listed directory.
	var page BucketDeletePage
	objects, err := s.objects.List(objectStorageBucketScope, root)
	if err != nil {
		return page, err
	}
	var keys []string
	for _, o := range objects {
		key := root + "/" + o.Key
		if !j.matches(key) {
			continue
		}
		if objectStorageBucketPath(j.BucketID, o.Key) != key {
			return page, errors.New("invalid stored object key")
		}
		keys = append(keys, key)
		page.Size += o.Size
		page.Count++
		if page.Count == 256 {
			break
		}
	}
	if page.Count == 0 && j.PrefixDelete.Prefix == "" {
		info, err := s.objectHeadContext(ctx, objectStorageBucketScope, root)
		if err == nil {
			keys = append(keys, root)
			page.Count, page.Size = 1, info.Size
		} else if !errors.Is(err, ErrObjectNotFound) {
			return page, err
		}
	}
	page.Delete = func(ctx context.Context) error {
		for _, key := range keys {
			if err := s.objectDeleteContext(ctx, objectStorageBucketScope, key); err != nil {
				return err
			}
		}
		return nil
	}
	return page, nil
}

// RunBucketJobs processes at most one page per active bucket. Re-read the job
// after taking the cross-process lock: another runner may have finished it.
func (s *Service) RunBucketJobs(ctx context.Context) (bool, error) {
	if s.objects == nil {
		return false, ErrBucketJobsUnavailable
	}
	jobs, err := s.store.BucketJobs(ctx, BucketJobQuery{ActiveOnly: true})
	if err != nil {
		return false, err
	}
	more := false
	var failures error
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		again, err := s.runBucketPage(ctx, j)
		if errors.Is(err, ErrObjectStorageBucketNotFound) {
			continue
		}
		failures = errors.Join(failures, err)
		more = more || again
	}
	return more, failures
}

func (s *Service) runBucketPage(ctx context.Context, j BucketJob) (bool, error) {
	ledger, durable := s.store.(objectUsageLedger)
	// An interrupted or partially rejected batch has no trusted delta. Recount
	// outside the lock using the existing revision and transfer checks.
	if durable {
		if err := s.rebuildObjectBucketUsage(ctx, ledger, j.BucketID); err != nil {
			return false, err
		}
	}
	release, err := s.lockObjectStorage(ctx, j.BucketID)
	if err != nil {
		return false, err
	}
	defer release()
	jobs, err := s.store.BucketJobs(ctx, BucketJobQuery{BucketID: j.BucketID, ID: j.ID, ActiveOnly: true})
	if err != nil || len(jobs) == 0 {
		return false, err
	}
	j = jobs[0]
	if durable {
		if err := requireObjectUsage(ctx, ledger, j.BucketID, ""); err != nil {
			return false, err
		}
	}
	if j.Failure != "" {
		return false, s.finishBucketJob(ctx, j, "FAILED")
	}
	if j.Status == "ENQUEUED" {
		j.Status = "RUNNING"
		if err := s.store.SaveBucketJob(ctx, j); err != nil {
			return false, err
		}
	}
	page, err := s.prepareBucketDelete(ctx, j)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		j.Failure = "Could not list objects under the requested prefix"
		return false, errors.Join(err, s.finishBucketJob(ctx, j, "FAILED"))
	}
	if page.Count == 0 {
		// A full drain also proves that no stale legacy counters remain.
		if durable && j.PrefixDelete.Prefix == "" {
			if err := ledger.ReconcileObjectUsage(ctx, j.BucketID, 0, 0); err != nil {
				return false, err
			}
		}
		return false, s.finishBucketJob(ctx, j, "COMPLETED")
	}
	finish, err := s.beginObjectUsageChange(ctx, j.BucketID)
	if err != nil {
		return false, err
	}
	if err := page.Delete(ctx); err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		// Keep writes fenced until reconciliation succeeds. Never return raw
		// provider errors to clients because they can include signed URLs.
		j.Failure = "Storage provider failed to delete one or more objects"
		return true, errors.Join(err, s.store.SaveBucketJob(ctx, j))
	}
	if err := finish(-page.Size, -page.Count); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Service) finishBucketJob(ctx context.Context, j BucketJob, status string) error {
	if _, ok := s.store.(objectUsageLedger); !ok {
		size, countNow, err := s.storedObjectUsage(ctx, j.BucketID)
		if err != nil {
			return err
		}
		metrics, err := s.store.ObjectStorageBucketMetrics(j.BucketID)
		if err != nil {
			return err
		}
		if err := s.store.AdjustObjectStorageBucketSize(j.BucketID, size-metrics.Size); err != nil {
			return err
		}
		if err := s.store.SetObjectStorageBucketObjectCount(j.BucketID, countNow); err != nil {
			return err
		}
	}
	j.Status = status
	return s.store.SaveBucketJob(ctx, j)
}

func (s *Service) StartBucketJobs(parent context.Context, onError func(error)) func() {
	if s.objects == nil {
		return func() {}
	}
	ctx, stop := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			more, err := s.RunBucketJobs(ctx)
			if err != nil && ctx.Err() == nil && onError != nil {
				onError(err)
			}
			delay := time.Second
			if more {
				delay = 20 * time.Millisecond
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
		}
	}()
	return func() { stop(); <-done }
}
