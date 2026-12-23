package nanoflare

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

var testRetention = DeploymentRetention{Keep: 1, MaxAge: 24 * time.Hour}

func TestRetentionSharedConfigurationAndRollback(t *testing.T) {
	s, store, objects, _, app, base := varsFixture(t)
	next, err := s.UpdateVarsForOrg("org", app.ID, varsInput(base.ID, "change"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(48 * time.Hour)
	preview, err := s.RetainDeployments(t.Context(), testRetention, now, true)
	if err != nil || len(preview) != 1 || preview[0].Deployment != base.ID || preview[0].Objects != 0 || preview[0].Bytes != 0 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if _, err = store.GetDeploymentArtifact(app.ID, base.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.RetainDeployments(t.Context(), testRetention, now, false); err != nil {
		t.Fatal(err)
	}
	if err = s.DrainDeploymentObjects(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if _, err = store.GetDeploymentArtifact(app.ID, base.ID); !errors.Is(err, ErrArtifactNotFound) {
		t.Fatal(err)
	}
	if _, err = s.SetDeploymentTraffic(app.ID, []DeploymentTraffic{{ID: base.ID, TrafficPercent: 100}}); !errors.Is(err, ErrDeploymentUnavailable) {
		t.Fatal(err)
	}
	active, err := store.ActiveDeployments()
	if err != nil || len(active) != 1 || active[0].Deployment.ID != next.ID || len(objects.objects) != 2 {
		t.Fatalf("active=%v objects=%d err=%v", active, len(objects.objects), err)
	}
}

func cleanupFixture(t *testing.T, n int) (*Service, *Store, *memoryObjectStore) {
	t.Helper()
	store := NewStore()
	objects := newMemoryObjectStore()
	s := NewServiceWithObjects(store, &recordingWriter{}, objects)
	if err := store.CreateApp(App{ID: "w", Name: "worker"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("d%d", i)
		d := Deployment{ID: id, AppID: "w", CreatedAt: time.Now().Add(time.Duration(i-n) * 48 * time.Hour), ObjectKey: deploymentBundleObjectPath(id)}
		if _, err := objects.Put("w", d.ObjectKey, "application/json", []byte("[]")); err != nil {
			t.Fatal(err)
		}
		if err := store.StoreDeployment(d); err != nil {
			t.Fatal(err)
		}
	}
	return s, store, objects
}

func TestRetentionProtectsSplitTrafficExecutionRecoveryAndRecent(t *testing.T) {
	s, store, objects := cleanupFixture(t, 8)
	if err := store.SetActiveTraffic("w", []DeploymentTraffic{{"d0", 20}, {"d1", 80}}); err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgePublication("w", 1); err != nil {
		t.Fatal(err)
	}
	snap, err := FreezeExecution(ActiveDeployment{App: App{ID: "w"}, Deployment: store.deployments["w"][2]})
	if err != nil {
		t.Fatal(err)
	}
	s.Executions().Publish(snap)
	lease, err := s.Executions().Admit(snap.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	s.Executions().Retire(snap.ID())
	if err := store.SavePublication(Publication{AppID: "w", Key: "pending", Stage: "rolling_back", DeploymentID: "d3", PreviousTraffic: []DeploymentTraffic{{"d4", 100}}}); err != nil {
		t.Fatal(err)
	}
	store.deployments["w"][7].CreatedAt = time.Now()
	store.deployments["w"][6].CreatedAt = time.Now().Add(-time.Hour)
	for _, dry := range []bool{true, false} {
		reports, err := s.RetainDeployments(t.Context(), testRetention, time.Now(), dry)
		if err != nil || len(reports) != 1 || reports[0].Deployment != "d5" {
			t.Fatalf("reports=%+v err=%v", reports, err)
		}
		if dry && (reports[0].Objects != 1 || reports[0].Bytes != 2 || len(store.deletions) != 0 || len(store.deployments["w"]) != 8) {
			t.Fatalf("dry run %+v", reports)
		}
	}
	if err := s.DrainDeploymentObjects(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 7 {
		t.Fatal(objects.objects)
	}
}

type failingCleanupObjects struct{ *memoryObjectStore }

func (o failingCleanupObjects) Delete(worker, key string) error { return errors.New("storage offline") }

func TestCleanupRetriesAfterServiceRestart(t *testing.T) {
	s, store, objects := cleanupFixture(t, 2)
	s.objects = failingCleanupObjects{objects}
	now := time.Now()
	if _, err := s.RetainDeployments(t.Context(), testRetention, now, false); err != nil {
		t.Fatal(err)
	}
	if err := s.DrainDeploymentObjects(t.Context(), now); err == nil {
		t.Fatal("expected failure")
	}
	jobs, err := store.PendingObjectDeletions(now.Add(time.Minute), 10)
	if err != nil || len(jobs) != 1 || jobs[0].Attempts != 1 || jobs[0].LastError == "" {
		t.Fatalf("jobs=%+v err=%v", jobs, err)
	}
	restarted := NewServiceWithObjects(store, &recordingWriter{}, objects)
	if err := restarted.DrainDeploymentObjects(t.Context(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(store.deletions) != 0 || len(objects.objects) != 1 {
		t.Fatal("retry did not finish")
	}
}

type inventoryObjects struct {
	*memoryObjectStore
	page []StoredDeploymentObject
}

func (o inventoryObjects) DeploymentObjectPage(context.Context, string) ([]StoredDeploymentObject, string, error) {
	return o.page, "next", nil
}

func TestReconcileOrphansAndGrace(t *testing.T) {
	s, store, objects := cleanupFixture(t, 1)
	now := time.Now()
	inventory := inventoryObjects{memoryObjectStore: objects}
	for i, w := range []string{"w", "gone", "recent"} {
		key := deploymentBundleObjectPath("d0")
		if _, err := objects.Put(w, key, "application/json", []byte("[]")); err != nil {
			t.Fatal(err)
		}
		inventory.page = append(inventory.page, StoredDeploymentObject{DeploymentObject{w, key}, "d0", now.Add(time.Duration(i-2) * time.Hour), 2})
	}
	s.objects = inventory
	for _, dry := range []bool{true, false} {
		reports, next, err := s.ReconcileDeploymentObjects(t.Context(), "", now.Add(-time.Minute), dry)
		if err != nil || next != "next" || len(reports) != 1 || reports[0].Worker != "gone" || reports[0].Bytes != 2 {
			t.Fatalf("%+v %s %v", reports, next, err)
		}
		if dry && len(store.deletions) != 0 {
			t.Fatal("dry run queued deletes")
		}
	}
	if err := s.DrainDeploymentObjects(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 2 {
		t.Fatal(objects.objects)
	}
}

func TestRejectNonemptyBucket(t *testing.T) {
	s, store, objects := cleanupFixture(t, 0)
	if err := store.CreateObjectStorageBucket(ObjectStorageBucket{ID: "b"}); err != nil {
		t.Fatal(err)
	}
	key := objectStorageBucketPath("b", "empty")
	if _, err := objects.Put(objectStorageBucketScope, key, "text/plain", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObjectStorageBucket("b"); !errors.Is(err, ErrBucketNotEmpty) {
		t.Fatal(err)
	}
	if _, err := store.GetObjectStorageBucket("b"); err != nil {
		t.Fatal(err)
	}
	if err := objects.Delete(objectStorageBucketScope, key); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteObjectStorageBucket("b"); err != nil {
		t.Fatal(err)
	}
}

// Hold the rollback immediately before its traffic update, while it owns
// the publication guard. The collector must read the new traffic afterwards.
type pausedRollbackStore struct {
	*Store
	started, proceed, collecting chan struct{}
}

func (p *pausedRollbackStore) SetActiveTraffic(app string, traffic []DeploymentTraffic) error {
	close(p.started)
	<-p.proceed
	return p.Store.SetActiveTraffic(app, traffic)
}

func (p *pausedRollbackStore) LockDeploymentUpdates() (func(), error) {
	select {
	case <-p.started:
		close(p.collecting)
	default:
	}
	return p.Store.LockDeploymentUpdates()
}

func TestRetentionSerializesWithRollback(t *testing.T) {
	s, store, objects := cleanupFixture(t, 2)
	paused := &pausedRollbackStore{store, make(chan struct{}), make(chan struct{}), make(chan struct{})}
	s.store = paused
	publisher := NewServiceWithObjects(paused, &recordingWriter{}, objects)
	rollback := make(chan error, 1)
	go func() {
		_, err := publisher.SetDeploymentTraffic("w", []DeploymentTraffic{{ID: "d0", TrafficPercent: 100}})
		rollback <- err
	}()
	select {
	case <-paused.started:
	case err := <-rollback:
		t.Fatalf("rollback exited early: %v", err)
	}
	collected := make(chan error, 1)
	go func() {
		reports, err := s.RetainDeployments(t.Context(), testRetention, time.Now(), false)
		if len(reports) > 0 {
			err = fmt.Errorf("unexpected removal: %+v", reports)
		}
		collected <- err
	}()
	<-paused.collecting
	close(paused.proceed)
	if err := <-rollback; err != nil {
		t.Fatal(err)
	}
	if err := <-collected; err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 2 || len(store.deletions) != 0 {
		t.Fatal("rollback lost its files")
	}
}

func TestCleanupResumesBoundedBatches(t *testing.T) {
	s, store, objects := cleanupFixture(t, deletionBatch+2)
	for _, want := range []int{deletionBatch, 1, 0} {
		reports, err := s.RetainDeployments(t.Context(), testRetention, time.Now(), false)
		if err != nil || len(reports) != want {
			t.Fatalf("removed %d want %d: %v", len(reports), want, err)
		}
	}
	if err := s.DrainDeploymentObjects(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(store.deletions) != 1 || len(objects.objects) != 2 {
		t.Fatal("expected one pending object")
	}
	if err := s.DrainDeploymentObjects(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(store.deletions) != 0 || len(objects.objects) != 1 {
		t.Fatal("expected only latest deployment")
	}
}

type ambiguousUpload struct{ *memoryObjectStore }

func (o ambiguousUpload) Put(worker, key, contentType string, data []byte) (ObjectInfo, error) {
	info, err := o.memoryObjectStore.Put(worker, key, contentType, data)
	if err == nil && contentType != "application/json" {
		return ObjectInfo{}, errors.New("provider reply lost")
	}
	return info, err
}

func TestCleanupJournalsPartiallyWrittenUpload(t *testing.T) {
	s, store, objects := cleanupFixture(t, 0)
	s.objects = ambiguousUpload{objects}
	_, err := s.Deploy("w", DeployInput{
		Files:             []WorkerFile{{Path: "worker.js", Content: "export default {}"}},
		CompatibilityDate: "2025-12-10",
		Assets:            []AssetFile{{Path: "index.html", ContentType: "text/html", Data: []byte("page")}},
	})
	if err == nil || len(objects.objects) != 2 || len(store.deletions) != 2 {
		t.Fatalf("failed upload: %v, objects=%d jobs=%d", err, len(objects.objects), len(store.deletions))
	}
	if err := s.DrainDeploymentObjects(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 0 || len(store.deletions) != 0 {
		t.Fatal("upload cleanup did not finish")
	}
}

func TestRetentionProtectsManagementAndUnpublishedTraffic(t *testing.T) {
	s, store, _ := cleanupFixture(t, 3)
	d := store.deployments["w"][0]
	if err := store.PutDeploymentArtifact(DeploymentArtifact{Deployment: d, ObjectKey: d.ObjectKey}); err != nil {
		t.Fatal(err)
	}
	if err := store.CommitScriptManagementState(ScriptManagementState{WorkerID: "w", DeploymentID: d.ID, Revision: 1}, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.SetActive("w", "d2"); err != nil {
		t.Fatal(err)
	}
	reports, err := s.RetainDeployments(t.Context(), testRetention, time.Now(), false)
	if err != nil || len(reports) != 0 {
		t.Fatalf("unacknowledged publication: %+v %v", reports, err)
	}
	if err := store.AcknowledgePublication("w", 1); err != nil {
		t.Fatal(err)
	}
	reports, err = s.RetainDeployments(t.Context(), testRetention, time.Now(), false)
	if err != nil || len(reports) != 1 || reports[0].Deployment != "d1" {
		t.Fatalf("management snapshot: %+v %v", reports, err)
	}
}

func TestDispatchProtectsSharedObjectsUntilLeaseEnds(t *testing.T) {
	s, store, objects := cleanupFixture(t, 2)
	// Both revisions share keys with already removed records. The queue and
	// orphan scanner must protect the files even without a deployment row.
	target := store.deployments["w"][0]
	outbound := store.deployments["w"][1]
	for _, d := range []Deployment{target, outbound} {
		if err := store.DeleteDeployment(d.ID); err != nil {
			t.Fatal(err)
		}
	}
	target.ID = "derived-target"
	outbound.ID = "derived-outbound"
	active := func(d Deployment) ActiveDeployment { return ActiveDeployment{App: App{ID: "w"}, Deployment: d} }
	s.dispatch.leases = map[string]*dispatchLease{"parent": {
		Target: active(target), Outbound: &dispatchOutboundSnapshot{active: active(outbound)},
		Expires: time.Now().Add(time.Minute), Finished: true,
	}}
	now := time.Now()
	inventory := inventoryObjects{memoryObjectStore: objects}
	for _, d := range []Deployment{target, outbound} {
		inventory.page = append(inventory.page, StoredDeploymentObject{DeploymentObject: DeploymentObject{"w", d.ObjectKey}, Uploaded: now.Add(-time.Hour)})
	}
	s.objects = inventory
	if reports, _, err := s.ReconcileDeploymentObjects(t.Context(), "", now, true); err != nil || len(reports) != 0 {
		t.Fatalf("leased keys considered orphans: %+v, %v", reports, err)
	}
	if err := s.DrainDeploymentObjects(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 2 || len(store.deletions) != 2 {
		t.Fatal("leased objects lost or forgotten")
	}
	s.dispatch.leases["parent"].Expires = now.Add(-time.Second)
	if err := s.DrainDeploymentObjects(t.Context(), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 0 || len(store.deletions) != 0 {
		t.Fatal("expired dispatch still pins objects")
	}
}

// Simulate the loss of the database session holding the advisory lock.
// The daemon must still serialize cleanup with its own in-flight uploads.
type lostPublicationLock struct{ *Store }

func (*lostPublicationLock) LockDeploymentUpdates() (func(), error) { return func() {}, nil }

type pausedBundleUpload struct {
	*memoryObjectStore
	written, resume chan struct{}
}

func (o pausedBundleUpload) Put(worker, key, contentType string, data []byte) (ObjectInfo, error) {
	info, err := o.memoryObjectStore.Put(worker, key, contentType, data)
	close(o.written)
	<-o.resume
	return info, err
}

func TestCleanupWaitsForPublicationAfterDatabaseLockLoss(t *testing.T) {
	_, store, objects := cleanupFixture(t, 0)
	upload := pausedBundleUpload{objects, make(chan struct{}), make(chan struct{})}
	s := NewServiceWithObjects(&lostPublicationLock{store}, &recordingWriter{}, upload)
	published := make(chan error, 1)
	go func() {
		_, err := s.Deploy("w", DeployInput{Files: []WorkerFile{{Path: "worker.js", Content: "export default {}"}}, CompatibilityDate: "2025-12-10"})
		published <- err
	}()
	select {
	case <-upload.written:
	case err := <-published:
		t.Fatalf("upload failed before PUT: %v", err)
	}
	drained := make(chan error, 1)
	go func() { drained <- s.DrainDeploymentObjects(t.Context(), time.Now()) }()
	select {
	case err := <-drained:
		close(upload.resume)
		<-published
		t.Fatalf("cleanup raced with uncommitted upload: %v", err)
	case <-time.After(50 * time.Millisecond):
		close(upload.resume)
	}
	if err := <-published; err != nil {
		t.Fatal(err)
	}
	if err := <-drained; err != nil {
		t.Fatal(err)
	}
	if len(objects.objects) != 1 || len(store.deletions) != 0 {
		t.Fatal("published bundle was removed or queued")
	}
}
