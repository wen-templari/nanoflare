package api

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/nanoflare"
)

func TestOrdinaryAssetUploadScopeAndPublication(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var repo nanoflare.Repository = nanoflare.NewStore()
			if backend == "postgres" {
				repo = runtimePostgres(t)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			org := "ordinary-assets"
			must(repo.CreateOrganization(nanoflare.Organization{ID: org, Name: org}))
			service := nanoflare.NewServiceWithObjects(repo, discardWriter{}, newAPIObjectStore())
			service.SetPlatformDispatchEnabled(true)
			codec, err := nanoflare.NewSecretCodec("0123456789abcdef0123456789abcdef")
			must(err)
			service.SetSecretCodec(codec)
			ns, err := service.CreateDispatchNamespace(org, nanoflare.CreateDispatchNamespaceInput{Name: "fixture"})
			must(err)
			const script = "asset-worker"
			body := []byte("ordinary asset")
			digest := sha256.Sum256(body)
			hash := hex.EncodeToString(digest[:16])
			session, err := service.CreateAssetUploadForOrg(org, "", script, "", map[string]nanoflare.AssetUploadEntry{"/asset.txt": {Hash: hash, Size: int64(len(body))}})
			must(err)
			if _, err := service.OrdinaryScriptForOrg(org, script); !errors.Is(err, nanoflare.ErrAppNotFound) {
				t.Fatal("staging created an ordinary Worker")
			}
			if _, err := service.UploadAssetFiles("foreign", session.JWT, map[string]nanoflare.AssetUploadBlob{hash: {Data: body}}); !errors.Is(err, nanoflare.ErrAssetUploadUnavailable) {
				t.Fatal("ordinary asset staging crossed organizations")
			}
			complete, err := service.UploadAssetFiles(org, session.JWT, map[string]nanoflare.AssetUploadBlob{hash: {Data: body, ContentType: "text/plain"}})
			must(err)
			if _, err := service.CompletedAssetsForOrg(org, ns.ID, script, "", complete.JWT); !errors.Is(err, nanoflare.ErrAssetUploadUnavailable) {
				t.Fatal("ordinary completion was accepted by a dispatch namespace")
			}
			if _, err := service.CompletedAssetsForOrg(org, "", "wrong-worker", "", complete.JWT); !errors.Is(err, nanoflare.ErrAssetUploadUnavailable) {
				t.Fatal("ordinary completion crossed script names")
			}
			app, err := service.EnsureOrdinaryScriptForOrg(org, script, "fixture")
			must(err)
			assets, err := service.CompletedAssetsForOrg(org, "", script, "", complete.JWT)
			must(err)
			for i := range assets {
				assets[i].Path = strings.TrimPrefix(assets[i].Path, "/")
			}
			_, err = service.ManagedDeployForOrg(org, app.ID, nanoflare.ManagedDeployInput{
				AssetUploadToken: complete.JWT,
				Deployment: nanoflare.DeployInput{
					IdempotencyKey: "ordinary-asset", Format: "modules", Entrypoint: "worker.js", CompatibilityDate: "2025-12-10",
					Files: []nanoflare.WorkerFile{{Path: "worker.js", Content: `export default {}`}}, Assets: assets,
				},
			})
			must(err)
			if count, err := repo.CountAssetUploadSessions(org, time.Now()); err != nil || count != 0 {
				t.Fatalf("asset publication did not release the quota slot: %d %v", count, err)
			}
			must(service.DeleteAppForOrg(org, app.ID))
			recreated, err := service.EnsureOrdinaryScriptForOrg(org, script, "fixture")
			must(err)
			if recreated.ID == app.ID {
				t.Fatal("fixture reused ordinary Worker identity")
			}
			if _, err := service.CompletedAssetsForOrg(org, "", script, "", complete.JWT); !errors.Is(err, nanoflare.ErrAssetUploadUnavailable) {
				t.Fatal("a recreated Worker accepted a completion bound to its predecessor")
			}
		})
	}
}

func TestAssetUploadPersistentScopeIntegrityAndRetry(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var repo nanoflare.Repository = nanoflare.NewStore()
			if backend == "postgres" {
				repo = runtimePostgres(t)
			}
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(repo.CreateOrganization(nanoflare.Organization{ID: "asset-org", Name: "asset-org", UsageLevel: nanoflare.UsageLevelPaid}))
			service, codec := managedService(t, repo, discardWriter{})
			ns, err := service.CreateDispatchNamespace("asset-org", nanoflare.CreateDispatchNamespaceInput{Name: "assets", CustomerMode: "platform"})
			must(err)
			body := []byte("<p>asset</p>")
			digest := sha256.Sum256(body)
			hash := hex.EncodeToString(digest[:16])
			manifest := map[string]nanoflare.AssetUploadEntry{"/index.html": {Hash: hash, Size: int64(len(body))}, "/copy.html": {Hash: hash, Size: int64(len(body))}}
			created, err := service.CreateAssetUploadForOrg("asset-org", ns.ID, "alpha", "alice", manifest)
			must(err)
			if len(created.Buckets) != 1 || len(created.Buckets[0]) != 1 || created.Buckets[0][0] != hash {
				t.Fatal("duplicate hashes were not grouped")
			}
			if _, err = service.CompletedAssetsForOrg("asset-org", ns.ID, "alpha", "alice", created.JWT); err == nil {
				t.Fatal("upload credential accepted for completion")
			}
			files := map[string]nanoflare.AssetUploadBlob{hash: {Data: body, ContentType: "text/html"}}
			if _, err = service.UploadAssetFiles("other-org", created.JWT, files); err == nil {
				t.Fatal("upload crossed account")
			}
			if _, err = service.UploadAssetFiles("asset-org", created.JWT+"x", files); err == nil {
				t.Fatal("forged token accepted")
			}
			if _, err = service.UploadAssetFiles("asset-org", created.JWT, map[string]nanoflare.AssetUploadBlob{hash: {Data: []byte("wrong")}}); err == nil {
				t.Fatal("bad content accepted")
			}
			completed, err := service.UploadAssetFiles("asset-org", created.JWT, files)
			must(err)
			if len(completed.Buckets) != 0 || completed.JWT == created.JWT {
				t.Fatal("completion credential not distinct")
			}
			// A new Service has no session/token process memory.
			restarted := nanoflare.NewService(repo, discardWriter{})
			restarted.SetSecretCodec(codec)
			replayed, err := restarted.UploadAssetFiles("asset-org", created.JWT, files)
			must(err)
			if replayed.JWT != completed.JWT {
				t.Fatal("upload retry changed completion")
			}
			if _, err = restarted.UploadAssetFiles("asset-org", completed.JWT, files); err == nil {
				t.Fatal("completion token authorized upload")
			}
			for _, target := range []struct{ org, namespace, script, customer string }{{"other-org", ns.ID, "alpha", "alice"}, {"asset-org", ns.ID, "beta", "alice"}, {"asset-org", ns.ID, "alpha", "bob"}, {"asset-org", "foreign", "alpha", "alice"}} {
				if _, err = restarted.CompletedAssetsForOrg(target.org, target.namespace, target.script, target.customer, completed.JWT); err == nil {
					t.Fatal("completion crossed scope")
				}
			}
			assets, err := restarted.CompletedAssetsForOrg("asset-org", ns.ID, "alpha", "alice", completed.JWT)
			must(err)
			if len(assets) != 2 || string(assets[0].Data) != string(body) || assets[0].ContentType != "text/html" {
				t.Fatal("completed content mismatch")
			}
			assets[0].Data[0] = 'x'
			again, err := restarted.CompletedAssetsForOrg("asset-org", ns.ID, "alpha", "alice", completed.JWT)
			must(err)
			if string(again[0].Data) != string(body) {
				t.Fatal("caller mutated persisted content")
			}
			// Recover the public session identifier to inject storage corruption,
			// then verify the full internal digest is checked on attachment.
			payload, err := base64.RawURLEncoding.DecodeString(strings.Split(completed.JWT, ".")[1])
			must(err)
			var claims struct {
				ID string `json:"sid"`
			}
			must(json.Unmarshal(payload, &claims))
			session, err := repo.GetAssetUploadSession(claims.ID)
			must(err)
			blob := session.Blobs[hash]
			blob.Data = []byte("corrupted")
			session.Blobs[hash] = blob
			expected := session.Revision
			session.Revision++
			must(repo.SaveAssetUploadSession(session, expected))
			if _, err = restarted.CompletedAssetsForOrg("asset-org", ns.ID, "alpha", "alice", completed.JWT); err == nil {
				t.Fatal("storage corruption accepted")
			}
			session.ExpiresAt = time.Now().Add(-time.Second)
			expected = session.Revision
			session.Revision++
			must(repo.SaveAssetUploadSession(session, expected))
			if _, err = restarted.UploadAssetFiles("asset-org", created.JWT, files); err == nil {
				t.Fatal("expired session accepted")
			}
			// Capacity reservation remains bounded under concurrent initiations.
			var wg sync.WaitGroup
			results := make(chan error, nanoflare.DefaultAssetUploadSessionLimit+4)
			for index := range nanoflare.DefaultAssetUploadSessionLimit + 4 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					selected := service
					if index%2 == 0 {
						selected = restarted
					}
					_, err := selected.CreateAssetUploadForOrg("asset-org", ns.ID, "alpha", "alice", manifest)
					results <- err
				}()
			}
			wg.Wait()
			close(results)
			success := 0
			for err := range results {
				if err == nil {
					success++
				} else if !errors.Is(err, nanoflare.ErrAssetUploadQuotaExceeded) {
					t.Fatalf("unexpected session creation error: %v", err)
				}
			}
			if success != nanoflare.DefaultAssetUploadSessionLimit {
				t.Fatalf("session reservation count %d", success)
			}
			if err := service.SetAssetUploadSessionLimit(0); err == nil {
				t.Fatal("accepted a zero session limit")
			}
			must(service.SetAssetUploadStorageLimit(2 * nanoflare.DefaultAssetUploadStorageBytes))
			_, err = service.CreateAssetUploadForOrg("asset-org", ns.ID, "alpha", "alice", manifest)
			if !errors.Is(err, nanoflare.ErrAssetUploadQuotaExceeded) {
				t.Fatalf("storage override changed the default session limit: %v", err)
			}
			limit := nanoflare.DefaultAssetUploadSessionLimit + 2
			must(service.SetAssetUploadSessionLimit(limit))
			must(restarted.SetAssetUploadSessionLimit(limit))
			for _, instance := range []*nanoflare.Service{service, restarted} {
				_, err := instance.CreateAssetUploadForOrg("asset-org", ns.ID, "alpha", "alice", manifest)
				must(err)
			}
			_, err = service.CreateAssetUploadForOrg("asset-org", ns.ID, "alpha", "alice", manifest)
			if !errors.Is(err, nanoflare.ErrAssetUploadQuotaExceeded) {
				t.Fatalf("expected the configured session limit, got %v", err)
			}
		})
	}
}
