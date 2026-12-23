package nanoflare

import (
	"context"
	"errors"
	"sort"
	"time"
)

type DeploymentRetention struct {
	Keep   int
	MaxAge time.Duration
}

type CleanupReport struct {
	Worker     string
	Deployment string
	Key        string
	Objects    int
	Bytes      int64
}

var ErrDeploymentUnavailable = errors.New("deployment not found or no longer retained; select a retained deployment")
var ErrBucketNotEmpty = errors.New("object storage bucket is not empty")

// RetentionRecord omits code, secrets and configuration. Object keys are
// needed only when estimating reclaimable bytes for a dry run.
type RetentionRecord struct {
	AppID, ID string
	CreatedAt time.Time
	Protected bool
	Keys      []DeploymentObject
}

func (s *Store) CheckCleanupParticipant(ctx context.Context) error { return ctx.Err() }

func (s *Store) RetentionRecords(ctx context.Context, includeKeys bool) ([]RetentionRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var records []RetentionRecord
	for worker, deps := range s.deployments {
		state := s.workerPublications[worker]
		for _, d := range deps {
			r := RetentionRecord{AppID: worker, ID: d.ID, CreatedAt: d.CreatedAt,
				Protected: s.active[worker][d.ID] > 0 || s.management[worker].DeploymentID == d.ID || state.Generation != state.PublishedGeneration}
			if includeKeys {
				r.Keys = DeploymentObjects(d)
			}
			records = append(records, r)
		}
	}
	return records, ctx.Err()
}

func (s *Store) PendingPublications(ctx context.Context) ([]Publication, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pending []Publication
	for _, p := range s.publications {
		switch p.Stage {
		case "route_published", "superseded", "failed":
			continue
		}
		pending = append(pending, p)
	}
	return pending, ctx.Err()
}

// A completed publication is history, not a permanent pin. Interrupted
// publications and configuration changes can still restore their old traffic.
func (s *Service) pinnedDeployments(ctx context.Context) (map[string]bool, error) {
	pinned := map[string]bool{}
	pubs, err := s.store.PendingPublications(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range pubs {
		pinned[p.DeploymentID] = true
		for _, t := range p.PreviousTraffic {
			pinned[t.ID] = true
		}
		for _, t := range p.TargetTraffic {
			pinned[t.ID] = true
		}
	}
	ops, err := s.store.PendingVarsUpdates()
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		pinned[op.Result.ID] = true
		pinned[op.Result.BaseDeploymentID] = true
	}
	return pinned, nil
}

// Plan and retire a bounded batch under the same guard as traffic changes.
// A preview covers the entire policy and does its potentially slow HEADs after
// releasing the guard. Shared objects are counted once, at their last owner.
func (s *Service) RetainDeployments(ctx context.Context, policy DeploymentRetention, now time.Time, dryRun bool) ([]CleanupReport, error) {
	if policy.Keep < 1 || policy.MaxAge <= 0 {
		return nil, errors.New("deployment retention requires a positive count and age")
	}
	release, err := s.lockDeploymentCleanup()
	if err != nil {
		return nil, err
	}
	reports, keys, err := s.retentionLocked(ctx, policy, now, dryRun)
	release()
	if err != nil || !dryRun {
		return reports, err
	}
	for k, i := range keys {
		if s.objects == nil {
			return nil, errors.New("deployment object storage unavailable")
		}
		info, err := s.objectHeadContext(ctx, k.Worker, k.Key)
		if errors.Is(err, ErrObjectNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		reports[i].Objects++
		reports[i].Bytes += info.Size
	}
	return reports, nil
}

func (s *Service) retentionLocked(ctx context.Context, policy DeploymentRetention, now time.Time, dryRun bool) ([]CleanupReport, map[DeploymentObject]int, error) {
	if err := s.store.CheckCleanupParticipant(ctx); err != nil {
		return nil, nil, err
	}
	records, err := s.store.RetentionRecords(ctx, dryRun)
	if err != nil {
		return nil, nil, err
	}
	pinned, err := s.pinnedDeployments(ctx)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(records, func(i, j int) bool {
		a, b := records[i], records[j]
		if a.CreatedAt.Equal(b.CreatedAt) {
			return a.ID > b.ID
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
	counts := map[string]int{}
	retained := map[DeploymentObject]bool{}
	var reports []CleanupReport
	keys := map[DeploymentObject]int{}
	cutoff := now.Add(-policy.MaxAge)
	for _, r := range records {
		if err := ctx.Err(); err != nil {
			return reports, nil, err
		}
		counts[r.AppID]++
		eligible := counts[r.AppID] > policy.Keep && r.CreatedAt.Before(cutoff) && !r.Protected && !pinned[r.ID]
		if eligible {
			var err error
			eligible, err = s.retireIfUnused(r, dryRun)
			if err != nil {
				return reports, nil, err
			}
		}
		if !eligible {
			for _, key := range r.Keys {
				retained[key] = true
			}
			continue
		}
		reports = append(reports, CleanupReport{Worker: r.AppID, Deployment: r.ID})
		for _, key := range r.Keys {
			keys[key] = len(reports) - 1
		}
		if !dryRun && len(reports) >= deletionBatch {
			break
		}
	}
	dispatchKeys := s.dispatch.referencedObjects()
	for k := range keys {
		if retained[k] || dispatchKeys[k] || s.executions.ReferencesObject(k.Worker, k.Key) {
			delete(keys, k)
		}
	}
	return reports, keys, nil
}

// Serialize the final lease check and retirement with runner registration.
// A late registration can no longer load the retired artifact.
func (s *Service) retireIfUnused(r RetentionRecord, dryRun bool) (bool, error) {
	s.executionRegistration.Lock()
	defer s.executionRegistration.Unlock()
	if s.executions.ReferencesDeployment(r.AppID, r.ID) || s.dispatch.referencesDeployment(r.AppID, r.ID) {
		return false, nil
	}
	if dryRun {
		return true, nil
	}
	return true, s.store.DeleteDeployment(r.ID)
}
