// Serves a miniature dist/ with the real public/_redirects + public/_headers
// through `wrangler dev --local` (the same static-assets engine Cloudflare
// runs) and asserts the sneat.work routing model end to end: landing at `/`,
// /en/ pages, legacy 301s with the query kept, app prefixes -> app shell with
// noindex, and real 404s for everything else.
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { cp, mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const wranglerBin = join(
  root,
  'node_modules',
  'wrangler',
  'bin',
  'wrangler.js',
);

async function waitForServer(url, child) {
  const started = Date.now();
  let lastError = 'not started';
  while (Date.now() - started < 30_000) {
    if (child.exitCode != null) {
      throw new Error(
        `wrangler exited ${child.exitCode} before ready: ${lastError}`,
      );
    }
    try {
      const res = await fetch(url);
      await res.arrayBuffer();
      return;
    } catch (error) {
      lastError = error instanceof Error ? error.message : String(error);
      await new Promise((resolve) => setTimeout(resolve, 200));
    }
  }
  throw new Error(`wrangler did not listen: ${lastError}`);
}

const page = (body, head = '') =>
  `<!doctype html><html lang="en"><head>${head}</head><body>${body}</body></html>`;

test(
  'sneat.work: landing, /en/ pages, legacy 301s, app shell and 404s',
  { timeout: 60_000 },
  async () => {
    const dir = await mkdtemp(join(tmpdir(), 'sneat-work-routing-'));
    const dist = join(dir, 'dist');
    const port = 20000 + (process.pid % 20000);
    const base = `http://127.0.0.1:${port}`;
    let child;
    try {
      for (const p of [
        'team',
        'flow',
        'privacy',
        'about/tech-stack',
        'agile',
        'agile/daily-standup',
        'agile/retrospective',
        'pricing',
      ]) {
        await mkdir(join(dist, 'en', p), { recursive: true });
        await writeFile(
          join(dist, 'en', p, 'index.html'),
          page(`<h1>${p} page</h1>`),
        );
      }
      await mkdir(join(dist, 'assets'), { recursive: true });
      await cp(join(root, 'public', '_redirects'), join(dist, '_redirects'));
      await cp(join(root, 'public', '_headers'), join(dist, '_headers'));
      await writeFile(
        join(dist, 'landing.html'),
        page('<section id="modules"></section>'),
      );
      await writeFile(
        join(dist, 'app-shell.html'),
        page(
          '<work-root></work-root>',
          '<meta name="robots" content="noindex" />',
        ),
      );
      await writeFile(
        join(dist, '404.html'),
        page(
          '<h1>This page does not exist</h1>',
          '<meta name="robots" content="noindex" />',
        ),
      );
      await writeFile(join(dist, 'assets', 'keep.js'), 'console.log("keep")');
      await writeFile(
        join(dir, 'wrangler.jsonc'),
        JSON.stringify({
          name: 'sneat-work-routing-test',
          compatibility_date: '2026-06-23',
          assets: { directory: './dist', not_found_handling: '404-page' },
        }),
      );

      child = spawn(
        process.execPath,
        [
          wranglerBin,
          'dev',
          '--config',
          join(dir, 'wrangler.jsonc'),
          '--local',
          '--port',
          String(port),
          '--ip',
          '127.0.0.1',
          '--log-level',
          'error',
        ],
        {
          cwd: dir,
          env: { ...process.env, CI: 'true', WRANGLER_SEND_METRICS: 'false' },
          stdio: ['ignore', 'pipe', 'pipe'],
        },
      );
      let logs = '';
      child.stdout?.on('data', (chunk) => (logs += chunk));
      child.stderr?.on('data', (chunk) => (logs += chunk));
      try {
        await waitForServer(`${base}/`, child);
      } catch (error) {
        throw new Error(`${error.message}\n${logs}`, { cause: error });
      }

      const get = async (path) => {
        const res = await fetch(base + path, { redirect: 'manual' });
        const body = await res.text();
        return { status: res.status, body, headers: res.headers };
      };

      for (const path of ['/', '/?utm_source=x']) {
        const home = await get(path);
        assert.equal(home.status, 200, path);
        assert.match(home.body, /id="modules"/, path);
        assert.doesNotMatch(home.body, /work-root/, path);
      }

      for (const path of ['/landing', '/landing/']) {
        const landing = await get(path);
        assert.equal(landing.status, 301, path);
        assert.equal(landing.headers.get('location'), '/', path);
      }

      for (const p of [
        'team',
        'flow',
        'privacy',
        'about/tech-stack',
        'agile',
        'agile/daily-standup',
        'agile/retrospective',
        'pricing',
      ]) {
        const res = await get(`/en/${p}/`);
        assert.equal(res.status, 200, p);
        assert.match(res.body, new RegExp(`${p} page`));
        assert.equal(res.headers.get('x-robots-tag'), null, p);
      }

      // Legacy landing paths and short aliases: one 301 hop to /en/, query
      // string preserved.
      for (const [from, to] of [
        ['/team', '/en/team/'],
        ['/team/', '/en/team/'],
        ['/team/?ref=x&b=2', '/en/team/?ref=x&b=2'],
        ['/flow?utm=1', '/en/flow/?utm=1'],
        ['/privacy/', '/en/privacy/'],
        ['/about/tech-stack', '/en/about/tech-stack/'],
        ['/en/', '/'],
        ['/en', '/'],
        // Short aliases: one hop, query kept.
        ['/agile', '/en/agile/'],
        ['/agile/', '/en/agile/'],
        ['/standups', '/en/agile/daily-standup/'],
        ['/standups/?utm_source=x', '/en/agile/daily-standup/?utm_source=x'],
        ['/retros', '/en/agile/retrospective/'],
        ['/retros/', '/en/agile/retrospective/'],
        ['/pricing', '/en/pricing/'],
        ['/pricing/', '/en/pricing/'],
        ['/pricing?utm_source=x', '/en/pricing/?utm_source=x'],
      ]) {
        const res = await get(from);
        assert.equal(res.status, 301, from);
        const loc = new URL(res.headers.get('location'), base);
        assert.equal(loc.pathname + loc.search, to, from);
      }

      const asset = await get('/assets/keep.js');
      assert.equal(asset.status, 200);

      for (const path of [
        '/main',
        '/main?x=1',
        '/space/team/x',
        '/space/company/acme/lists',
        '/my',
        '/my/plan',
        '/signed-out',
        '/login',
        '/login/',
        '/sign-in-from-email-link',
        '/sso/callback',
        '/spaces/abc/settings/sso',
      ]) {
        const res = await get(path);
        assert.equal(res.status, 200, path);
        assert.match(res.body, /work-root/, path);
        assert.match(res.headers.get('x-robots-tag') || '', /noindex/, path);
      }

      for (const path of [
        '/this-page-is-not-real',
        '/en/definitely-not-a-page',
        '/assets/missing-chunk.js',
        '/about/',
      ]) {
        const res = await get(path);
        assert.equal(res.status, 404, path);
        assert.match(res.body, /This page does not exist/, path);
        assert.doesNotMatch(res.body, /work-root/, path);
      }
    } finally {
      if (child && child.exitCode == null) {
        child.kill('SIGTERM');
        await new Promise((resolve) => child.once('exit', resolve));
      }
      await rm(dir, { recursive: true, force: true });
    }
  },
);
