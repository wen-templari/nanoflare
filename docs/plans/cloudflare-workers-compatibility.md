# Cloudflare Workers CLI compatibility specification

Status as of December 5, 2026.

Users should be able to deploy, invoke, update, and remove a supported Workers project on Nanoflare using unmodified Wrangler and Cloudflare `cf` releases. Nanoflare supplies the API endpoint, account, credentials, and Worker hostname. Each supported workflow will list the exact client versions it has passed with.

The opt-in adapter shipped in Nanoflare `v0.7.0`. Wrangler `4.54.0` passed local API and workerd tests. Stages 1–6 qualified the supported ordinary and dispatch-namespace workflows with Wrangler `4.171.0` and Cloudflare `cf 1.0.0-rc.7`, including an isolated deployment with PostgreSQL, workerd, and Traefik HTTPS ingress. Commands below describe the target for each workflow. See the [client fixtures](../../scripts/wfp-client-flows/README.md#ordinary-deployment-baseline-for-current-clients) and [adapter reference](../reference/cloudflare-management-api.md).

## Target client releases

Resolve the npm `latest` tags at the start of qualification, then pin the exact versions within each run. Recheck both tags before publishing a support claim. A newer release gets its own result, with the previous passing pin retained for comparison.

| Client | Target as of December 5, 2026 | Current evidence |
| --- | --- | --- |
| Wrangler | `wrangler@4.171.0` | **Ordinary and dispatch-namespace lifecycles qualified.** Wrangler uses the compatible API for customer secrets and customer-script deletion. `4.54.0` is the passing regression baseline. [npm versions](https://www.npmjs.com/package/wrangler?activeTab=versions) · [Upstream release](https://github.com/cloudflare/workers-sdk/releases/tag/wrangler%404.171.0) |
| Cloudflare CLI | `cf@1.0.0-rc.7` | **Ordinary and dispatch-namespace lifecycles qualified.** Both native Vite workflows and the minimal ordinary prebuilt workflow deploy and serve. [npm package](https://www.npmjs.com/package/cf) · [Upstream release](https://github.com/cloudflare/cf/releases/tag/cf%401.0.0-rc.7) |

## Implementation stages

Work through the stages in order. Close each stage against its exit condition and update the relevant status rows with the tested versions and fixture results.

| Stage | Implementation and target commands | Exit condition | Current status |
| --- | --- | --- | --- |
| **0. Capture the current client baseline** | Run the exact releases against isolated Nanoflare fixtures. Record the CLI version, exit code, request method and path, metadata field names, API response, stored revision, and active revision. Exercise `wrangler deploy`, `cf deploy --prebuilt`, and `cf build` followed by `cf deploy` using each client's native project format. | Reproducible request traces identify the first failing step or confirm success for each path. Fixtures use disposable credentials and keep requests on loopback. | **Complete.** The four isolated probes recorded client exits, API failures, and native revision state. [Stage 0 traces](#stage-0-request-traces) |
| **1. Deploy and invoke an ordinary Worker** | Follow the Stage 0 traces. Address the observed `code_update_strategy`, native `cf` source-map upload and metadata, and Worker details request under `/workers/workers/{name}`. Handle only the metadata values and responses the adapter can back with native behavior. Exercise `wrangler deploy`, `cf deploy`, and `cf deploy --prebuilt`. | Each deploy command exits zero, publishes a serving revision for a new name, and returns the expected response at the assigned Nanoflare hostname. | **Complete locally.** Wrangler and both `cf` paths exit zero, activate the stored revision, and serve the expected response through workerd at the assigned Host in a local TLS fixture. See the deployed HTTPS results in Stage 6. |
| **2. Complete ordinary redeploy, secrets, and deletion** | Exercise a second `wrangler deploy --keep-vars` and `cf deploy` against the same names. Qualify `wrangler secret put/list/delete`, `cf workers secrets update/list/delete`, `wrangler delete`, and `cf workers delete`. | Redeploy serves new code at the same hostname with existing secrets intact. Secret commands work and reads redact values. Failed activation preserves live traffic. Deletion removes the Worker through each client. | **Complete locally.** Both current clients redeploy through native traffic activation, preserve hostname and secret, redact secret reads, and delete the Worker. An injected publication failure left the previous revision serving and the new revision staged. |
| **3. Qualify versions and traffic** | Add the version read and deployment projections required by `wrangler versions upload/list/view/deploy`, `wrangler deployments list/status`, `wrangler rollback`, and `cf workers versions create/list/get` and `cf workers deployments create/list`. | Both clients can stage and inspect a revision, activate it, split traffic, and restore a prior revision. Tests distinguish uploaded state, active traffic, and history. | **Complete locally.** Both clients display version IDs, stage and inspect a version, activate a 25/75 split, and restore a prior version. Deployment history records successful traffic changes. Failed activation leaves traffic and history unchanged. |
| **4. Qualify bindings, static assets, and Wasm** | Cover pre-provisioned KV, D1, R2, and service bindings, ordinary asset upload sessions, and imported Wasm through `wrangler deploy` and `cf deploy`. Exercise the KV and D1 list commands in both clients. | Both clients deploy an ordinary application that uses its bindings, serves an asset, and runs imported Wasm. Redeploy preserves the expected resource identities. | **Complete locally.** Both clients deployed and redeployed an ordinary Worker that used KV, D1, R2, and a service binding, served static assets, and ran imported Wasm. Both CLI discovery commands returned the pre-provisioned KV and D1 IDs. |
| **5. Complete Workers for Platforms** | Start with the missing-customer-script probe. Qualify namespace management, `wrangler deploy --dispatch-namespace <namespace>`, `cf deploy --dispatch-namespace <namespace>`, dispatcher invocation, customer updates, and the cleanup and secrets commands listed below. | A new and updated customer Worker serves through the dispatcher for both clients. The tests verify secret retention and namespace cleanup, including any documented API or native steps. | **Complete locally.** Both clients create, deploy into, update, and delete a namespace, and exercise an outbound Worker through the dispatcher. `cf` manages customer secrets and script deletion directly. The Wrangler workflow uses the compatible API for those two operations. |
| **6. Verify the supported release** | Run the passing matrix against the production-pinned workerd, a disposable PostgreSQL database, and deployed Nanoflare HTTPS ingress. Recheck npm `latest` and publish the tested client versions and commands in the compatibility reference. | The supported commands have recorded results with both release pins. The deployment checks confirm real ingress and persisted state. | **Complete on an isolated deployment.** All seven CLI probes passed on December 5 with workerd `1.20260911.1`, PostgreSQL `17.5`, and Traefik `3.8.0`. Both npm release tags were rechecked. [Qualification evidence](#stage-6-release-qualification) |

## Stage 0 request traces

The tables use paths relative to `/client/v4/accounts/{account}`. Ordinary deployments first probe `/workers/services/{name}`, `/workers/scripts/{name}/deployments`, and `/workers/scripts/{name}/settings`. In all ordinary traces they continued after those missing-Worker responses. The fixture uses account IDs and tokens issued by the local server. See [how to reproduce Stage 0](../../scripts/wfp-client-flows/README.md#ordinary-deployment-baseline-for-current-clients).

| Client command | First blocking request | Upload details | Status and revision state before Stage 1 |
| --- | --- | --- | --- |
| Wrangler `4.170.0` `deploy` | `PUT /workers/scripts/{name}` returned HTTP 422, code `10000`, `invalid or unsupported metadata field`. | Metadata keys `bindings`, `code_update_strategy`, `compatibility_date`, `compatibility_flags`, `keep_bindings`, `main_module`. The default code update strategy uses `mode: deferred` and `max_delay: 300`. | Exit 1. No Worker, stored revision, or active revision. |
| Wrangler `4.170.0` `deploy --dispatch-namespace baseline` | `GET /workers/dispatch/namespaces/baseline/scripts/{name}` returned HTTP 404, code `10000`, `app not found`. | The command stopped before upload. | Exit 1. No Worker, stored revision, or active revision. |
| `cf 1.0.0-rc.7` `deploy --prebuilt` | The script `PUT` returned HTTP 200. `GET /workers/workers/{name}` then returned HTTP 404, code `10000`, `unsupported compatibility route`. | Metadata keys `bindings`, `compatibility_date`, `compatibility_flags`, `keep_bindings`, `main_module`. The minimal output contains one JavaScript module. | Exit 1. One revision was both stored and active when the CLI failed. |
| `cf 1.0.0-rc.7` `build` then `deploy` | `PUT /workers/scripts/{name}` returned HTTP 422, code `10000`, `unsupported module content type`. | The Vite build sends `index.js.map` as `application/source-map` alongside `index.js`. The metadata includes `package_dependencies` in addition to the prebuilt keys. The Stage 0 adapter rejected the source map before decoding that metadata. | Build exit 0. Deploy exit 1. No Worker, stored revision, or active revision. |

## Client setup and project configuration

| Capability | Target CLI commands and configuration | Current status |
| --- | --- | --- |
| Connect to Nanoflare | Start `nanoflared --enable-platform-dispatch --enable-cloudflare-compatibility`. Set `CLOUDFLARE_API_BASE_URL=https://<nanoflare-host>/client/v4`, `CLOUDFLARE_ACCOUNT_ID` to the Nanoflare organization ID, and `CLOUDFLARE_API_TOKEN` to a scoped Nanoflare bearer token. | **Implemented.** Both flags are required, including for ordinary Workers. Both clients reached the adapter with an explicit endpoint, account, and token in local probes. |
| Build and deploy a Wrangler project | `wrangler deploy --dry-run` and `wrangler deploy` from a project with `wrangler.jsonc` or `wrangler.toml`. Use `workers_dev = false` and `preview_urls = false` in TOML, or the equivalent JSON fields. | **Verified for JSONC locally.** Wrangler `4.171.0` passes both dry-run and deployment with a `wrangler.jsonc` module project. The `4.54.0` fixtures use `wrangler.json`. The native CLI reads Wrangler JSON, JSONC, and TOML. |
| Build and deploy a `cf` project | `cf build`, `cf deploy`, and `cf deploy --prebuilt` for a project with `cloudflare.config.ts`. Disable `workersDev` and `previewUrls` for Nanoflare deployments. | **Verified locally.** `cf 1.0.0-rc.7` builds `.cloudflare/output/v1/` from a Vite project and deploys it. A separate minimal prebuilt project also deploys. |

See [Nanoflare project configuration](../guides/cloudflare-config.md), [Wrangler commands](https://developers.cloudflare.com/workers/wrangler/commands/workers/), and [Cloudflare CLI projects](https://developers.cloudflare.com/cf/projects/).

## Ordinary Worker lifecycle

| Capability | Wrangler target | `cf` target | Current status |
| --- | --- | --- | --- |
| First deployment | `wrangler deploy` | `cf deploy` and `cf deploy --prebuilt` | **Verified locally.** Wrangler `4.171.0` and both `cf 1.0.0-rc.7` paths exit zero and publish an active revision. The older Wrangler `4.54.0` also passes. |
| HTTPS invocation | `curl --fail https://<worker-hostname>/` after `wrangler deploy` | Same request after `cf deploy` | **Verified through deployed HTTPS ingress.** Traefik routed each current-client deploy path to workerd using the assigned Nanoflare hostname. The fixture checked certificate trust, status, and response body. |
| Redeploy under the same name | `wrangler deploy --keep-vars` | `cf deploy` | **Verified locally with both current clients.** The existing Worker redeploys through Versions and Deployments and retains its secret and hostname. |
| Delete an ordinary Worker | `wrangler delete --name <worker>` | `cf workers delete <worker>` | **Verified locally with both current clients.** Unforced deletion protects Workers with active native references. The `cf` command can emit a Container lookup warning before successful deletion. |

The initial target covers Workers created through the compatibility adapter. Existing native Workers retain their own identities and are not adopted by matching display name. See the [ordinary Worker API contract](../reference/cloudflare-management-api.md#ordinary-worker-dispatcher-uploads).

## Versions, traffic, and secrets

| Capability | Wrangler target | `cf` target | Current status |
| --- | --- | --- | --- |
| Stage a version without activating it | `wrangler versions upload` | `cf workers versions create` | **Verified locally.** Both standalone upload commands return the staged version ID while the previous revision continues serving. |
| List and inspect versions | `wrangler versions list` and `wrangler versions view <version-id>` | `cf workers versions list --worker <worker>` and `cf workers versions get <version-id> --worker <worker>` | **Verified locally.** Both clients display the version ID during deploy and can list and inspect that version. Version details redact secret values. |
| Activate a version at 100% | `wrangler versions deploy <version-id>@100%` | `cf workers deployments create --worker <worker> --strategy percentage --versions '[{"version_id":"<version-id>","percentage":100}]'` | **Verified locally.** Standalone activation in each client switches live traffic to the selected version. |
| Inspect traffic and deployment history | `wrangler deployments list` and `wrangler deployments status` | `cf workers deployments list --worker <worker>` | **Verified locally.** Wrangler status and both deployment list commands report the active weights and completed publication history. Native traffic changes without a recorded event are shown as a current projection. |
| Roll back or split traffic | `wrangler rollback <version-id>` and `wrangler versions deploy <version-a>@10% <version-b>@90%` | `cf workers deployments create` with 100% assigned to a prior version or a weighted list of versions | **Verified locally.** Both clients applied a 25/75 split and then restored a previous version that served the expected response. |
| Manage ordinary secrets | `wrangler secret put <name>`, `wrangler secret list`, and `wrangler secret delete <name>` | `cf workers secrets update <name> --worker <worker> --type secret_text`, `cf workers secrets list --worker <worker>`, and `cf workers secrets delete <name> --worker <worker>` | **Verified locally with both current clients.** Secret-text mutations take effect on the same hostname. Reads list names and redact values. |

See the [adapter's version and deployment contract](../reference/cloudflare-management-api.md#wrangler-ordinary-deployment-and-redeployment) and [Cloudflare's command mapping](https://developers.cloudflare.com/cf/wrangler/reference/).

## Bindings, assets, and Wasm

| Capability | Target CLI commands | Current status |
| --- | --- | --- |
| Bind existing KV, D1, R2, or Workers | `wrangler deploy` and `cf deploy` with pre-provisioned Nanoflare resources configured as bindings. | **Verified locally.** Both clients deployed a Worker that read and wrote KV and R2, queried D1, and called a bound Worker. All four resource IDs survived redeploy. |
| Discover KV and D1 resources | `wrangler kv namespace list`, `wrangler d1 list`, `cf kv namespaces list`, and `cf d1 list`. | **Verified locally.** Both current clients returned the account-scoped IDs of pre-provisioned KV and D1 resources. |
| Deploy an ordinary Worker with static assets | `wrangler deploy` and `cf deploy` with an assets directory configured alongside a Worker entrypoint. | **Verified locally.** Both clients upload an ordinary Worker asset, serve it over local HTTPS, and serve updated content after redeployment. Completion tokens are scoped to an account, script, and immutable Worker identity once bound. |
| Deploy imported WebAssembly | `wrangler deploy` and `cf deploy` with a JS main module importing a Wasm module. | **Verified locally.** Both current clients bundle and upload a Wasm module that runs in an ordinary Worker. The namespaced Wrangler `4.54.0` workflow has separate coverage. |

See the [adapter binding and asset contract](../reference/cloudflare-management-api.md#upload-and-asset-limits).

## Workers for Platforms

| Capability | Wrangler target | `cf` target | Current status |
| --- | --- | --- | --- |
| Manage dispatch namespaces | `wrangler dispatch-namespace create <namespace>`, `list`, `get <namespace>`, and `delete <namespace>` | `cf workers-for-platforms dispatch-namespaces create --name <namespace>` and the `list`, `get`, and `delete` commands in that group | **Verified locally with both current clients.** Both create, list, get, and delete an empty namespace. |
| Deploy and invoke a customer Worker | `wrangler deploy --dispatch-namespace <namespace>` and invoke through a dispatcher | `cf deploy --dispatch-namespace <namespace>` and invoke through a dispatcher | **Verified locally with both current clients.** Both deploy a new customer Worker in an existing namespace and serve its response through a CLI-deployed dispatcher. |
| Update a customer Worker and retain secrets | `wrangler deploy --dispatch-namespace <namespace> --keep-vars` | `cf deploy --dispatch-namespace <namespace>` | **Verified locally.** Both clients redeploy changed customer code and retain a secret verified through the dispatcher. |
| Manage customer secrets and delete a customer script | Use the compatible namespace API `PUT /secrets`, `DELETE /secrets/{name}`, and `DELETE` on the script | Under `cf workers-for-platforms dispatch-namespaces scripts`, use `secrets update <script>`, `secrets list`, `secrets delete <name>`, and `delete <script>`. Pass `--dispatch-namespace <namespace>` to each and `--script-name <script>` to the secret list and delete commands. | **Verified locally.** `cf` updates, lists, and deletes a customer secret, then deletes its script. The Wrangler workflow uses the equivalent compatible API endpoints. |
| Use a dispatcher with an outbound Worker | Deploy the configured Workers with `wrangler deploy` and exercise the outbound call through the dispatcher | Deploy the equivalent projects with `cf deploy` and exercise the same call | **Verified locally for the default outbound entrypoint.** Both clients deploy the dispatcher and its outbound policy. The policy receives a parameter from the dispatcher during the customer’s outbound fetch. The pinned legacy Wrangler, native, and API fixtures cover the other selectors documented in the outbound contract. |

See the [outbound compatibility contract](../reference/outbound-workers-compatibility.md), [Wrangler namespace commands](https://developers.cloudflare.com/workers/wrangler/commands/workers-for-platforms/), and [`cf` project deployment options](https://developers.cloudflare.com/cf/projects/).

## Stage 6 release qualification

The December 5, 2026 run used the release pins above, the Dockerfile-pinned workerd `1.20260911.1`, disposable PostgreSQL `17.5`, and a deployed Traefik `3.8.0` process. Traefik fetched its routes from Nanoflare's authenticated production configuration endpoint. Requests used fixture DNS on loopback and a trusted fixture certificate. The matrix sent management commands to the isolated Nanoflare API and Worker invocations through the edge. The binding and asset probes used an in-process object store for object bytes. [Reproduction command](../../scripts/wfp-client-flows/README.md#ordinary-deployment-baseline-for-current-clients)

| Probe | Commands and checks | Current status |
| --- | --- | --- |
| `wrangler` | `deploy`, `deploy --keep-vars`, `secret put/list/delete`, `versions upload/list/view/deploy`, `deployments list/status`, `rollback`, and `delete` | **Passed.** Verified first deployment, state retention, staged revisions, a recorded 25/75 split, rollback, failed activation preserving live traffic, and HTTPS 404 after deletion. |
| `cf-prebuilt` and `cf-source` | `cf deploy --prebuilt`, `cf build`, `cf deploy`, `cf workers secrets update/list/delete`, `cf workers versions create/list/get`, `cf workers deployments create/list`, and `cf workers delete` | **Passed.** Both deployment formats served over HTTPS. The source project verified state retention, version and traffic changes, rollback, failed activation preserving live traffic, and HTTPS 404 after deletion. |
| `wrangler-assets` and `cf-assets` | `wrangler deploy`, `cf deploy`, Wrangler and `cf` KV namespace and D1 list commands | **Passed.** Both clients served original and updated assets, ran imported Wasm, exercised KV, D1, R2, and service bindings, and confirmed the same native binding IDs after redeploy. |
| `wrangler-dispatch` and `cf-dispatch` | Namespace create/list/get/delete, deployment and redeployment with `--dispatch-namespace`, and the customer secret and script cleanup operations in [Workers for Platforms](#workers-for-platforms) | **Passed.** Each customer's response and retained secret were verified through a CLI-deployed dispatcher over HTTPS. The probes verified the outbound argument and cleanup. |
| Standalone server | `wrangler deploy --dry-run`, `wrangler deploy`, `cf deploy --prebuilt`, `wrangler delete`, and `cf workers delete` | **Passed.** Both clients deployed through the HTTPS management endpoint of a standalone `nanoflared` deployment. Both Workers served over HTTPS before and after the server restarted with the same PostgreSQL database, and returned HTTPS 404 after deletion. |

## Initial scope boundaries

| Capability | CLI surface | Current status and scope |
| --- | --- | --- |
| Cloudflare sign-in and preview hosting | `wrangler login`, `cf auth login`, and `cf previews deploy` | **Outside initial scope.** Nanoflare uses its own bearer credentials and ingress. The adapter only accepts disabled `workers.dev` and preview settings. |
| Custom domains, routes, cron, and DNS | Wrangler route and trigger configuration, `cf workers triggers deploy`, and `cf dns` | **Outside initial scope.** Use native Nanoflare management for ingress and cron. Cloudflare zone and DNS management are outside the Workers adapter. |
| Provision and administer backing resources | `wrangler d1 create`, `wrangler d1 migrations apply`, `cf d1 create`, and resource CRUD in either client | **Outside initial scope.** D1 and KV discovery exist. Provisioning, migrations, and resource data management use native Nanoflare interfaces. |
| Environments, Durable Objects, Queues, and observability | `wrangler deploy --env <env>`, `cf deploy --mode <mode>`, `wrangler tail`, and `cf observability tail` | **Deferred.** Historical fixtures cover specific legacy service environment flows. Modern environment and mode deployment, Durable Objects, Queues, and Cloudflare CLI observability need separate scope and qualification. |
| Untrusted customer execution | Dispatch namespace deployment and invocation with either client | **Outside initial scope.** The adapter requires the administrator to opt into trusted shared workerd execution. |

## First acceptance milestone

| Check | Target commands and expected result | Current status |
| --- | --- | --- |
| Create and invoke | `wrangler deploy` and `cf deploy` each exit successfully for a new plain module Worker. An HTTPS request to the assigned hostname returns the expected response. | **Verified locally.** Both target releases deploy and invoke through Traefik and workerd at the assigned hostname. |
| Redeploy and retain state | Redeploy from each client, then verify updated code at the same hostname and confirm an existing secret still works. | **Verified locally.** Both current clients preserve the hostname and secret after activating updated code through the tested deployment. |
| Verify state after a failure | Trigger an upload or activation failure and inspect the uploaded version and the version serving at the hostname. A failed activation keeps the previous version serving. | **Verified locally for failed activation.** Both current clients returned a nonzero exit after an injected publication failure. The new revision remained staged and the previous revision continued serving. |
