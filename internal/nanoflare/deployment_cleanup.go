package nanoflare

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"time"
)

type DeploymentObject struct {
	Worker string
	Key    string
}

type ObjectDeletion struct {
	DeploymentObject
	RetryAt   time.Time
	Attempts  int
	LastError string
}

const deletionBatch = 32

type DeploymentCleanupRepository interface {
	CheckCleanupParticipant(context.Context) error
	RetentionRecords(context.Context, bool) ([]RetentionRecord, error)
	PendingPublications(context.Context) ([]Publication, error)
	QueueDeploymentObjects([]DeploymentObject) error
	ReferencedDeploymentObjects([]DeploymentObject) (map[DeploymentObject]bool, error)
	PendingObjectDeletions(time.Time, int) ([]ObjectDeletion, error)
	FinishObjectDeletion(ObjectDeletion) error
}

func DeploymentObjects(d Deployment) []DeploymentObject {
	keys := make([]DeploymentObject, 0, len(d.Assets)+1)
	if d.ObjectKey != "" {
		keys = append(keys, DeploymentObject{d.AppID, d.ObjectKey})
	}
	for _, a := range d.Assets {
		if a.ObjectKey != "" {
			keys = append(keys, DeploymentObject{d.AppID, a.ObjectKey})
		}
	}
	return keys
}

func (s *Store) queueObjectsLocked(keys []DeploymentObject) {
	for _, k := range keys {
		if _, ok := s.deletions[k]; !ok {
			s.deletions[k] = ObjectDeletion{DeploymentObject: k}
		}
	}
}

func (s *Store) QueueDeploymentObjects(keys []DeploymentObject) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queueObjectsLocked(keys)
	return nil
}

func (s *Store) PendingObjectDeletions(now time.Time, limit int) ([]ObjectDeletion, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var jobs []ObjectDeletion
	for _, j := range s.deletions {
		if !j.RetryAt.After(now) {
			jobs = append(jobs, j)
		}
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].RetryAt.Before(jobs[j].RetryAt) })
	return jobs[:min(len(jobs), limit)], nil
}

func (s *Store) FinishObjectDeletion(j ObjectDeletion) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j.RetryAt.IsZero() {
		delete(s.deletions, j.DeploymentObject)
	} else {
		s.deletions[j.DeploymentObject] = j
	}
	return nil
}

// The publisher allocates fresh immutable keys. Once their last reference is
// removed under the guard, no subsequent rollback can reintroduce those keys.
// Never hold the publication guard across provider I/O.
func (s *Service) deletionBatchLocked(ctx context.Context, now time.Time) ([]ObjectDeletion, error) {
	jobs, err := s.store.PendingObjectDeletions(now, deletionBatch)
	if err != nil || len(jobs) == 0 {
		return nil, err
	}
	if err := s.store.CheckCleanupParticipant(ctx); err != nil {
		return nil, err
	}
	keys := make([]DeploymentObject, len(jobs))
	for i, j := range jobs {
		keys[i] = j.DeploymentObject
	}
	referenced, err := s.store.ReferencedDeploymentObjects(keys)
	if err != nil {
		return nil, err
	}
	dispatchKeys := s.dispatch.referencedObjects()
	ready := jobs[:0]
	for _, j := range jobs {
		j.RetryAt = time.Time{}
		// A surviving owner will enqueue the key again when removed.
		if !referenced[j.DeploymentObject] {
			if !dispatchKeys[j.DeploymentObject] && !s.executions.ReferencesObject(j.Worker, j.Key) {
				ready = append(ready, j)
				continue
			}
			j.RetryAt = now.Add(time.Minute)
		}
		if err := s.store.FinishObjectDeletion(j); err != nil {
			return nil, err
		}
	}
	return ready, nil
}

func (s *Service) DrainDeploymentObjects(ctx context.Context, now time.Time) error {
	if s.objects == nil {
		return nil
	}
	release, err := s.lockDeploymentCleanup()
	if err != nil {
		return err
	}
	s.executionRegistration.Lock()
	jobs, err := s.deletionBatchLocked(ctx, now)
	s.executionRegistration.Unlock()
	release()
	if err != nil {
		return err
	}
	var failures []error
	for _, j := range jobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.objectDeleteContext(ctx, j.Worker, j.Key); err != nil && !errors.Is(err, ErrObjectNotFound) {
			j.Attempts++
			j.LastError = err.Error()
			j.RetryAt = now.Add(time.Minute << min(j.Attempts-1, 6))
			failures = append(failures, fmt.Errorf("delete %s/%s (attempt %d): %w", j.Worker, j.Key, j.Attempts, err))
		}
		if err := s.store.FinishObjectDeletion(j); err != nil {
			return errors.Join(append(failures, err)...)
		}
	}
	return errors.Join(failures...)
}

// The in-memory repository has no persistent retry worker in embedded uses.
func (s *Service) flushLocalDeletions() {
	if _, ok := s.store.(*Store); ok {
		if err := s.DrainDeploymentObjects(context.Background(), time.Now()); err != nil {
			log.Printf("deployment cleanup: %v", err)
		}
	}
}

func (s *Store) ReferencedDeploymentObjects(keys []DeploymentObject) (map[DeploymentObject]bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	found := map[DeploymentObject]bool{}
	seen := map[string]bool{}
	for _, k := range keys {
		if seen[k.Worker] {
			continue
		}
		seen[k.Worker] = true
		for _, d := range s.deployments[k.Worker] {
			for _, key := range DeploymentObjects(d) {
				found[key] = true
			}
		}
		if state, ok := s.management[k.Worker]; ok {
			for _, key := range DeploymentObjects(s.artifacts[state.DeploymentID].Deployment) {
				found[key] = true
			}
		}
	}
	return found, nil
}

// Dynamic dispatch does not register runner executions. A parent lease also
// freezes the outbound revision before the child is started. Keep both through
// the retry grace period. Admission takes executionRegistration for reading
// from selection through insertion, so retirement cannot miss a new lease.
func (d *dispatchRuntime) referencesDeployment(worker, id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	for _, root := range d.roots {
		if now.Before(root.Expires) && root.AppID == worker && root.DeploymentID == id {
			return true
		}
	}
	for _, lease := range d.leases {
		if !now.Before(lease.Expires) {
			continue
		}
		if lease.Caller.AppID == worker && lease.Caller.DeploymentID == id {
			return true
		}
		if lease.Target.App.ID == worker && lease.Target.Deployment.ID == id {
			return true
		}
		if out := lease.Outbound; out != nil && out.active.App.ID == worker && out.active.Deployment.ID == id {
			return true
		}
	}
	return false
}

func (d *dispatchRuntime) referencedObjects() map[DeploymentObject]bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	keys := map[DeploymentObject]bool{}
	add := func(objects []DeploymentObject) {
		for _, k := range objects {
			keys[k] = true
		}
	}
	for _, root := range d.roots {
		if now.Before(root.Expires) {
			add(root.Objects)
		}
	}
	for _, lease := range d.leases {
		if !now.Before(lease.Expires) {
			continue
		}
		add(lease.CallerObjects)
		add(DeploymentObjects(lease.Target.Deployment))
		if lease.Outbound != nil {
			add(DeploymentObjects(lease.Outbound.active.Deployment))
		}
	}
	return keys
}

// Match publication's lock order. A PostgreSQL advisory lock can disappear
// during an upload if its connection drops. The local lock still protects the
// interval between journaling object keys and committing their deployment.
func (s *Service) lockDeploymentCleanup() (func(), error) {
	s.configMu.Lock()
	release, err := s.store.LockDeploymentUpdates()
	if err != nil {
		s.configMu.Unlock()
		return nil, err
	}
	return func() { release(); s.configMu.Unlock() }, nil
}
