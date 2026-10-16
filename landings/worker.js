// Sneat.work: the ONLY request that needs code is `/`, because it is
// host-dependent and `_redirects` / assets config cannot match on host:
//
//   app.sneat.work   `/` is the Angular app shell (dist/index.html)
//   sneat.work       `/` is the Astro landing home (dist/landing.html)
//
// wrangler.jsonc sets `run_worker_first: ["/"]`, so this Worker is invoked for
// that single path only. Every other request (landing pages, hashed app
// JS/CSS, deep links via the SPA fallback) is served by Cloudflare static
// assets without invoking a Worker. Do not add paths to run_worker_first
// without a reason that cannot be met by static assets.
//
// Firebase Auth's reserved `/__/*` paths are NOT handled here: a more-specific
// zone route (`app.sneat.work/__/*`) sends them to the firebase-auth-proxy
// Worker. See docs/HOSTING.md.

const APP_HOST = 'app.sneat.work';

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    if (url.hostname === APP_HOST) {
      // `/` -> dist/index.html, the app shell.
      return env.ASSETS.fetch(request);
    }
    // sneat.work and workers.dev previews: the landing home. The target is
    // `/landing` (not `/landing.html`) because html_handling is
    // auto-trailing-slash and the `.html` form would answer with a redirect.
    return env.ASSETS.fetch(new Request(new URL('/landing', url), request));
  },
};
