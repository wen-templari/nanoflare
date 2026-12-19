package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/clas/nanoflare/internal/config"
	"github.com/clas/nanoflare/internal/database"
	"github.com/clas/nanoflare/internal/nanoflare"
	"github.com/clas/nanoflare/internal/runtime"
)

// The probes qualify ordinary deployment and Workers for Platforms using
// the pinned official clients against isolated control and runtime servers.
func TestCloudflareCurrentClientBaseline(t *testing.T) {
	dir := os.Getenv("NANOFLARE_TEST_CF_BASELINE_TOOLS")
	if dir == "" {
		t.Skip("set NANOFLARE_TEST_CF_BASELINE_TOOLS to the pinned npm installation directory")
	}
	postgres := os.Getenv("NANOFLARE_TEST_CF_BASELINE_POSTGRES") == "1"
	traefik := os.Getenv("NANOFLARE_TEST_CF_BASELINE_TRAEFIK")
	if postgres && os.Getenv("NANOFLARE_TEST_POSTGRES_URL") == "" {
		t.Fatal("set NANOFLARE_TEST_POSTGRES_URL for PostgreSQL client qualification")
	}
	if traefik != "" && os.Getenv("NANOFLARE_TEST_WORKERD") == "" {
		t.Fatal("set NANOFLARE_TEST_WORKERD to qualify the deployed HTTPS ingress")
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	modules, err := filepath.Abs(filepath.Join(dir, "node_modules"))
	must(t, err)
	guard, err := filepath.Abs("../../scripts/wfp-client-flows/wrangler-loopback.cjs")
	must(t, err)
	node, err := exec.LookPath("node")
	must(t, err)
	const scriptName = "baseline-worker"
	const source = `export default { fetch() { return new Response("stage zero"); } };`
	for _, probe := range []struct {
		name, client, version string
		args                  []string
	}{
		{"wrangler", "wrangler", "4.171.0", []string{"deploy"}},
		{"wrangler-dispatch", "wrangler", "4.171.0", []string{"deploy", "--dispatch-namespace", "baseline"}},
		{"cf-dispatch", "cf", "1.0.0-rc.7", []string{"deploy", "--dispatch-namespace", "baseline"}},
		{"cf-prebuilt", "cf", "1.0.0-rc.7", []string{"deploy", "--prebuilt"}},
		{"cf-source", "cf", "1.0.0-rc.7", []string{"deploy"}},
		{"wrangler-assets", "wrangler", "4.171.0", []string{"deploy"}},
		{"cf-assets", "cf", "1.0.0-rc.7", []string{"deploy"}},
	} {
		t.Run(probe.name, func(t *testing.T) {
			withAssets := strings.HasSuffix(probe.name, "-assets")
			inNamespace := strings.HasSuffix(probe.name, "-dispatch")
			var repo nanoflare.Repository = nanoflare.NewStore()
			if postgres {
				repo = runtimePostgres(t)
			}
			auth := nanoflare.NewControlAuthService(repo, "client-baseline")
			auth.SetTestHashCost(4)
			session, err := auth.Signup(nanoflare.SignupInput{Email: "baseline@example.com", Password: "fixture-password"})
			must(t, err)
			org, err := auth.CreateOrganization(session.User.ID, nanoflare.CreateOrganizationInput{Name: "baseline"})
			must(t, err)
			var publisher nanoflare.ConfigWriter = discardWriter{}
			var ensurer RuntimeEnsurer
			var private *httptest.Server
			var closeManager func() error
			server := httptest.NewUnstartedServer(nil)
			t.Cleanup(server.Close)
			var routeReader TraefikConfigReader
			var routeWriter config.TraefikWriter = dispatchTraefik{}
			const traefikToken = "qualification-traefik"
			if traefik != "" {
				routes := config.NewTraefikStore("http://"+server.Listener.Addr().String()+"/internal/auth/verify", "127.0.0.1")
				routeReader, routeWriter = routes, routes
			}
			if workerd := os.Getenv("NANOFLARE_TEST_WORKERD"); workerd != "" {
				dir := t.TempDir()
				sockets, err := os.MkdirTemp("/tmp", "nf-cf-baseline-")
				must(t, err)
				t.Cleanup(func() { must(t, os.RemoveAll(sockets)) })
				filename := filepath.Join(dir, "workerd.capnp")
				runtimeWriter := config.NewRuntimeWriter(filename, routeWriter)
				launcher := runtime.CommandLauncher{Executable: workerd}
				if withAssets || inNamespace {
					private = httptest.NewUnstartedServer(nil)
					t.Cleanup(private.Close)
					runtimeWriter.SetNanoflareRuntimeAddr(private.Listener.Addr().String())
					manager := runtime.NewDynamicManager(runtimeWriter, launcher, dir, filename, sockets, 5*time.Second, time.Second)
					manager.SetRuntimeControlToken("client-assets-fixture")
					closeManager = manager.Close
					publisher, ensurer = manager, manager
				} else {
					manager := runtime.NewManager(runtimeWriter, launcher, dir, filename, sockets, 5*time.Second, time.Second)
					closeManager = manager.Close
					publisher, ensurer = manager, manager
				}
			}
			writer := &cfBaselinePublisher{ConfigWriter: publisher}
			service, codec := managedService(t, repo, writer)
			if withAssets {
				service = nanoflare.NewServiceWithObjects(repo, publisher, &dispatchObjectStore{apiObjectStore: newAPIObjectStore()})
				service.SetPlatformDispatchEnabled(true)
				service.SetSecretCodec(codec)
				localDB, err := database.NewSQLiteManager(t.TempDir(), nil)
				must(t, err)
				service.SetDBExecutor(localDB)
			}
			must(t, service.SetBaseHostname("workers.example.test"))
			var namespace nanoflare.DispatchNamespace
			handler := NewServerWithRuntime(service, routeReader, traefikToken, nil, auth, ensurer)
			handler.SetCloudflareCompatibilityEnabled(true)
			if private != nil {
				kv := NewRuntimeKVServer(service)
				db := NewRuntimeDBServer(service)
				assets := NewRuntimeAssetServer(service)
				mux := http.NewServeMux()
				executions := NewRuntimeExecutionServer(service, "client-assets-fixture")
				t.Cleanup(func() { must(t, executions.Close()) })
				mux.Handle("/internal/runtime/executions/", executions)
				mux.Handle("/internal/runtime/dispatch/", NewRuntimeDispatchServer(service, handler))
				mux.Handle("/internal/runtime/objects/", handler)
				resources := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.Header.Get("X-Nanoflare-Binding") {
					case "db":
						db.ServeHTTP(w, r)
					case "assets":
						assets.ServeHTTP(w, r)
					default:
						if r.Header.Get("X-Nanoflare-Object-Bucket-ID") != "" {
							handler.ServeHTTP(w, r)
							return
						}
						kv.ServeHTTP(w, r)
					}
				})
				mux.Handle("/internal/runtime/resources/", http.StripPrefix("/internal/runtime/resources", resources))
				mux.Handle("/", resources)
				private.Config.Handler = mux
				private.Start()
			}
			if closeManager != nil {
				t.Cleanup(func() { must(t, closeManager()) })
			}
			var requests atomic.Int64
			var failActivation atomic.Bool
			scrub := strings.NewReplacer(org.ID, "{account}", session.Token, "{token}")
			server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, "/client/v4/") {
					handler.ServeHTTP(w, r)
					return
				}
				upload, err := cfBaselineUploadTrace(r)
				if err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				response := httptest.NewRecorder()
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/deployments") && failActivation.Swap(false) {
					writer.fail.Store(true)
				}
				handler.ServeHTTP(response, r)
				var envelope struct {
					Success bool         `json:"success"`
					Errors  []cfAPIError `json:"errors"`
				}
				if err := json.Unmarshal(response.Body.Bytes(), &envelope); err != nil {
					t.Errorf("unexpected response to %s %s: %v", r.Method, r.URL.Path, err)
				}
				path := scrub.Replace(r.URL.RequestURI())
				t.Logf("%s %s -> %d success=%t errors=%+v metadata=%v parts=%v code_update_strategy=%s", r.Method, path, response.Code, envelope.Success, envelope.Errors, upload.keys, upload.parts, scrub.Replace(upload.codeUpdateStrategy))
				requests.Add(1)
				for key, values := range response.Header() {
					w.Header()[key] = values
				}
				w.WriteHeader(response.Code)
				_, _ = w.Write(response.Body.Bytes())
			})
			server.Start()
			var ingress *cfTraefikIngress
			if traefik != "" {
				ingress = startCFTraefikIngress(t, traefik, server.URL, traefikToken)
			}
			assertWorker := func(app nanoflare.App, active []nanoflare.ActiveDeployment, path, want string) {
				t.Helper()
				if ingress != nil {
					ingress.assert(t, app.Hostname, path, http.StatusOK, want)
					return
				}
				assertCFClientWorkerPath(t, handler, app, active, path, want)
			}

			project := t.TempDir()
			write := func(name, content string) {
				t.Helper()
				file := filepath.Join(project, name)
				must(t, os.MkdirAll(filepath.Dir(file), 0700))
				must(t, os.WriteFile(file, []byte(content), 0600))
			}
			write("worker.js", source)
			if inNamespace {
				write("worker.js", `export default { fetch(request, env) {
  if (new URL(request.url).pathname === "/outbound") return fetch("https://policy.fixture.invalid/");
  return new Response("first:" + (env.TOKEN ?? "absent"));
} };`)
			}
			var kvID, databaseID, bucketID, serviceID string
			if withAssets {
				kv, err := service.CreateKVNamespace(nanoflare.CreateKVNamespaceInput{OrgID: org.ID, Name: "fixture-kv"})
				must(t, err)
				db, err := service.CreateDatabase(nanoflare.CreateDatabaseInput{OrgID: org.ID, Name: "fixture-db"})
				must(t, err)
				bucket, err := service.CreateObjectStorageBucket(nanoflare.CreateObjectStorageBucketInput{OrgID: org.ID, Name: "fixture-bucket"})
				must(t, err)
				backend, err := service.EnsureOrdinaryScriptForOrg(org.ID, "fixture-backend", session.User.ID)
				must(t, err)
				_, err = service.DeployForOrg(org.ID, backend.ID, nanoflare.DeployInput{
					Format: "modules", Entrypoint: "worker.js", CompatibilityDate: "2025-12-10",
					Files: []nanoflare.WorkerFile{{Path: "worker.js", Content: `export default { fetch() { return new Response("backend"); } };`}},
				})
				must(t, err)
				kvID, databaseID, bucketID, serviceID = kv.ID, db.ID, bucket.ID, backend.ID
				wasm, err := hex.DecodeString("0061736d010000000105016000017f030201000707010372756e00000a06010400412a0b")
				must(t, err)
				write("answer.wasm", string(wasm))
				write("public/hello.txt", "stage four asset")
				write("worker.js", `import module from "./answer.wasm";
const instance = new WebAssembly.Instance(module);
export default { async fetch(_request, env) {
  await env.CACHE.put("key", "kv");
  await env.BUCKET.put("key", "r2");
  const row = await env.DB.prepare("SELECT 'd1' AS value").first("value");
  const backend = await env.BACKEND.fetch("https://fixture.invalid/");
  return new Response([instance.exports.run(), await env.CACHE.get("key"), row,
    await (await env.BUCKET.get("key")).text(), await backend.text()].join(":"));
} };`)
			}
			entry := filepath.Join(modules, "cf", "bin", "cf")
			if probe.client == "wrangler" {
				entry = filepath.Join(modules, "wrangler", "bin", "wrangler.js")
				config := `{"name":"baseline-worker","main":"worker.js","compatibility_date":"2025-12-10","workers_dev":false,"preview_urls":false,"send_metrics":false,"no_bundle":true`
				if withAssets {
					config = strings.TrimSuffix(config, `,"no_bundle":true`) + fmt.Sprintf(`,"assets":{"directory":"./public"},"kv_namespaces":[{"binding":"CACHE","id":%q}],"d1_databases":[{"binding":"DB","database_id":%q,"database_name":"fixture-db"}],"r2_buckets":[{"binding":"BUCKET","bucket_name":"fixture-bucket"}],"services":[{"binding":"BACKEND","service":"fixture-backend"}]`, kvID, databaseID)
				}
				write("wrangler.jsonc", config+"}")
			} else if probe.name == "cf-prebuilt" {
				const output = ".cloudflare/output/v1/"
				write(output+"config.json", `{"buildContext":{"isPreview":false}}`)
				write(output+"workers/default/worker.config.json", `{"name":"baseline-worker","compatibilityDate":"2025-12-10","workersDev":false,"previewUrls":false,"manifest":{"type":"complete","mainModule":"worker.js","modules":{"worker.js":{"type":"esm"}}}}`)
				write(output+"workers/default/bundle/worker.js", source)
			} else {
				must(t, os.Symlink(modules, filepath.Join(project, "node_modules")))
				write("package.json", `{"name":"baseline-project","private":true,"type":"module","devDependencies":{"cf":"1.0.0-rc.7","@cloudflare/vite-plugin":"2.0.0-rc.0","vite":"8.0.3"}}`)
				config := `import { defineConfig } from "cf/config";
export default defineConfig({worker: {name: "baseline-worker", entrypoint: "./worker.js", compatibilityDate: "2025-12-10", workersDev: false, previewUrls: false`
				if withAssets {
					config += fmt.Sprintf(`, assets: { htmlHandling: "none" }, env: { CACHE: {type:"kv", id:%q}, DB: {type:"d1", id:%q, name:"fixture-db"}, BUCKET: {type:"r2", name:"fixture-bucket"}, BACKEND: {type:"worker", worker:"fixture-backend"} }`, kvID, databaseID)
				}
				write("cloudflare.config.ts", config+"}});")
				write("vite.config.ts", `import { cloudflare } from "@cloudflare/vite-plugin";
import { defineConfig } from "vite";
export default defineConfig({plugins: [cloudflare()]});`)
			}
			run := func(args ...string) (string, int) {
				t.Helper()
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, node, append([]string{entry}, args...)...)
				cmd.WaitDelay = 2 * time.Second
				cmd.Dir = project
				cmd.Stdin = strings.NewReader("fixture-secret\n")
				cmd.Env = []string{
					"PATH=" + filepath.Dir(node) + string(os.PathListSeparator) + os.Getenv("PATH"),
					"HOME=" + project, "XDG_CONFIG_HOME=" + project, "TMPDIR=" + project,
					"NF_WRANGLER_FIXTURE_DIRECTORY=" + project, "NODE_OPTIONS=--require=" + strconv.Quote(guard),
					"CLOUDFLARE_API_BASE_URL=" + server.URL + "/client/v4", "CLOUDFLARE_ACCOUNT_ID=" + org.ID,
					"CLOUDFLARE_API_TOKEN=" + session.Token, "WRANGLER_SEND_METRICS=false", "CF_TELEMETRY_DISABLED=1",
					"npm_config_offline=true", "CI=true", "NO_COLOR=1",
				}
				out, err := cmd.CombinedOutput()
				clean := scrub.Replace(string(out))
				if ctx.Err() != nil || (err != nil && cmd.ProcessState == nil) {
					t.Fatalf("unable to run %s %v: %v\n%s", probe.client, args, err, clean)
				}
				exit := cmd.ProcessState.ExitCode()
				t.Logf("%s %s -> exit %d\n%s", probe.client, strings.Join(args, " "), exit, clean)
				return clean, exit
			}
			if out, code := run("--version"); code != 0 || !slices.Contains(strings.Fields(out), probe.version) {
				t.Fatalf("expected %s %s", probe.client, probe.version)
			}
			success := func(args ...string) string {
				t.Helper()
				out, code := run(args...)
				if code != 0 {
					t.Fatalf("%s %v exited %d", probe.client, args, code)
				}
				return out
			}
			namespaceCommand := []string{"dispatch-namespace"}
			if probe.client == "cf" {
				namespaceCommand = []string{"workers-for-platforms", "dispatch-namespaces"}
			}
			if inNamespace {
				create := []string{"create", "baseline"}
				if probe.client == "cf" {
					create = []string{"create", "--name", "baseline"}
				}
				success(slices.Concat(namespaceCommand, create)...)
				if list := success(append(slices.Clone(namespaceCommand), "list")...); !strings.Contains(list, "baseline") {
					t.Fatal("CLI omitted the created namespace")
				}
				success(append(slices.Clone(namespaceCommand), "get", "baseline")...)
				namespaces, err := service.DispatchNamespacesForOrg(org.ID)
				must(t, err)
				if len(namespaces) != 1 || namespaces[0].Name != "baseline" {
					t.Fatal("namespace creation did not preserve identity")
				}
				namespace = namespaces[0]
			}
			if probe.name == "cf-source" {
				if _, code := run("build"); code != 0 {
					t.Fatal("cf build did not produce the native deployment output")
				}
				_, err := os.Stat(filepath.Join(project, ".cloudflare", "output", "v1", "config.json"))
				must(t, err)
			}
			beforeDeploy := requests.Load()
			deployedOutput, exit := run(probe.args...)
			if requests.Load() == beforeDeploy {
				t.Fatal("the client did not reach the loopback API")
			}
			var app nanoflare.App
			if namespace.ID == "" {
				app, err = service.OrdinaryScriptForOrg(org.ID, scriptName)
			} else {
				app, err = service.NamespaceScript(org.ID, namespace.ID, scriptName)
			}
			if exit != 0 {
				t.Fatalf("deployment exited %d", exit)
			}
			if errors.Is(err, nanoflare.ErrAppNotFound) {
				t.Fatal("deployment did not create a Worker")
			}
			must(t, err)
			stored, found, err := service.ManagementUploadForOrg(org.ID, app.ID, false)
			must(t, err)
			active, err := service.ActiveDeployments()
			must(t, err)
			var activeIDs []string
			for _, revision := range active {
				if revision.App.ID == app.ID {
					activeIDs = append(activeIDs, revision.Deployment.ID)
				}
			}
			t.Logf("stored revision=%q found=%t active revisions=%v", stored.DeploymentID, found, activeIDs)
			if !found || len(activeIDs) != 1 || activeIDs[0] != stored.DeploymentID {
				t.Fatal("the stored revision is not the active revision")
			}
			if inNamespace {
				call := func(method, suffix, data string) {
					t.Helper()
					url := server.URL + "/client/v4/accounts/" + org.ID + "/workers/dispatch/namespaces/baseline/scripts/" + scriptName + suffix
					request, err := http.NewRequest(method, url, strings.NewReader(data))
					must(t, err)
					request.Header.Set("Authorization", "Bearer "+session.Token)
					request.Header.Set("Content-Type", "application/json")
					response, err := server.Client().Do(request)
					must(t, err)
					defer response.Body.Close()
					if response.StatusCode != http.StatusOK {
						body, _ := io.ReadAll(response.Body)
						t.Fatalf("%s %s returned HTTP %d: %s", method, suffix, response.StatusCode, body)
					}
				}
				customerProject := project
				deployOrdinary := func(name, code, wranglerBindings, cfBindings string) nanoflare.App {
					t.Helper()
					project = t.TempDir()
					defer func() { project = customerProject }()
					write("worker.js", code)
					if probe.client == "wrangler" {
						write("wrangler.jsonc", fmt.Sprintf(`{"name":%q,"main":"worker.js","compatibility_date":"2025-12-10","workers_dev":false,"preview_urls":false,"no_bundle":true%s}`, name, wranglerBindings))
					} else {
						must(t, os.Symlink(modules, filepath.Join(project, "node_modules")))
						for _, file := range []string{"package.json", "vite.config.ts"} {
							data, err := os.ReadFile(filepath.Join(customerProject, file))
							must(t, err)
							write(file, string(data))
						}
						write("cloudflare.config.ts", fmt.Sprintf(`import { defineConfig } from "cf/config";
export default defineConfig({ worker: {name:%q, entrypoint:"./worker.js", compatibilityDate:"2025-12-10", workersDev:false, previewUrls:false%s} });`, name, cfBindings))
					}
					success("deploy")
					worker, err := service.OrdinaryScriptForOrg(org.ID, name)
					must(t, err)
					return worker
				}
				policy := deployOrdinary("fixture-policy", `export default { fetch(_request, env) { return new Response("policy:" + env.context); } };`, "", "")
				dispatcher := deployOrdinary("fixture-dispatcher", `export default { fetch(request, env) {
  return env.CUSTOMERS.get("baseline-worker", {}, {outbound:{context:"stage-five"}}).fetch(request);
} };`, `,"dispatch_namespaces":[{"binding":"CUSTOMERS","namespace":"baseline","outbound":{"service":"fixture-policy","parameters":["context"]}}]`,
					`, env:{ CUSTOMERS:{type:"dispatch-namespace",namespace:"baseline",outbound:{worker:"fixture-policy",parameters:["context"]}} }`)
				assertDispatch := func(path, want string) {
					t.Helper()
					if ensurer == nil {
						return
					}
					current, err := service.ActiveDeployments()
					must(t, err)
					assertWorker(dispatcher, current, path, want)
				}
				assertDispatch("/", "first:absent")
				assertDispatch("/outbound", "policy:stage-five")
				if probe.client == "cf" {
					success(slices.Concat(namespaceCommand, []string{"scripts", "secrets", "update", scriptName, "--dispatch-namespace", "baseline", "--name", "TOKEN", "--type", "secret_text", "--text", "fixture-secret"})...)
					listed := success(slices.Concat(namespaceCommand, []string{"scripts", "secrets", "list", "--dispatch-namespace", "baseline", "--script-name", scriptName})...)
					if !strings.Contains(listed, "TOKEN") || strings.Contains(listed, "fixture-secret") {
						t.Fatal("namespace secret listing omitted the name or exposed its value")
					}
				} else {
					call("PUT", "/secrets", `{"name":"TOKEN","type":"secret_text","text":"fixture-secret"}`)
				}
				assertDispatch("/", "first:fixture-secret")
				write("worker.js", `export default { fetch(_request, env) { return new Response("updated:" + (env.TOKEN ?? "absent")); } };`)
				redeploy := slices.Clone(probe.args)
				if probe.client == "wrangler" {
					redeploy = append(redeploy, "--keep-vars")
				}
				success(redeploy...)
				assertDispatch("/", "updated:fixture-secret")
				if probe.client == "cf" {
					success(slices.Concat(namespaceCommand, []string{"scripts", "secrets", "delete", "TOKEN", "--dispatch-namespace", "baseline", "--script-name", scriptName, "--force"})...)
				} else {
					call("DELETE", "/secrets/TOKEN", "")
				}
				assertDispatch("/", "updated:absent")
				if probe.client == "cf" {
					success(slices.Concat(namespaceCommand, []string{"scripts", "delete", scriptName, "--dispatch-namespace", "baseline", "--force"})...)
				} else {
					call("DELETE", "", "")
				}
				if _, err := service.NamespaceScript(org.ID, namespace.ID, scriptName); !errors.Is(err, nanoflare.ErrAppNotFound) {
					t.Fatalf("deleted dispatch script lookup: %v", err)
				}
				must(t, service.DeleteAppForOrg(org.ID, dispatcher.ID))
				must(t, service.DeleteAppForOrg(org.ID, policy.ID))
				deleteNamespace := []string{"delete", "baseline"}
				if probe.client == "cf" {
					deleteNamespace = append(deleteNamespace, "--force")
				}
				success(slices.Concat(namespaceCommand, deleteNamespace)...)
				if _, err := service.DispatchNamespaceForOrg(org.ID, namespace.ID); !errors.Is(err, nanoflare.ErrDispatchNamespaceNotFound) {
					t.Fatalf("deleted namespace lookup: %v", err)
				}
				return
			}
			if namespace.ID == "" {
				if !strings.Contains(deployedOutput, cfVersionID(stored.DeploymentID)) {
					t.Fatal("deploy did not report the active version ID")
				}
				if withAssets {
					verify := func(revision nanoflare.ManagementUpload, active []nanoflare.ActiveDeployment, asset string) {
						t.Helper()
						if len(revision.Deployment.Assets) != 1 || revision.Deployment.Assets[0].Path != "hello.txt" {
							t.Fatalf("asset missing from revision: %#v", revision.Deployment.Assets)
						}
						if len(revision.Deployment.KVNamespaces) != 1 || revision.Deployment.KVNamespaces[0].ID != kvID ||
							len(revision.Deployment.Databases) != 1 || revision.Deployment.Databases[0].DatabaseID != databaseID ||
							len(revision.Deployment.ObjectStorageBuckets) != 1 || revision.Deployment.ObjectStorageBuckets[0].BucketID != bucketID ||
							len(revision.Deployment.Services) != 1 || revision.Deployment.Services[0].WorkerID != serviceID {
							t.Fatal("resource bindings did not resolve to their native IDs")
						}
						if ensurer != nil {
							assertWorker(app, active, "/", "42:kv:d1:r2:backend")
							assertWorker(app, active, "/hello.txt", asset)
						}
					}
					verify(stored, active, "stage four asset")
					kvList, d1List := []string{"kv", "namespace", "list"}, []string{"d1", "list"}
					if probe.client == "cf" {
						kvList = []string{"kv", "namespaces", "list"}
					}
					for _, discovery := range []struct {
						args []string
						id   string
					}{{kvList, kvID}, {d1List, databaseID}} {
						if output, code := run(discovery.args...); code != 0 || !strings.Contains(output, discovery.id) {
							t.Fatalf("resource discovery %v did not report %s", discovery.args, discovery.id)
						}
					}
					write("public/hello.txt", "updated stage four asset")
					if _, code := run(probe.args...); code != 0 {
						t.Fatal("asset redeploy failed")
					}
					updated, _, err := service.ManagementUploadForOrg(org.ID, app.ID, false)
					must(t, err)
					if updated.DeploymentID == stored.DeploymentID {
						t.Fatal("asset redeploy did not create a revision")
					}
					current, err := service.ActiveDeployments()
					must(t, err)
					if !slices.ContainsFunc(current, func(item nanoflare.ActiveDeployment) bool {
						return item.App.ID == app.ID && item.Deployment.ID == updated.DeploymentID && item.TrafficPercent == 100
					}) {
						t.Fatal("asset redeploy did not activate its revision")
					}
					verify(updated, current, "updated stage four asset")
					return
				}
				if ensurer != nil {
					assertWorker(app, active, "/", "stage zero")
				}
				if probe.name != "cf-prebuilt" {
					checkWorker := func(want string) {
						t.Helper()
						updated, err := service.OrdinaryScriptForOrg(org.ID, scriptName)
						must(t, err)
						if updated.ID != app.ID || updated.Hostname != app.Hostname {
							t.Fatal("ordinary Worker identity or hostname changed")
						}
						if ensurer != nil {
							current, err := service.ActiveDeployments()
							must(t, err)
							assertWorker(updated, current, "/", want)
						}
					}
					var listed string
					if probe.client == "wrangler" {
						success("secret", "put", "TOKEN")
						listed = success("secret", "list")
					} else {
						success("workers", "secrets", "update", "TOKEN", "--worker", scriptName, "--type", "secret_text")
						listed = success("workers", "secrets", "list", "--worker", scriptName)
					}
					if !strings.Contains(listed, "TOKEN") || strings.Contains(listed, "fixture-secret") {
						t.Fatal("secret list must include names and redact values")
					}
					write("worker.js", `export default { fetch(_request, env) { return new Response("updated:" + (env.TOKEN ?? "absent")); } };`)
					before, err := service.ActiveDeployments()
					must(t, err)
					if len(before) != 1 || before[0].App.ID != app.ID {
						t.Fatal("expected exactly one active Worker before redeploy")
					}
					redeploy := []string{"deploy"}
					if probe.client == "wrangler" {
						redeploy = append(redeploy, "--keep-vars")
					}
					failActivation.Store(true)
					if _, code := run(redeploy...); code == 0 || failActivation.Load() || writer.fail.Load() {
						t.Fatal("expected redeploy to reach and fail publication")
					}
					after, err := service.ActiveDeployments()
					must(t, err)
					if len(after) != 1 || after[0].Deployment.ID != before[0].Deployment.ID {
						t.Fatal("failed activation changed live traffic")
					}
					staged, found, err := service.ManagementUploadForOrg(org.ID, app.ID, false)
					must(t, err)
					if !found || staged.DeploymentID == before[0].Deployment.ID {
						t.Fatal("failed activation did not leave the new version staged")
					}
					checkWorker("stage zero")
					success(redeploy...)
					checkWorker("updated:fixture-secret")
					if probe.client == "wrangler" {
						success("secret", "delete", "TOKEN")
					} else {
						success("workers", "secrets", "delete", "TOKEN", "--worker", scriptName, "--force")
					}
					checkWorker("updated:absent")
					current, err := service.ActiveDeployments()
					must(t, err)
					if len(current) != 1 {
						t.Fatal("expected one active revision before staging")
					}
					previous := cfVersionID(current[0].Deployment.ID)
					write("worker.js", `export default { fetch() { return new Response("stage three"); } };`)
					var uploaded string
					if probe.client == "wrangler" {
						uploaded = success("versions", "upload")
					} else {
						uploaded = success("workers", "versions", "create")
					}
					staged, found, err = service.ManagementUploadForOrg(org.ID, app.ID, false)
					must(t, err)
					version := cfVersionID(staged.DeploymentID)
					if !found || previous == version || !strings.Contains(uploaded, version) {
						t.Fatal("version upload did not report a new staged version")
					}
					checkWorker("updated:absent")
					var listedVersions, details, history string
					selectTraffic := func(versions ...cfDeploymentVersion) {
						t.Helper()
						if probe.client == "wrangler" {
							args := []string{"versions", "deploy", "--yes"}
							for _, entry := range versions {
								args = append(args, entry.ID+"@"+strconv.Itoa(entry.Percentage)+"%")
							}
							success(args...)
						} else {
							payload, err := json.Marshal(versions)
							must(t, err)
							success("workers", "deployments", "create", "--worker", scriptName, "--strategy", "percentage", "--versions", string(payload))
						}
					}
					if probe.client == "wrangler" {
						listedVersions = success("versions", "list")
						details = success("versions", "view", version)
					} else {
						listedVersions = success("workers", "versions", "list", "--worker", scriptName)
						details = success("workers", "versions", "get", version, "--worker", scriptName)
					}
					if !strings.Contains(listedVersions, version) || !strings.Contains(details, version) {
						t.Fatal("could not list and inspect the staged version")
					}
					selectTraffic(cfDeploymentVersion{previous, 25}, cfDeploymentVersion{version, 75})
					split, err := service.ActiveDeployments()
					must(t, err)
					weights := map[string]int{}
					for _, item := range split {
						weights[cfVersionID(item.Deployment.ID)] = item.TrafficPercent
					}
					if len(weights) != 2 || weights[previous] != 25 || weights[version] != 75 {
						t.Fatalf("incorrect active traffic: %v", weights)
					}
					selectTraffic(cfDeploymentVersion{version, 100})
					checkWorker("stage three")
					if probe.client == "wrangler" {
						status := success("deployments", "status")
						if !strings.Contains(status, version) {
							t.Fatal("Wrangler status omitted the active version")
						}
						success("rollback", previous, "--message", "fixture rollback")
						history = success("deployments", "list", "--json")
					} else {
						selectTraffic(cfDeploymentVersion{previous, 100})
						history = success("workers", "deployments", "list", "--worker", scriptName)
					}
					if !strings.Contains(history, version) || !strings.Contains(history, previous) || !strings.Contains(history, `"percentage": 75`) {
						t.Fatal("deployment history omitted prior versions or their traffic weights")
					}
					checkWorker("updated:absent")
					if probe.client == "wrangler" {
						success("delete", "--name", scriptName)
					} else {
						success("workers", "delete", scriptName, "--force")
					}
					_, err = service.OrdinaryScriptForOrg(org.ID, scriptName)
					if !errors.Is(err, nanoflare.ErrAppNotFound) {
						t.Fatalf("deleted Worker lookup: %v", err)
					}
					remaining, err := service.ActiveDeployments()
					must(t, err)
					if len(remaining) != 0 {
						t.Fatal("deleted Worker still has active traffic")
					}
					if ingress != nil {
						ingress.assert(t, app.Hostname, "/", http.StatusNotFound, "")
					}
				}
			}
		})
	}
}

type cfBaselinePublisher struct {
	nanoflare.ConfigWriter
	fail atomic.Bool
}

func (p *cfBaselinePublisher) Write(active []nanoflare.ActiveDeployment) error {
	if p.fail.Swap(false) {
		return errors.New("fixture publication failure")
	}
	return p.ConfigWriter.Write(active)
}

func assertCFClientWorkerPath(t *testing.T, handler *Server, app nanoflare.App, active []nanoflare.ActiveDeployment, path, want string) {
	t.Helper()
	workerPath := "/internal/http/workers/" + app.ID
	routes := config.Traefik(active, "http://127.0.0.1/internal/auth/forward", "", "")
	if !strings.HasSuffix(app.Hostname, ".workers.example.test") || !strings.Contains(routes, "Host(`"+app.Hostname+"`)") || !strings.Contains(routes, workerPath) {
		t.Fatal("the active Worker has no native hostname route")
	}
	// Exercise the native Worker gateway with the assigned Host and the path
	// prefix generated for the ingress router, over local TLS.
	ingress := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != app.Hostname {
			http.NotFound(w, r)
			return
		}
		r.URL.Path = workerPath + r.URL.Path
		handler.ServeHTTP(w, r)
	}))
	defer ingress.Close()
	request, err := http.NewRequest(http.MethodGet, ingress.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Host = app.Hostname
	client := ingress.Client()
	client.Timeout = 10 * time.Second
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != want {
		t.Fatalf("Worker at %s returned HTTP %d and %q: %v", app.Hostname, response.StatusCode, body, err)
	}
	t.Logf("native Worker served %s over local TLS", app.Hostname)
}

type cfBaselineUpload struct {
	keys               []string
	parts              []string
	codeUpdateStrategy string
}

func cfBaselineUploadTrace(r *http.Request) (cfBaselineUpload, error) {
	var upload cfBaselineUpload
	kind, parameters, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || kind != "multipart/form-data" {
		return upload, nil
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return upload, err
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	reader := multipart.NewReader(bytes.NewReader(body), parameters["boundary"])
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			return upload, nil
		}
		if err != nil {
			return upload, err
		}
		upload.parts = append(upload.parts, part.FormName()+"="+part.Header.Get("Content-Type"))
		if part.FormName() != "metadata" {
			continue
		}
		var metadata map[string]json.RawMessage
		if err := json.NewDecoder(part).Decode(&metadata); err != nil {
			return upload, err
		}
		for key := range metadata {
			upload.keys = append(upload.keys, key)
		}
		sort.Strings(upload.keys)
		upload.codeUpdateStrategy = string(metadata["code_update_strategy"])
	}
}
