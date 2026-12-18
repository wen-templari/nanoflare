# Deploy a Cloudflare scaffold to Nanoflare

Use Cloudflare's `create-cloudflare` CLI to start a static site, a React SPA,
or a React Router SSR app. The commands below generate a Workers project and
skip Cloudflare deployment. Run the command for the app you want. Your
Nanoflare server needs [object storage configured](../../README.md#development-environment)
to deploy static assets.

```sh
# Static site
npm create cloudflare@latest -- my-site --type=hello-world-assets-only --lang=ts --no-deploy

# React SPA with a Worker API
npm create cloudflare@latest -- my-spa --framework=react --platform=workers --variant=react-ts --no-deploy

# React Router SSR
npm create cloudflare@latest -- my-ssr --framework=react-router --platform=workers --no-deploy
```

In the generated project's `wrangler.jsonc`, remove the `observability` and
`upload_source_maps` settings. Choose a `compatibility_date` supported by your
Nanoflare server if the generated date is newer than its runtime. For projects
with resource bindings, see the
[shared configuration guide](cloudflare-config.md) for how Nanoflare resolves
and provisions its own resources.

## Static site

The static starter puts the site in `public/`. Nanoflare requires a Worker entry
point. Add `"main": "worker.js"` at the top level and `"binding": "ASSETS"`
inside the existing `assets` object. Keep its `directory` set to `./public`.
Create `worker.js` next to `wrangler.jsonc`.

```js
export default {
  fetch(request, env) {
    return env.ASSETS.fetch(request);
  },
};
```

The static starter can go straight to `nanoflare check` and `nanoflare deploy`.

## React SPA and React Router SSR

Keep the generated Worker entry point and use the project's build command.
Nanoflare reads the Worker and client output paths from the Cloudflare Vite
plugin's deployment metadata.

For the React SPA, add `"run_worker_first": ["/api/*"]` to the existing
`assets` object in `wrangler.jsonc`. This sends API requests to the Worker
before the SPA's HTML fallback handles other routes.

```sh
npm install
npm run build
nanoflare check
nanoflare deploy
```

Use `nanoflare deploy` for the Nanoflare target. The generated `npm run deploy`
script invokes Wrangler for Cloudflare. Open the hostname returned by Nanoflare
to try the app.

[Cloudflare static-site guide](https://developers.cloudflare.com/workers/static-assets/get-started/) ·
[React guide](https://developers.cloudflare.com/workers/framework-guides/web-apps/react/) ·
[React Router guide](https://developers.cloudflare.com/workers/framework-guides/web-apps/react-router/)
