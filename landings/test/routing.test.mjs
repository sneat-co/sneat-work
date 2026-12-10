import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import {
  APP_SHELL_PATH,
  APP_SHELL_PREFIXES,
  LEGACY_LANDING_PATHS,
} from '../app-shell-routes.mjs';

const root = fileURLToPath(new URL('..', import.meta.url));
const read = (...parts) => readFileSync(join(root, ...parts), 'utf8');

// public/_redirects as [from, to, status] rows, comments and blanks dropped.
const rules = () =>
  read('public', '_redirects')
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line && !line.startsWith('#'))
    .map((line) => line.split(/\s+/));

const jsonc = (...parts) =>
  JSON.parse(
    read(...parts)
      .replace(/^\s*\/\/.*$/gm, '')
      .replace(/,\s*([}\]])/g, '$1'),
  );

// Astro page files -> the URL paths they are served at.
const landingPagePaths = () => {
  const pages = join(root, 'src', 'pages');
  const out = [];
  const walk = (dir, prefix) => {
    for (const name of readdirSync(dir, { withFileTypes: true })) {
      if (name.isDirectory())
        walk(join(dir, name.name), `${prefix}${name.name}/`);
      else if (name.name.endsWith('.astro')) {
        const base = name.name.replace(/\.astro$/, '');
        out.push(base === 'index' ? prefix : `${prefix}${base}/`);
      }
    }
  };
  walk(pages, '/');
  return out;
};

test('sneat.work is assets-only and unknown paths are a real 404', () => {
  const cfg = jsonc('wrangler.jsonc');
  assert.equal(cfg.main, undefined, 'no Worker script: every request is free');
  assert.equal(cfg.assets.binding, undefined);
  assert.equal(cfg.assets.run_worker_first, undefined);
  assert.equal(cfg.assets.not_found_handling, '404-page');
  // app.sneat.work belongs to the redirect Worker, never to this deployment.
  assert.deepEqual(
    cfg.routes.map((route) => route.pattern),
    ['sneat.work'],
  );
  assert.equal(existsSync(join(root, 'worker.js')), false);
  assert.equal(existsSync(join(root, 'src', 'pages', '404.astro')), true);
});

test('app.sneat.work is only a custom domain of the redirect Worker', () => {
  const cfg = jsonc('redirect-worker', 'wrangler.jsonc');
  assert.equal(cfg.main, 'worker.js');
  assert.equal(cfg.assets, undefined);
  assert.deepEqual(
    cfg.routes.map((route) => [route.pattern, route.custom_domain]),
    [['app.sneat.work', true]],
  );
  assert.notEqual(cfg.name, jsonc('wrangler.jsonc').name);
});

test('_redirects owns the landing root, legacy 301s, and app-shell proxies', () => {
  const rows = rules();
  // The landing rewrite is exact, to the html_handling URL (not
  // /landing.html, which answers 307 and would move the browser).
  assert.deepEqual(
    rows.find(([from]) => from === '/'),
    ['/', '/landing', '200'],
  );
  assert.deepEqual(
    rows.find(([from]) => from === '/landing'),
    ['/landing', '/', '301'],
  );
  for (const p of ['/en', '/en/']) {
    assert.deepEqual(
      rows.find(([from]) => from === p),
      [p, '/', '301'],
    );
  }
  for (const page of LEGACY_LANDING_PATHS) {
    for (const from of [`/${page}`, `/${page}/`]) {
      assert.deepEqual(
        rows.find(([f]) => f === from),
        [from, `/en/${page}/`, '301'],
        `legacy ${from} must 301 to /en/${page}/`,
      );
    }
  }
  for (const prefix of APP_SHELL_PREFIXES) {
    assert.deepEqual(
      rows.find(([from]) => from === `/${prefix}`),
      [`/${prefix}`, APP_SHELL_PATH, '200'],
      `missing exact proxy for /${prefix}`,
    );
    assert.deepEqual(
      rows.find(([from]) => from === `/${prefix}/*`),
      [`/${prefix}/*`, APP_SHELL_PATH, '200'],
      `missing splat proxy for /${prefix}/*`,
    );
  }
  // Nothing but 200 rewrites and 301s. The only splats are the app prefixes —
  // never a catch-all that would swallow marketing pages.
  const allowedSplats = new Set(APP_SHELL_PREFIXES.map((p) => `/${p}/*`));
  for (const [from, to, status] of rows) {
    assert.ok(['200', '301'].includes(status), `${from} status ${status}`);
    if (from.includes('*')) {
      assert.ok(allowedSplats.has(from), `unexpected splat ${from}`);
    }
    if (status === '200' && from !== '/') {
      assert.equal(to, APP_SHELL_PATH, `${from} must proxy to the app shell`);
    }
  }
  assert.equal(
    rows.some(([from]) => from === '/*' || from === '*'),
    false,
  );
});

test('no redirect or app prefix shadows a landing page', () => {
  const pages = landingPagePaths();
  assert.ok(pages.includes('/en/team/'), pages.join(','));
  assert.ok(pages.includes('/en/about/tech-stack/'), pages.join(','));
  const fromPaths = rules().map(([from]) => from);
  for (const page of pages) {
    if (page === '/' || page === '/404/') continue;
    const bare = page.replace(/\/$/, '');
    assert.ok(
      !fromPaths.includes(page) && !fromPaths.includes(bare),
      `a _redirects rule shadows the landing page ${page}`,
    );
    const first = page.split('/')[1];
    assert.ok(
      !APP_SHELL_PREFIXES.includes(first),
      `app prefix /${first} shadows the landing page ${page}`,
    );
  }
  // Every landing page except the home lives under a locale.
  for (const page of pages) {
    if (page === '/' || page === '/404/') continue;
    assert.match(page, /^\/en\//, `${page} must live under /en/`);
  }
});

test('app-shell prefixes cover the routes declared in work-app', () => {
  const routing = read('..', 'apps', 'work-app', 'src', 'app', 'app.routes.ts');
  const declared = [...routing.matchAll(/path:\s*'([^']*)'/g)].map((m) => m[1]);
  assert.ok(declared.includes('main'), 'the signed-in home is /main');
  for (const path of declared) {
    if (!path) continue;
    const prefix = path.split('/')[0];
    assert.ok(
      APP_SHELL_PREFIXES.includes(prefix),
      `/${path} is not proxied to the app shell`,
    );
  }
  // Not string literals in that file: @sneat/auth-ui authRoutes.
  for (const prefix of [
    'login',
    'sign-in-from-email-link',
    'sso',
    'spaces',
    'space',
  ]) {
    assert.ok(APP_SHELL_PREFIXES.includes(prefix), prefix);
  }
});

test('_headers noindex the app shell and do not disallow crawlers', () => {
  const headers = read('public', '_headers');
  for (const prefix of APP_SHELL_PREFIXES) {
    assert.match(headers, new RegExp(`^/${prefix}$`, 'm'), `/${prefix}`);
    assert.match(headers, new RegExp(`^/${prefix}/\\*$`, 'm'), `/${prefix}/*`);
  }
  assert.match(headers, /^\/app-shell$/m);
  assert.match(headers, /^\/app-shell\.html$/m);
  for (const block of headers.split(/\n\s*\n/)) {
    const lines = block
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line && !line.startsWith('#'));
    if (!lines.length) continue;
    assert.match(
      block,
      /X-Robots-Tag:\s*noindex\s*$/m,
      `header block missing noindex:\n${block}`,
    );
  }
  const robots = read('public', 'robots.txt');
  assert.match(robots, /^Allow: \/$/m);
  assert.doesNotMatch(robots, /^Disallow:/m);
  const shell = read('..', 'apps', 'work-app', 'src', 'index.html');
  assert.match(shell, /<meta\s+name="robots"\s+content="noindex"\s*\/>/);
  assert.match(shell, /<title>Sneat Work<\/title>/);
});

test('assemble moves the landing and writes the shell beside it', () => {
  const assemble = read('scripts', 'assemble-app.mjs');
  assert.match(
    assemble,
    /rename\(`\$\{DIST\}\/index\.html`, `\$\{DIST\}\/landing\.html`\)/,
  );
  assert.match(
    assemble,
    /cp\(`\$\{BROWSER\}\/index\.html`, `\$\{DIST\}\/app-shell\.html`/,
  );
  assert.doesNotMatch(
    assemble,
    /cp\(`\$\{BROWSER\}\/index\.html`, `\$\{DIST\}\/index\.html`/,
  );
});

test('landing links point at /en/ pages and the same-origin app', () => {
  const files = [
    ['src', 'components', 'Header.astro'],
    ['src', 'components', 'Footer.astro'],
    ['src', 'layouts', 'BaseLayout.astro'],
    ['src', 'pages', 'index.astro'],
    ['src', 'pages', 'en', 'team.astro'],
    ['src', 'pages', 'en', 'flow.astro'],
    ['src', 'pages', 'en', 'privacy.astro'],
    ['public', 'llms.txt'],
  ];
  for (const f of files) {
    const text = read(...f);
    assert.doesNotMatch(
      text,
      /app\.sneat\.work/,
      `${f.join('/')} links app.sneat.work`,
    );
    for (const page of LEGACY_LANDING_PATHS) {
      assert.doesNotMatch(
        text,
        new RegExp(`(href=|href: )["']/${page}/?["']`),
        `${f.join('/')} links the legacy /${page}`,
      );
    }
  }
});
