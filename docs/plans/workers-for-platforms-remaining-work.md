# Workers for Platforms remaining work

Nanoflare supports an opt-in trusted pilot. The [runtime contract](../reference/workers-for-platforms-runtime.md),
[management API](../reference/cloudflare-management-api.md), and
[CLI compatibility reference](../reference/cloudflare-workers-cli.md) describe
the implemented workflows and their qualification.

## Hosted Cloudflare comparison

The available Cloudflare account returned HTTP 403 with error 10121 for namespace
access. Hosted comparison requires an account entitled to Workers for Platforms.
Compare supported requests, responses, asset flows and errors against pinned
local cases. For Outbound Workers, compare selector timing, parameter precedence
and value types, nested calls, cancellation and background effects. The
[outbound compatibility reference](../reference/outbound-workers-compatibility.md#remaining-comparison-cases)
links the executable comparison fixture.

## Client and API coverage

Wrangler and `cf` have qualified ordinary and dispatch-namespace workflows.
Additional client versions and commands need their own qualification. Open areas
include modern environment and mode deployment, additional pagination and
compound filters, and further module and binding formats. The
[CLI scope boundaries](../reference/cloudflare-workers-cli.md#scope-boundaries)
list commands outside the tested workflows. For each extension, document the
wire behavior and exercise the exact pinned client with the
[client fixtures](../../scripts/wfp-client-flows/README.md).

## CPU enforcement and untrusted execution

The [CPU enforcement plan](workers-for-platforms-cpu-enforcement.md) defines
invocation accounting and interruption requirements. An untrusted profile also
requires hardened customer isolation, a qualified failure boundary, and
capability transport across it.

## Production expansion

The [qualification drills](../../scripts/wfp-qualification/README.md) record
bounded local evidence for capacity, storage, recovery and monitoring.
Production expansion requires representative workloads, sustained soak,
revision and memory growth measurements, retention sizing, deployment-specific
DNS/TLS and secrets configuration, backup and recovery practice, and alert
routing. Outbound Worker cold-start and load qualification remains open.
Record runtime and build provenance and verify dispatch after recovery and
rollback using the [operator guide](../guides/workers-for-platforms-operator.md).
