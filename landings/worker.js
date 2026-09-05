// Edge router for Sneat.work.
//
// Two surfaces, one deployment (single dist = landing + assembled Angular app):
//
//   sneat.work        Public product & module landings (marketing).
//   app.sneat.work    The authenticated Sneat Work application (root-mounted SPA).
//
// Hosting decision: sneat-specs/spec/decisions/0005-sneat-work-hosting-and-team-merge.md
// (marketing at the apex, app on the app.* subdomain). This deliberately departs
// from ADR-0001 (root-mount, same-origin) — see that decision for the rationale
// and the consequence (the marketing apex cannot read the app's per-origin auth
// session; it links out to the app instead of showing signed-in state).
//
// Firebase Auth's reserved `/__/*` paths are NOT handled here: a more-specific
// zone route (`app.sneat.work/__/*`) must send them to the firebase-auth-proxy
// worker, or redirect-based sign-in on the app host will break. See docs/HOSTING.md.
//
// Canonical reserved-path contract: @sneat/core reserved-public-path.ts. Inlined
// here to keep this Worker dependency-free — KEEP IN SYNC with that source.

const APP_HOST = 'app.sneat.work';
const MARKETING_HOST = 'sneat.work';

// Locale codes whose /{locale}/* subtree is landing content. Explicit list, NOT
// "any two-letter segment": /my (the personal dashboard) is also two letters and
// must stay an application route.
const RESERVED_LOCALES = ['en'];

// Top-level marketing pages that Astro builds (each -> dist/<name>/index.html).
// Bench is served by the independent workbench-web Worker on a narrower zone
// route. Reserve it here as well so a missing/nondispatched Bench request gets
// a truthful 404 instead of being redirected into the authenticated app.
const RESERVED_PAGES = ['team', 'flow', 'privacy', 'bench'];

function isReservedPublicPath(pathname) {
  let p = pathname || '/';
  if (p.length > 1 && p.endsWith('/')) p = p.replace(/\/+$/, '') || '/';
  if (p === '/') return true;
  const seg1 = p.split('/')[1];
  if (RESERVED_LOCALES.includes(seg1)) return true;
  if (RESERVED_PAGES.includes(seg1)) return true;
  if (p === '/static' || p.startsWith('/static/')) return true;
  if (p === '/.well-known' || p.startsWith('/.well-known/')) return true;
  if (p === '/robots.txt') return true;
  if (/^\/sitemap[-\w]*\.xml$/.test(p)) return true;
  if (p === '/favicon.ico' || p === '/favicon.svg') return true;
  if (p === '/manifest.webmanifest') return true;
  return false;
}

// Serve the Angular SPA shell (stored as index.app.html so it never clobbers the
// landing home). Follows Cloudflare Assets' html_handling redirect so the deep
// link keeps its URL instead of bouncing the browser to the shell path.
async function serveAppShell(env, url, request) {
  const shellUrl = new URL('/index.app.html', url.origin);
  let shell = await env.ASSETS.fetch(new Request(shellUrl, request));
  if (shell.status >= 301 && shell.status <= 308) {
    const loc = shell.headers.get('location');
    if (loc) {
      shell = await env.ASSETS.fetch(new Request(new URL(loc, url.origin), request));
    }
  }
  return new Response(shell.body, { status: 200, headers: shell.headers });
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const host = url.hostname;
    const p = url.pathname;

    // --- Application host (app.sneat.work): serve the root-mounted SPA ---
    if (host === APP_HOST) {
      if (p !== '/') {
        const asset = await env.ASSETS.fetch(request);
        if (asset.status !== 404) return asset; // hashed JS/CSS, /assets/, favicon…
      }
      return serveAppShell(env, url, request); // root + every deep link
    }

    // --- Marketing host (sneat.work) + workers.dev previews ---
    const res = await env.ASSETS.fetch(request);
    if (res.status !== 404) return res;

    // Reserved public space never falls back to the app shell — a missing
    // landing page or static file 404s as itself.
    if (isReservedPublicPath(p)) return res;

    // A non-landing path is a legacy app deep link. Once the app split is live
    // (app.sneat.work attached + Firebase authorised), redirect it to the app
    // host so the app has a single canonical origin. Gated so deploying this
    // code before the subdomain exists does not break current sneat.work users.
    if (env.APP_SPLIT_ENABLED === 'true' && host === MARKETING_HOST) {
      const to = new URL(url);
      to.hostname = APP_HOST;
      return new Response(null, { status: 301, headers: { location: to.toString() } });
    }

    // Transitional / preview: serve the app shell in place (legacy behaviour).
    return serveAppShell(env, url, request);
  },
};
