// Merge the Angular app build into the landing `dist/` to produce the single
// distribution the Cloudflare Worker serves.
//
// The app is root-mounted and its `index.html` is the SPA shell, which the
// static-assets SPA fallback (`not_found_handling: single-page-application`)
// serves for every unknown path (app deep links). So the app owns
// `dist/index.html`, and the Astro landing home moves to `dist/landing.html`;
// worker.js serves it for `/` on sneat.work (the only Worker-handled path).
// Angular's hashed JS/CSS and `assets/` do not collide with Astro's `_astro/`.
//
// Run AFTER `astro build` (writes dist/) and the app build (writes browser/).
import { cp, access, rename } from 'node:fs/promises';
import { sep } from 'node:path';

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

// The landing home becomes landing.html before the app shell takes index.html.
await rename(`${DIST}/index.html`, `${DIST}/landing.html`);

await cp(BROWSER, DIST, { recursive: true, force: true });

console.log(
  'Assembled Angular app into landing dist (app shell: dist/index.html, landing home: dist/landing.html).',
);
