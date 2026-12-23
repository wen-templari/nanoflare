package database

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/objects"
	"github.com/lib/pq"
)

func TestPostgresCleanupQueueAndParticipants(t *testing.T) {
	p := openStorageTestPostgres(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(p.RegisterCleanupParticipant(t.Context()))
	must(p.CheckCleanupParticipant(t.Context()))
	var schema string
	must(p.db.QueryRow("SELECT current_schema()").Scan(&schema))
	dsn, err := pq.ParseURL(os.Getenv("NANOFLARE_TEST_POSTGRES_URL"))
	must(err)
	other, err := Open(t.Context(), dsn+" search_path="+schema)
	must(err)
	t.Cleanup(func() { other.Close() })
	must(other.RegisterCleanupParticipant(t.Context()))
	if p.CheckCleanupParticipant(t.Context()) == nil {
		t.Fatal("collected with two execution registries")
	}
	// Drop every idle connection of the first daemon, including the one
	// used for registration. Its running execution still needs protection.
	first := nanoflare.NewService(p, managementDiscardWriter{})
	snapshot, err := nanoflare.FreezeExecution(nanoflare.ActiveDeployment{App: nanoflare.App{ID: "worker"}, Deployment: storageTestDeployment("running")})
	must(err)
	first.Executions().Publish(snapshot)
	lease, err := first.Executions().Admit(snapshot.ID())
	must(err)
	first.Executions().Retire(snapshot.ID())
	p.db.SetMaxIdleConns(0)
	if n := p.db.Stats().OpenConnections; n != 0 {
		t.Fatalf("%d sessions are still open", n)
	}
	p.db.SetMaxIdleConns(25)
	must(p.db.Ping())
	if other.CheckCleanupParticipant(t.Context()) == nil {
		t.Fatal("connection loss allowed collection with a running peer")
	}
	lease.Release()
	must(other.Close())
	must(p.CheckCleanupParticipant(t.Context()))
	must(p.CreateApp(nanoflare.App{ID: "worker", Name: "worker", Hostname: "worker.example.com", CreatedAt: time.Now()}))
	d := storageTestDeployment("old")
	d.ObjectKey = "deployments/old/bundle.json"
	d.Assets = []nanoflare.AssetFile{{ObjectKey: "deployments/old/assets/a"}}
	keys := nanoflare.DeploymentObjects(d)
	must(p.QueueDeploymentObjects(keys))
	must(p.StoreDeployment(d))
	now := time.Now().Add(time.Hour)
	jobs, err := p.PendingObjectDeletions(now, 10)
	must(err)
	if len(jobs) != 0 {
		t.Fatal(jobs)
	}
	refs, err := p.ReferencedDeploymentObjects(keys)
	must(err)
	if !refs[keys[0]] || !refs[keys[1]] {
		t.Fatal(refs)
	}
	must(p.DeleteApp(d.AppID))
	jobs, err = p.PendingObjectDeletions(now, 10)
	must(err)
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	jobs[0].RetryAt = now.Add(time.Minute)
	jobs[0].Attempts = 1
	jobs[0].LastError = "failed"
	must(p.FinishObjectDeletion(jobs[0]))
	jobs[1].RetryAt = time.Time{}
	must(p.FinishObjectDeletion(jobs[1]))
	jobs, err = p.PendingObjectDeletions(now.Add(time.Hour), 10)
	must(err)
	if len(jobs) != 1 || jobs[0].LastError != "failed" || jobs[0].Attempts != 1 {
		t.Fatal(jobs)
	}
}

func TestPostgresMinIORetention(t *testing.T) {
	endpoint := os.Getenv("NANOFLARE_TEST_MINIO_ENDPOINT")
	if endpoint == "" {
		t.Skip("MinIO not configured")
	}
	p := openStorageTestPostgres(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(p.RegisterCleanupParticipant(t.Context()))
	storage, err := objects.Open(t.Context(), objects.S3Config{Endpoint: endpoint, Bucket: os.Getenv("NANOFLARE_TEST_MINIO_BUCKET"), AccessKey: os.Getenv("NANOFLARE_TEST_MINIO_ACCESS_KEY"), SecretKey: os.Getenv("NANOFLARE_TEST_MINIO_SECRET_KEY")})
	must(err)
	s := nanoflare.NewServiceWithObjects(p, managementDiscardWriter{}, storage)
	app, err := s.CreateApp(nanoflare.CreateAppInput{Name: "retention", Hostname: "retention.example.com"})
	must(err)
	for _, value := range []string{"first", "second"} {
		d, err := s.Deploy(app.ID, nanoflare.DeployInput{Files: []nanoflare.WorkerFile{{Path: "worker.js", Content: "export default {}"}}, CompatibilityDate: "2025-12-10", Assets: []nanoflare.AssetFile{{Path: "index.html", Data: []byte(value)}}})
		must(err)
		for _, k := range nanoflare.DeploymentObjects(d) {
			defer storage.Delete(k.Worker, k.Key)
		}
	}
	policy := nanoflare.DeploymentRetention{Keep: 1, MaxAge: time.Hour}
	now := time.Now().Add(24 * time.Hour)
	preview, err := s.RetainDeployments(t.Context(), policy, now, true)
	must(err)
	if len(preview) != 1 || preview[0].Objects != 2 || preview[0].Bytes <= 5 {
		t.Fatal(preview)
	}
	_, err = s.RetainDeployments(t.Context(), policy, now, false)
	must(err)
	must(s.DrainDeploymentObjects(t.Context(), now))
	_, err = storage.Head(app.ID, "deployments/"+preview[0].Deployment+"/bundle.json")
	if !errors.Is(err, nanoflare.ErrObjectNotFound) {
		t.Fatal(err)
	}
	active, err := s.ActiveDeployments()
	must(err)
	if len(active) != 1 || active[0].Deployment.ID == preview[0].Deployment {
		t.Fatal(active)
	}
	page, _, err := storage.DeploymentObjectPage(t.Context(), "")
	must(err)
	count := 0
	for _, o := range page {
		if o.Worker == app.ID {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("got %d remaining keys", count)
	}
}
