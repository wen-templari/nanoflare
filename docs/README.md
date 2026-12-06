# Nanoflare documentation

For installation and general Worker deployment, start with the
[repository README](../README.md).

## Build an application

- [Deploy a Cloudflare scaffold to Nanoflare](guides/cloudflare-scaffolds.md)
- [Workers for Platforms guide](guides/workers-for-platforms.md) — deploy and invoke customer Workers, with a complete example.
- [API reference](reference/cloudflare-management-api.md) — supported endpoints and differences from Cloudflare.
- [Cloudflare Workers CLI compatibility specification](plans/cloudflare-workers-compatibility.md) — target Wrangler and `cf` commands, current support, and acceptance criteria.

The [official Cloudflare examples](../scripts/wfp-examples/README.md) show the
supported workflows running on Nanoflare. WFP currently supports an opt-in
trusted pilot.

## Run or develop Nanoflare

- [DNS upgrade notes](guides/dns-upgrade.md) — split-deployment configuration and DNS compatibility.
- [Operator guide](guides/workers-for-platforms-operator.md) — server setup, monitoring and recovery.
- [Architecture](architecture/workers-for-platforms.md) — identity, authorization and publication, with the detailed [runtime contract](reference/workers-for-platforms-runtime.md).
- [Archive and development records](archive/workers-for-platforms/README.md) — historical designs, evidence and links to remaining work.
