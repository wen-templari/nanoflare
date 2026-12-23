package nanoflare

import (
	"context"
	"errors"
	"log"
	"time"
)

type StoredDeploymentObject struct {
	DeploymentObject
	Deployment string
	Uploaded   time.Time
	Size       int64
}

type deploymentInventory interface {
	DeploymentObjectPage(context.Context, string) ([]StoredDeploymentObject, string, error)
}

// Reconcile one inventory page per tick. Never infer ownership from the
// deployment directory: a later configuration revision may still use it.
func (s *Service) ReconcileDeploymentObjects(ctx context.Context, cursor string, before time.Time, dryRun bool) ([]CleanupReport, string, error) {
	inventory, ok := s.objects.(deploymentInventory)
	if !ok {
		return nil, cursor, errors.New("object store cannot list deployment files")
	}
	page, next, err := inventory.DeploymentObjectPage(ctx, cursor)
	if err != nil {
		return nil, cursor, err
	}
	var keys []DeploymentObject
	for _, o := range page {
		if !o.Uploaded.IsZero() && o.Uploaded.Before(before) {
			keys = append(keys, o.DeploymentObject)
		}
	}
	if len(keys) == 0 {
		return nil, next, nil
	}
	release, err := s.lockDeploymentCleanup()
	if err != nil {
		return nil, cursor, err
	}
	defer release()
	if err = s.store.CheckCleanupParticipant(ctx); err != nil {
		return nil, cursor, err
	}
	refs, err := s.store.ReferencedDeploymentObjects(keys)
	if err != nil {
		return nil, cursor, err
	}
	var reports []CleanupReport
	dispatchKeys := s.dispatch.referencedObjects()
	orphaned := keys[:0]
	for _, o := range page {
		if o.Uploaded.IsZero() || !o.Uploaded.Before(before) || refs[o.DeploymentObject] || dispatchKeys[o.DeploymentObject] || s.executions.ReferencesObject(o.Worker, o.Key) {
			continue
		}
		orphaned = append(orphaned, o.DeploymentObject)
		reports = append(reports, CleanupReport{Worker: o.Worker, Deployment: o.Deployment, Key: o.Key, Objects: 1, Bytes: o.Size})
	}
	if !dryRun && len(orphaned) > 0 {
		if err = s.store.QueueDeploymentObjects(orphaned); err != nil {
			return nil, cursor, err
		}
	}
	return reports, next, nil
}

type DeploymentCleanupOptions struct {
	Retention   *DeploymentRetention
	OrphanGrace time.Duration
	DryRun      bool
}

func (s *Service) StartDeploymentCleanup(parent context.Context, options DeploymentCleanupOptions) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		var cursor string
		var nextPolicy, nextScan time.Time
		for ctx.Err() == nil {
			now := time.Now()
			if options.Retention != nil && !now.Before(nextPolicy) {
				reports, err := s.RetainDeployments(ctx, *options.Retention, now, options.DryRun)
				logCleanup("retention", options.DryRun, reports, err)
				nextPolicy = now.Add(time.Hour)
				if !options.DryRun && len(reports) == deletionBatch {
					nextPolicy = now.Add(time.Minute)
				}
			}
			if options.OrphanGrace > 0 && !now.Before(nextScan) {
				reports, next, err := s.ReconcileDeploymentObjects(ctx, cursor, now.Add(-options.OrphanGrace), options.DryRun)
				logCleanup("orphan", options.DryRun, reports, err)
				if err == nil {
					cursor = next
				}
				if err != nil {
					nextScan = now.Add(time.Minute)
				} else if cursor == "" {
					nextScan = now.Add(24 * time.Hour)
				}
			}
			if !options.DryRun {
				if err := s.DrainDeploymentObjects(ctx, time.Now()); err != nil && ctx.Err() == nil {
					log.Printf("deployment cleanup: %v", err)
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		}
	}()
	return func() { cancel(); <-done }
}

func logCleanup(kind string, dryRun bool, reports []CleanupReport, err error) {
	if err != nil {
		log.Printf("deployment %s: %v", kind, err)
	}
	for _, r := range reports {
		if kind == "orphan" {
			log.Printf("deployment orphan dry_run=%t worker=%q key=%q bytes=%d", dryRun, r.Worker, r.Key, r.Bytes)
		} else if dryRun {
			log.Printf("deployment %s dry run worker=%s deployment=%s objects=%d bytes=%d", kind, r.Worker, r.Deployment, r.Objects, r.Bytes)
		} else {
			log.Printf("deployment %s queued worker=%s deployment=%s", kind, r.Worker, r.Deployment)
		}
	}
}
