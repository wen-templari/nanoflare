# Cloudflare-shaped management API reference

The adapter exposes Cloudflare-compatible management routes for the trusted
execution profile. The normal daemon leaves the
adapter disabled. Opt in with `--enable-cloudflare-compatibility` or
`NANOFLARE_CLOUDFLARE_COMPATIBILITY_ENABLED=true`, together with native platform
dispatch (`--enable-platform-dispatch` or its environment setting). Conflicting
flags fail before startup. The trusted-pilot Compose override enables native
dispatch only; the experimental adapter needs its own explicit opt-in.
Embeddings must enable both `Service.SetPlatformDispatchEnabled(true)` and
`Server.SetCloudflareCompatibilityEnabled(true)`. Native dispatch enablement is
the administrator consent to shared trusted execution; request headers cannot
enable either feature. Hosted Cloudflare comparison requires
[Workers for Platforms entitlement](../plans/workers-for-platforms-remaining-work.md#hosted-cloudflare-comparison).

The adapter is served separately from the generated native OpenAPI document.
This reference and the authenticated adapter/client fixtures describe its wire
contract. Native API schemas continue to describe native routes.

Start with the [integration guide](../guides/workers-for-platforms.md) for a complete
upload/dispatch example. The [runtime contract](workers-for-platforms-runtime.md)
defines execution restrictions.

## Authentication and identity

The namespace control prefix is:

```text
/client/v4/accounts/{Nanoflare organization ID}/workers/dispatch/namespaces
```

Control requests require Nanoflare session, personal-access or OAuth bearer
credentials. The URL account must match the resolved credential organization;
an organization-scoped PAT cannot redirect a request into its own account under
another account's URL. Cloudflare credentials are not Nanoflare credentials.
The adapter requires configured control authentication even in embeddings that
permit legacy unauthenticated native control routes.

No per-request execution consent is required. The administrator opts into the
only supported profile, `trusted_shared_workerd`, by enabling native dispatch.
Namespaces share the runtime failure boundary; no per-namespace isolated runtime
is available. Legacy `X-Nanoflare-Execution-Profile` request headers are ignored,
including unknown values. Authenticated control responses report the effective
profile in `X-Nanoflare-Execution-Profile: trusted_shared_workerd`. Cloudflare's
Omitting `trusted_workers` or sending `false` uses the administrator-selected
Nanoflare execution profile. `cf` sends `false` by default. `trusted_workers: true`
is unsupported because its cache and request-context semantics differ. Native platform-kind scripts are excluded from the namespace routes.
Customer scripts remain private and keep immutable namespace/customer identity.
For new scripts or new-script asset sessions in a platform-mode namespace,
`X-Nanoflare-Customer-ID` selects the customer. On an existing script the header,
if supplied, must agree with its existing identity. Tags never confer grants or
customer authorization.

The delegated asset file endpoint described below uses an asset JWT in place of
control credentials. It can stage verified bytes and cannot publish code.

## Control routes and required scopes

Paths in this table are relative to the namespace prefix above. `{namespace}`
and `{script}` identify names, not native immutable IDs.

| Method and path                                            | Required native scopes                                | Behavior                                                                              |
| ---------------------------------------------------------- | ----------------------------------------------------- | ------------------------------------------------------------------------------------- |
| GET `/`                                                    | `namespaces:read`                                     | List namespaces                                                                       |
| POST `/`                                                   | `namespaces:write`                                    | Create from JSON `{ "name": "..." }`                                                  |
| GET `/{namespace}`                                         | `namespaces:read`                                     | Namespace details and customer-script count                                           |
| DELETE `/{namespace}`                                      | `namespaces:write`                                    | Delete an empty namespace; nonempty returns 409                                       |
| GET `/{namespace}/scripts`                                 | `workers:read`                                        | Customer scripts, optionally filtered by one tag                                      |
| DELETE `/{namespace}/scripts?tags=...`                     | `workers:write`                                       | Delete the current matching customer-script selection                                 |
| PUT `/{namespace}/scripts/{script}`                        | `workers:write`, `deployments:write`, `secrets:write` | Multipart upload/upsert into one complete native revision                             |
| GET `/{namespace}/scripts/{script}`                        | `workers:read`                                        | Details wrapper and script summary                                                    |
| DELETE `/{namespace}/scripts/{script}`                     | `workers:write`                                       | Delete the private native Worker                                                      |
| GET `/{namespace}/scripts/{script}/settings`               | `workers:read`                                        | Selected uploaded configuration, with secret values omitted                           |
| PATCH `/{namespace}/scripts/{script}/settings`             | `workers:read`, `deployments:write`, `secrets:write`  | One multipart `settings` JSON part; omitted fields retained, supplied lists replaced  |
| GET `/{namespace}/scripts/{script}/bindings`               | `workers:read`                                        | Typed binding metadata without secret values                                          |
| GET `/{namespace}/scripts/{script}/content`                | `workers:read`                                        | Multipart module source and main-module header                                        |
| PUT `/{namespace}/scripts/{script}/content`                | `deployments:write`                                   | Replace modules while retaining configuration and pinned secrets/assets               |
| GET `/{namespace}/scripts/{script}/secrets`                | `workers:read`                                        | Secret names/types                                                                    |
| GET `/{namespace}/scripts/{script}/secrets/{name}`         | `workers:read`                                        | One secret's name/type                                                                |
| PUT `/{namespace}/scripts/{script}/secrets`                | `secrets:write`, `deployments:write`                  | JSON `name`, `type: secret_text`, `text`                                              |
| DELETE `/{namespace}/scripts/{script}/secrets/{name}`      | `secrets:write`, `deployments:write`                  | Delete one selected secret                                                            |
| PATCH `/{namespace}/scripts/{script}/secrets-bulk`         | `secrets:write`, `deployments:write`                  | One JSON merge patch and one revision; omitted secrets retained, null entries deleted |
| GET `/{namespace}/scripts/{script}/tags`                   | `workers:read`                                        | Tag strings                                                                           |
| PUT `/{namespace}/scripts/{script}/tags`                   | `workers:write`                                       | Replace tags from a JSON array                                                        |
| PUT `/{namespace}/scripts/{script}/tags/{tag}`             | `workers:write`                                       | Add one tag without duplicates                                                        |
| DELETE `/{namespace}/scripts/{script}/tags/{tag}`          | `workers:write`                                       | Remove one tag                                                                        |
| POST `/{namespace}/scripts/{script}/assets-upload-session` | `workers:write`, `deployments:write`                  | Stage a bounded manifest, returning upload JWT and hash buckets                       |

The single-tag filter is `tags=tag:yes` for inclusion or `tags=tag:no` for
exclusion. Both listing and deletion use latest uploaded tags, independently of
traffic rollback. Pagination, repeated/compound filters and unknown query
parameters are rejected. Full script PUT also accepts
`bindings_inherit=strict` and `excludeScript=true`. Source is always excluded from
script summaries and can be read through the authenticated content endpoint.

## Ordinary Worker dispatcher uploads

The adapter also supports these account-level routes:

| Method and path                                                                          | Required native scopes                                                       | Behavior                                                                              |
| ---------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------- | ------------------------------------------------------------------------------------- |
| PUT `/client/v4/accounts/{organization}/workers/scripts/{script}`                        | `workers:write`, `deployments:write`, `secrets:write`, `namespaces:dispatch` | Multipart module upload/upsert using the same immutable managed publication pipeline  |
| POST `/client/v4/accounts/{organization}/workers/scripts/{script}/assets-upload-session` | `workers:write`, `deployments:write`                                         | Reserve a bounded manifest and return a delegated upload token for an ordinary Worker |
| GET `/client/v4/accounts/{organization}/workers/scripts/{script}/settings`               | `workers:read`                                                               | Inspect latest uploaded configuration, with secret values omitted                     |

These routes require the same administrator dispatch/adapter opt-in and account
authorization. This dispatcher-oriented upload subset conservatively
requires `namespaces:dispatch` even when an upload omits dispatch bindings, and
checks it before keyed replay or inheritance. Customer identity headers are rejected.

Upload metadata may include:

```json
{
  "main_module": "worker.js",
  "compatibility_date": "2025-12-10",
  "bindings": [
    { "name": "DISPATCHER", "type": "dispatch_namespace", "namespace": "sites" },
    { "name": "CONTROL", "type": "service", "service": "control-adapter" }
  ]
}
```

Namespace names resolve only within the authenticated organization and become
immutable native namespace IDs. Namespace-script uploads continue rejecting
`dispatch_namespace`, including through preservation/inheritance. Outbound configuration is supported on ordinary dispatch namespace bindings as
`outbound: {worker: {service, entrypoint?}, params: [{name}]}`. Names resolve to same-organization
ordinary Worker IDs. Default and named outbound fetch entrypoints are supported.
An omitted environment selects production; named service environments resolve to
independent immutable Worker IDs. Keep/inherit and rollback retain those IDs. Keep/inherit preserves
target identity and refuses name reuse that would redirect authority. See the
[outbound example](../../examples/outbound-workers/README.md) for execution limits.
For ordinary `service` bindings, arbitrary service entrypoint selection remains
unsupported and rejected; outbound selectors are a separate configuration.
The `CONTROL` target must already be deployed; ordinary static service bindings
can call the target's default `WorkerEntrypoint` RPC methods.

Ordinary script names use a persisted account/name registry pointing to an
immutable Worker identity. New services receive random IDs; existing deterministic
legacy identities remain readable without rewriting. Deleting and recreating a
service produces a fresh identity and cannot redirect retained outbound authority. They
must use the same 1–63 character lowercase name subset as namespaces. Existing
native Workers with matching display names are not adopted. Successful uploads
return a `nanoflare_worker_id` extension for native administration. New identities
receive the native default hostname when the server has a base hostname configured,
including collision handling. Without a base hostname they remain hostname-free;
configure ingress/TLS through the native API. Existing identities retain their
current hostname, including an unset hostname, across uploads and redeploys.
Hostname assignment uses native ingress and does not enable workers.dev or previews.
No shared namespace is created or deleted by ordinary upload. Failed publication
can leave an undeployed ordinary identity for inspection/native cleanup.

Full uploads preserve only explicitly selected binding types, for example
`keep_bindings: ["dispatch_namespace", "service", "secret_text"]`, or explicit
`inherit` entries. Secrets remain provider-owned and redacted. The ordinary route
supports the same optional `Idempotency-Key`, strict inheritance and
`excludeScript=true` query as namespace upload; full-upload `If-Match` remains
rejected. Replaying a completed upload cannot undo native traffic rollback.
Retained namespace bindings must resolve to their original immutable IDs; a
namespace rename/replacement requires an explicit binding on the next upload.
Native deploy/vars/secret edits retain namespace binding metadata; native secret
edits cannot collide with dispatch binding names.

Ordinary Workers support assets alongside a module entrypoint. Asset sessions
use the same staging limits and delegated upload route as namespace sessions.
Completion tokens apply only to their issuing organization and script type.
Publishing pins the session to the immutable Worker identity. A recreated
Worker cannot use an earlier identity’s completion token. Ordinary Worker code
download and settings PATCH remain outside the adapter surface.

SDK 7 bracketed settings fields are accepted for compatibility date, flags and
tags. Duplicate scalar fields, mixed JSON/bracketed settings and ambiguous
binding arrays are rejected. Empty arrays produce no SDK form fields; use a JSON
settings part to clear lists or change bindings.

## Wrangler ordinary deployment and redeployment

For Wrangler, configure both flags explicitly:

```json
{
  "workers_dev": false,
  "preview_urls": false
}
```

For `cf`, set `workersDev: false` and `previewUrls: false` in the Worker
configuration. Point the clients at the adapter with `CLOUDFLARE_API_BASE_URL`
including `/client/v4`, `CLOUDFLARE_ACCOUNT_ID` set to the Nanoflare organization
ID, and `CLOUDFLARE_API_TOKEN` set to a Nanoflare bearer credential. Configure a
Nanoflare base hostname for newly created Workers. The CLI can report that it
deployed no targets because Cloudflare routes and subdomains are disabled. Use
the hostname assigned by Nanoflare to invoke the Worker.

See the [CLI compatibility reference](cloudflare-workers-cli.md) for supported
commands and the [HTTPS qualification results](cloudflare-workers-cli.md#stage-6-release-qualification)
for the tested client and server versions.

The account-level `/workers/subdomain` endpoint and Cloudflare workers.dev URL
scheme are unsupported. Without these flags Wrangler can fail **after uploading
or activating** a revision. Inspect native Worker traffic before retrying; a CLI
error does not imply that the upload was rolled back. Native hostnames remain
available with workers.dev disabled.

Eligible existing module Workers redeploy through these account-relative routes:

| Method and path                                                                                          | Required native scopes                                                       | Behavior                                                                                                                                     |
| -------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| POST `/workers/scripts/{script}/versions`                                                                | `workers:write`, `deployments:write`, `secrets:write`, `namespaces:dispatch` | Stage an immutable revision for an existing ordinary Worker; return its UUID alias as `id` and native revision ID as `resources.script.etag` |
| POST `/workers/scripts/{script}/deployments`                                                             | `deployments:write`, `namespaces:dispatch`                                   | Select native traffic using `strategy: "percentage"` and `versions: [{version_id, percentage}]`                                              |
| GET `/workers/scripts/{script}/versions[/{version}]` or `/workers/workers/{script}/versions[/{version}]` | `workers:read`                                                               | List immutable revisions or inspect one revision with secret values redacted                                                                 |
| GET `/workers/scripts/{script}/deployments`                                                              | `workers:read`                                                               | Read current traffic and recent completed publications                                                                                       |
| PATCH `/workers/scripts/{script}/script-settings`                                                        | `workers:read`, `deployments:write`, `secrets:write`, `namespaces:dispatch`  | Update tags and Worker log settings without switching traffic; accept disabled logpush and empty tail consumers                              |

Version upload advances the latest management snapshot used by settings reads and
subsequent upload inheritance. It leaves live code, secrets and traffic unchanged.
A staged revision pins its complete code/configuration/secret snapshot. A failed
activation leaves the staged revision available and restores prior native traffic;
retry activation with the same revision ID. Native revision ownership, resource
grants and runtime publication validation also apply to activation.

Traffic weights must be positive whole percentages totaling 100. Each selected
version must belong to the Worker. Clients use deterministic version UUIDs,
and the adapter continues accepting native revision IDs on activation. Version
reads expose the native ID as `nanoflare_revision_id`. Deployment activation
accepts `workers/message` up to 1024 bytes. Other deployment annotations and
`force` queries are unsupported. Version uploads accept an empty annotations
object. Tags, version messages, and preview aliases on version uploads remain
unsupported.

Uploads support keyed replay. Activation uses native traffic selection and
rejects `Idempotency-Key` and `If-Match`. Replaying a staged upload never changes
traffic, including after a rollback. History contains completed publications and
traffic selections through the adapter. Staged versions and failed activations
are excluded. Version download and deletion remain unsupported.

Use `--keep-vars` for redeploys that must retain existing secret and variable
bindings. Do not delete and recreate a Worker to update its code: deletion removes
its secrets and ingress configuration.

D1 discovery supports GET `/client/v4/accounts/{organization}/d1/database` with
`db:read`, optional `page`/`per_page`, and account-scoped native IDs in `uuid`.
R2 binding validation uses GET `/client/v4/accounts/{organization}/r2/buckets/{name}`
with `objects:read`. The response projects the existing bucket name and creation
time. Resource provisioning and D1 SQL and migrations use native management.

Wrangler 4.54.0 cannot delete an individual dispatch-namespace script through
`wrangler delete`. Use DELETE
`/client/v4/accounts/{organization}/workers/dispatch/namespaces/{namespace}/scripts/{script}`
with `workers:write`, or delete it through native administration before deleting
the namespace.

Native display names are not unique, so existing native Workers are not adopted
by name. Keep using `nanoflare deploy` for those identities, or deploy the retained
source/configuration under a new Wrangler script name, provision its secrets,
verify it through its native hostname, and switch callers/service bindings and
custom ingress through native administration. Retire the old Worker only after
cutover verification; this is a new identity and does not transfer history or
secrets automatically. Older Wrangler-created Workers with no hostname can be
assigned one through PATCH
`/v1/organizations/{organization}/workers/{nanoflare_worker_id}` with a `hostname`
field. The upload response exposes `nanoflare_worker_id`.

For corporate endpoints, Node must trust the endpoint's CA. Set
`NODE_EXTRA_CA_CERTS` to an approved CA bundle if Node reports
`SELF_SIGNED_CERT_IN_CHAIN`. Wrangler's proxy handling may differ from other
clients, including wildcard `NO_PROXY` behavior. Where direct access is permitted,
exclude the endpoint from the proxy for the Wrangler process; preserve the
organization's normal proxy and certificate policy. These are client environment
requirements, separate from compatibility API support.

## Wrangler deployment probes

Current Wrangler and `cf` probe a namespace script before its first upload. A
missing script in an existing, accessible namespace returns HTTP 404 and error
code `10092`, allowing the client to proceed. Namespace collection reads accept
`page` and `per_page`. First deploy and redeploy through both clients, customer
secrets through `cf` or the compatible API, cleanup, and dispatch with a default
outbound entrypoint passed the local workerd matrix.

Ordinary Workers additionally support GET `/workers/services/{script}` for
native ordinary identity and its default script summary, GET
`/workers/scripts/{script}/deployments` for current native traffic, and GET/POST
`/workers/scripts/{script}/subdomain` for disabled workers.dev/preview state.
These paths are account-relative and require `workers:read`; subdomain POST
requires `workers:write`. They retain account authorization and reject unknown
queries and customer identity headers. Missing service/deployment probes use
local error code 10007 so the pinned Wrangler can provision a new Worker.
This client-driven code choice has not been verified against live Cloudflare.

Both current clients also read GET `/workers/workers/{name}` after a full
upload. This account-scoped route requires `workers:read` and returns the
ordinary Worker name, native ID, and disabled `subdomain.enabled` and
`subdomain.previews_enabled` flags. It resolves ordinary names in the adapter's
registry and returns 404 with code 10007 for an absent name.

The query returns completed deployment events with stable IDs and a current
entry marked `nanoflare_current_traffic: true`. When a native traffic change has
no corresponding completed publication, the adapter projects the current
traffic without assigning an event ID. Service metadata does not claim migrations. Service environments use persisted independent
Worker identities, with compatible upload, settings, bindings, content and secret
operations under `/workers/services/{service}/environments/{environment}`. workers.dev
and previews cannot be enabled; POST accepts only an explicit disabled state.
Native ingress/TLS uses the Worker hostname; it is separate from workers.dev.

Wrangler 4.54.0 assets use truncated BLAKE3 over base64 content plus extension;
this hash is verified in addition to the earlier SHA-256 wire conventions.
Internal full content digests remain independent. Wrangler `--keep-vars` sends
`secret_key` retention as well as `secret_text`: retention of an empty secret-key
set is accepted, but actual secret-key bindings remain unsupported and rejected.

## Ordinary secrets and CLI cleanup

Ordinary scripts support GET/PUT `/workers/scripts/{script}/secrets` and
GET/DELETE `/workers/scripts/{script}/secrets/{name}`. Reads require
`workers:read` and return names/types only. Mutations require `secrets:write`,
`deployments:write` and conservatively `namespaces:dispatch`, checked before
idempotent replay. They preserve complete immutable snapshots, including dispatch
bindings, and use the same ETag/precondition/retry rules as namespace mutations.
Existing non-secret bindings cannot be replaced by a secret. Secret DELETE
accepts only `url_encoded=true` when that optional query is supplied.

DELETE `/workers/services/{script}` with an explicit `force` value and
DELETE `/workers/workers/{script}` require `workers:write`. Unforced deletion
checks active native service and dispatch outbound references before removing
the Worker. Both routes reject `Idempotency-Key` and `If-Match`. Shared
resources remain available. Wrangler checks `/workers/scripts/{script}/references`
and `/workers/tails/by-consumer/{script}` first. Both reads require `workers:read`.
The tail lookup returns an empty list because the adapter does not allow tail
consumer registration. `cf workers delete` may warn about its unsupported
Container applications check.
Wrangler 4.54.0 additionally lists legacy Workers Sites KV namespaces during
cleanup. GET `/accounts/{organization}/storage/kv/namespaces` requires `kv:read`
and returns actual organization-owned native IDs/titles. It accepts page (1 to
1,000,000), per_page (1 to 1,000, default 100), order=title and direction=asc.
No legacy Workers Sites KV deletion support is implied. A CLI cleanup can fail
after script deletion if it finds a matching legacy asset namespace that needs
unsupported deletion; native administration remains available for that resource.

## Revision selection and retries

Full uploads and configuration/secret/content mutations produce complete
immutable native snapshots and publish latest uploaded code at 100% traffic.
Native weighted deployment/rollback APIs remain available. Tag mutations create
configuration-only revisions and preserve serving traffic. A failed activation
can leave a complete stored upload as the latest inheritance source while
serving traffic returns to its previous revision.

Full uploads and per-script configuration/secret/tag/content mutations accept
an optional `Idempotency-Key`. Normalized keyed identities exclude plaintext
from persisted request metadata. An identical completed retry recovers its
original result before resolving current state or staging credentials, and
cannot undo a later rollback. Changed requests under the same key return 409.
Without a key, each request is a new operation.

Settings, secret, bulk-secret, tag and content mutation responses expose an ETag
and accept an optional `If-Match` revision. A stale observed revision returns 412;
a simultaneous optimistic publication conflict can return 409. Unsupported
native classic scripts or dispatch bindings require the native API.
Full script upload rejects `If-Match` rather than silently ignoring it.

Bulk deletion has current-selection semantics and requires an explicit tag
filter. It rejects `Idempotency-Key`, `If-Match` and the per-script customer
header rather than ignoring them. Ownership and membership checks are repeated
inside the storage batch. All selected Worker metadata is deleted atomically;
shared KV/database/object resources, other namespaces/accounts and platform-kind
scripts remain untouched. Successful results report `deleted_count`,
`nanoflare_deletion_state: committed` and `nanoflare_config_refreshed`.

If configuration refresh fails after commit, a 503 response reports the committed
count and `nanoflare_config_refreshed: false`. A retry refreshes current
configuration even if the selection is empty. An unknown storage commit outcome
reports `nanoflare_deletion_state: unverified` and omits the count. A retry selects
whatever currently matches the filter, including scripts created/tagged since
the earlier request. Configuration refresh acknowledgment is not runtime
readiness telemetry. Object cleanup is best effort, as in native deletion;
the [asset storage drill](../../scripts/wfp-qualification/README.md#combined-adapter-asset-storageload-check)
records bounded orphan and staging-storage checks. Production retention and soak remain open.

## Upload and asset limits

Module uploads accept UTF-8 JavaScript parts, binary `application/wasm` parts
and a JSON `metadata` part, including metadata supplied as a plain multipart
field. The main module must be JavaScript. Wasm bytes are preserved in immutable
deployments and content downloads; downloads label them `application/wasm`.
The native JSON API represents binary modules with a base64 `wasm` field and
empty JavaScript `content`. Mixed source/binary files, invalid Wasm version-1
headers and binary entrypoints are rejected. Runtime compilation validates the
remaining binary structure. Supported typed bindings
are plain text, JSON, secret text, KV, D1, R2, fetch services and assets. Native
ownership/grants are checked after translation. Type preservation and renamed
inheritance resolve against the latest upload; strict missing inheritance fails.
Unsupported fields/types and ambiguous duplicate JSON/parts are rejected.

Worker uploads and ordinary version staging accept version 3 UTF-8 `application/source-map` parts
and `package_dependencies` entries with `name`, `installedVersion`, and
`packageJsonVersion` fields. The adapter incorporates source maps and dependency
metadata in retry identity. Associated flat source maps named
`<module>.map` are retained privately for remapping logged exceptions. Embedded
source text is discarded. Package dependencies are metadata only. The only
accepted `code_update_strategy` is the Wrangler default
`{"mode":"deferred","max_delay":300}`. The adapter has no Durable Object
update behavior associated with that value. The same default is accepted on
ordinary activation requests.

D1 uploads and settings edits accept the current `database_id` field and the
deprecated `id` alias. When both are nonempty they must agree. New translated
snapshots and native update projections emit `database_id`; retained legacy
snapshots remain readable and are normalized when used in a new publication.
Identifiers still pass native organization ownership and namespace/customer
resource-grant checks.

Code uploads are bounded to 10 MiB, 256 parts, 1 MiB metadata and 128 effective
bindings. Secret patch bodies are bounded to 1 MiB and 128 entries. Tags are
limited to eight distinct strings of at most 256 UTF-8 bytes. Secret-key bindings,
version tags, CPU intent, classic scripts, non-JavaScript module formats other than Wasm and
arbitrary RPC entrypoints are unsupported by this profile.

Asset manifests map canonical absolute paths to hash/size entries. A session
permits 1,000 files, 25 MiB per file and 50 MiB total declared bytes. Each
organization can hold 16 unexpired, unconsumed sessions by default. Set
`NANOFLARE_ASSET_UPLOAD_SESSION_LIMIT` or pass
`--asset-upload-session-limit` to `nanoflared` to change the limit. Use a
positive integer.
The independent staging reservation limit defaults to 800 MiB (838860800
bytes) per organization and includes retained sessions until cleanup. Set
`NANOFLARE_ASSET_UPLOAD_STORAGE_LIMIT_BYTES` or pass
`--asset-upload-storage-limit-bytes` to change it. Use a whole number of bytes
of at least 1048576 (1 MiB). For both settings the command-line flag takes
precedence, and all control-plane replicas should use the same values.

The delegated endpoint is

```text
POST /client/v4/accounts/{organization}/workers/assets/upload?base64=true
Authorization: Bearer {upload JWT}
```

Multipart parts are named by manifest hash and contain standard base64 data.
Size, content hash, scope and content type are verified before each batch is
stored. Partial batches return 200; completion and identical completion retries
return 201 with a distinct completion JWT. Upload and completion credentials
have separate purposes and one-hour lifetimes. Completed assets attach only to
their owning account/namespace/script/customer, and first attachment binds a
new-script session to the actual immutable Worker ID.

Full script metadata supplies `assets.jwt`; a named assets binding is optional.
Without a named binding, dynamic Workers serve assets automatically according to
the asset routing configuration. Explicit worker-first routes invoke the handler.
Routing configuration can set native HTML/not-found/worker-first behavior.
Tokens never enter deployed artifacts. Retained assets use `keep_assets` with
integrity checks, and remain usable after staging expiry/cleanup. Cleanup runs
at startup and each minute in batches of at most 256 expired records, with a
five-second database deadline. Empty asset files are supported. Cross-session deduplication and
`application/null` served-header omission remain unsupported.

## Errors and qualification boundaries

JSON responses use Cloudflare-shaped envelopes. Module content is a raw
multipart response. Error code 10000 is an adapter code; exact Cloudflare error
mapping is unverified. Main statuses are 401 invalid credentials, 403 scope or
account denial, 404 absent/unsupported routes, 409 conflict/in-use, 412 stale
precondition, 422 unsupported/invalid adapter input and 503 deletion
reconciliation. Arbitrary native backend errors receive a generic 400 message;
native quota failures can return 402.

No startup latency or sandbox guarantee is fabricated. Script summaries expose
`nanoflare_runtime_ready_verified: false`. The native shared trusted pool lacks
real CPU interruption and a hardened untrusted failure boundary; CPU enforcement
is a separate workstream.

The [CLI compatibility reference](cloudflare-workers-cli.md) lists qualified
Wrangler and `cf` commands. The [client fixtures](../../scripts/wfp-client-flows/README.md)
document pinned SDK uploads and their multipart adaptations. See
[remaining work](../plans/workers-for-platforms-remaining-work.md) for hosted
comparison and production qualification.

## Unchanged upstream examples

The [upstream example runner](../../scripts/wfp-examples/README.md) deploys the
pinned Worker Publisher and Internal Sites bundles through native publication.
SDK 5.2.0 filename-keyed `files` multipart parts are accepted; named module
parts retain their own identity. SDK 7 scalar/list metadata and asset completion tokens are supported, including
its parameter-free application/javascript outer type with an initial MIME
boundary. Binding object arrays still require JSON metadata; asset routing configuration
supports HTML/not-found handling and boolean or route-list worker-first values. The private account-scoped gateway routes
API requests locally without external forwarding or adding consent headers. It does not enable broad Wrangler provisioning support.

Internal Sites' script/path-salted truncated SHA-256 wire hashes are accepted
in addition to the existing conventions. Full internal content digests still
protect staged and deployed bytes. Static platform Workers can resolve verified
Nanoflare user assertions through a private revision-capability-protected Access
identity handler. The local example ingress verifies sessions and organization
membership and strips untrusted assertion headers. This is a runtime identity
contract, not Cloudflare Access policy/account API compatibility.
