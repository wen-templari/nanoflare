package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/clas/nanoflare/internal/database"
	"github.com/clas/nanoflare/internal/nanoflare"
)

func TestCreateDatabaseWithSizeLimit(t *testing.T) {
	for _, backend := range []string{"memory", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var repo nanoflare.Repository = nanoflare.NewStore()
			if backend == "postgres" {
				repo = runtimePostgres(t)
			}
			if err := repo.CreateOrganization(nanoflare.Organization{ID: "test-org", Name: "Test Org"}); err != nil {
				t.Fatal(err)
			}
			service := nanoflare.NewService(repo, discardWriter{})
			dir := t.TempDir()
			startRuntime := func(maxBytes int64) {
				t.Helper()
				db, err := database.NewSQLiteManagerWithSizeLimit(dir, nil, maxBytes)
				if err != nil {
					t.Fatal(err)
				}
				service.SetDBExecutor(db)
			}
			startRuntime(262144)
			server := newTestServer(service)
			const base = "/v1/organizations/test-org/databases"
			for _, size := range []string{"0", "-1", "65535", "262145"} {
				response := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodPost, base, strings.NewReader(`{"name":"invalid","max_bytes":`+size+`}`))
				server.ServeHTTP(response, request)
				if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "max_bytes") {
					t.Fatalf("max_bytes=%s: HTTP %d %s", size, response.Code, response.Body.String())
				}
			}
			var capped, inherited nanoflare.Database
			requestJSONBytes(t, server, http.MethodPost, base, []byte(`{"name":"capped","max_bytes":65536}`), http.StatusCreated, &capped)
			requestJSONBytes(t, server, http.MethodPost, base, []byte(`{"name":"inherited"}`), http.StatusCreated, &inherited)
			var listed []nanoflare.Database
			requestJSON(t, server, http.MethodGet, base, http.StatusOK, &listed)
			if len(listed) != 2 || listed[0].ID != capped.ID || listed[0].MaxBytes != 65536 || capped.MaxBytes != 65536 || listed[1].MaxBytes != 0 {
				t.Fatalf("database limits returned by API: %+v, created: %+v", listed, capped)
			}
			// Replacing the executor forces it to load the limits from the repository.
			startRuntime(262144)
			for _, db := range []nanoflare.Database{capped, inherited} {
				requestJSONBytes(t, server, http.MethodPost, base+"/"+db.ID+"/queries", []byte(`{"sql":"CREATE TABLE payload (data BLOB)"}`), http.StatusOK, nil)
			}
			const largeInsert = `{"sql":"INSERT INTO payload VALUES (zeroblob(100000))"}`
			response := httptest.NewRecorder()
			server.ServeHTTP(response, httptest.NewRequest(http.MethodPost, base+"/"+capped.ID+"/queries", strings.NewReader(largeInsert)))
			if response.Code < 400 || !strings.Contains(response.Body.String(), "database or disk is full") {
				t.Fatalf("write above per-database cap: HTTP %d %s", response.Code, response.Body.String())
			}
			requestJSONBytes(t, server, http.MethodPost, base+"/"+inherited.ID+"/queries", []byte(largeInsert), http.StatusOK, nil)
		})
	}
}
