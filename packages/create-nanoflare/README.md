# create-nanoflare

Create a Nanoflare Worker:

```sh
npm create nanoflare@latest my-worker
```

The initializer writes a TypeScript-first Worker project and `wrangler.jsonc`.
It does not install dependencies or contact a Nanoflare server.

```sh
cd my-worker
nanoflare create
nanoflare deploy
```

Use `-- --template <name>` to select `starter`, `bindings`, `api`, `mcp`, or
`oauth-mcp`. Resource templates mark the IDs to replace
in `wrangler.jsonc`; `api` includes an initial SQL migration and OpenAPI
endpoint. `mcp` creates a public MCP endpoint, while `oauth-mcp` adds OAuth 2.1
with PKCE and KV-backed authorization state.

For static sites, React SPAs, and SSR apps, use Cloudflare's scaffolder and adapt
the resulting project for Nanoflare. [Cloudflare scaffold guide](https://github.com/wen-templari/nanoflare/blob/main/docs/guides/cloudflare-scaffolds.md)
