// Merge the Angular app build into the landing `dist/` to produce the single
// distribution Cloudflare static assets serve (no Worker script). Same model
// as sneat.app (backstage ADR 0001).
//
// The landing home Astro wrote as `dist/index.html` moves to
// `dist/landing.html`, and public/_redirects rewrites exactly `/` to `/landing`.
// The Angular shell is `dist/app-shell.html`. public/_redirects 200-proxies
// the known app prefixes (app-shell-routes.mjs) to `/app-shell` (URL kept). It
// is not `dist/index.html`: html_handling folds `/index` and `/index.html`
// into `/` (the landing), and Wrangler rejects a proxy to them as a loop.
// Misses that are not a file and not an app prefix are a real 404
// (not_found_handling "404-page", dist/404.html). Angular's hashed JS/CSS and
// `assets/` do not collide with Astro's `_astro/`.
//
// Run AFTER `astro build` (writes dist/) and the app build (writes browser/).
import { access, cp, readFile, rename } from 'node:fs/promises';
import { basename } from 'node:path';

// landings/ sits one level under the monorepo root; nx writes the app build to
// <root>/dist/apps/work-app/browser.
const BROWSER = '../dist/apps/work-app/browser';
const DIST = './dist';

try {
  await access(`${BROWSER}/index.html`);
} catch {
  throw new Error(
    `App build not found at ${BROWSER}/index.html — run the app build first ` +
      `(pnpm run build:app).`,
  );
}

// Assemble exactly once per astro build: a second run would move the app shell
// over the landing home.
let home;
try {
  home = await readFile(`${DIST}/index.html`, 'utf8');
} catch {
  throw new Error(
    `Landing home not found at ${DIST}/index.html — run astro build first.`,
  );
}
if (home.includes('<work-root')) {
  throw new Error(
    `${DIST}/index.html is already the app shell — rerun astro build first.`,
  );
}

// `landing.html` is served at `/landing` (html_handling), the `/` rewrite
// target in public/_redirects; its canonical URL stays `/`. There is no root
// index.html after this: `/` is the rewrite, and unknown paths 404.
await rename(`${DIST}/index.html`, `${DIST}/landing.html`);

// Copy the app build into dist without any index.html (a nested one could
// shadow a landing page), then place the app shell where the proxies point.
await cp(BROWSER, DIST, {
  recursive: true,
  force: true,
  filter: (src) => basename(src) !== 'index.html',
});
await cp(`${BROWSER}/index.html`, `${DIST}/app-shell.html`, { force: true });

console.log(
  'Assembled Angular app into landing dist (app shell: dist/app-shell.html, ' +
    'landing home: dist/landing.html).',
);
