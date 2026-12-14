import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import {
  APP_SHELL_PATH,
  APP_SHELL_PREFIXES,
  LANDING_ALIASES,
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
  // No second, un-noindexed copy of the site on *.workers.dev; nothing
  // (deploy, smoke) uses that hostname.
  assert.equal(cfg.workers_dev, false);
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
  assert.equal(cfg.workers_dev, false);
  // Logs on (not traces), but never with query strings: legacy links carry
  // one-time auth codes (/sign-in-from-email-link?oobCode=..., /sso/callback?code=...).
  assert.equal(cfg.observability?.enabled, true);
  assert.equal(cfg.observability?.redact_query_string, true);
});

test('_redirects owns the landing root, legacy 301s, and app-shell proxies', () => {
  const rows = rules();
  // The landing rewrite is exact, to the html_handling URL (not
  // /landing.html, which answers 307 and would move the browser).
  assert.deepEqual(
    rows.find(([from]) => from === '/'),
    ['/', '/landing', '200'],
  );
  for (const p of ['/landing', '/landing/']) {
    assert.deepEqual(
      rows.find(([from]) => from === p),
      [p, '/', '301'],
      `${p} must 301 home in one hop`,
    );
  }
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

test('short aliases 301 once to a real landing page and never hit the app', () => {
  const rows = rules();
  const pages = landingPagePaths();
  const aliases = Object.entries(LANDING_ALIASES);
  assert.deepEqual(aliases.map(([alias]) => alias).sort(), [
    'agile',
    'pricing',
    'retro-formats',
    'retros',
    'standup-questions',
    'standups',
  ]);
  const declared = [
    ...read('..', 'apps', 'work-app', 'src', 'app', 'app.routes.ts').matchAll(
      /path:\s*'([^']*)'/g,
    ),
  ].map((m) => m[1].split('/')[0]);
  for (const [alias, target] of aliases) {
    assert.match(alias, /^[a-z][a-z0-9-]*$/, `alias ${alias} is one segment`);
    assert.match(target, /^\/en\/.+\/$/, `${alias} targets an /en/ page`);
    assert.ok(pages.includes(target), `${alias} -> ${target} is not a page`);
    for (const from of [`/${alias}`, `/${alias}/`]) {
      assert.deepEqual(
        rows.find(([f]) => f === from),
        [from, target, '301'],
        `${from} must 301 to ${target}`,
      );
    }
    // An alias must never be (or later become) an app route or a legacy path.
    assert.ok(
      !APP_SHELL_PREFIXES.includes(alias),
      `/${alias} is an app prefix`,
    );
    assert.ok(!declared.includes(alias), `/${alias} is a work-app route`);
    assert.ok(!LEGACY_LANDING_PATHS.includes(alias), `/${alias} is legacy`);
    assert.ok(
      !pages.some((page) => page.split('/')[1] === alias),
      `/${alias} shadows a landing page`,
    );
  }
  // The agile pages exist where the aliases and the nav point.
  for (const page of [
    '/en/agile/',
    '/en/agile/daily-standup/',
    '/en/agile/retrospective/',
    '/en/pricing/',
  ]) {
    assert.ok(pages.includes(page), `${page} missing`);
  }
});

test('app-shell prefixes cover the routes declared in work-app', () => {
  const routing = read('..', 'apps', 'work-app', 'src', 'app', 'app.routes.ts');
  const declared = [...routing.matchAll(/path:\s*'([^']*)'/g)].map((m) => m[1]);
  assert.ok(declared.includes('main'), 'the signed-in home is /main');
  assert.ok(declared.includes('**'), 'unknown app paths fall back to /main');
  for (const path of declared) {
    // '' is the root redirect; '**' is the in-app fallback, not a URL prefix.
    if (!path || path === '**') continue;
    const prefix = path.split('/')[0];
    assert.ok(
      APP_SHELL_PREFIXES.includes(prefix),
      `/${path} is not proxied to the app shell`,
    );
  }
  // @sneat/auth-ui's authRoutes are not string literals in that file; the
  // work-app spec (app.routes.spec.ts) checks the real list against
  // APP_SHELL_PREFIXES.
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

// Runs the real scripts/assemble-app.mjs against a throwaway fixture laid out
// like the monorepo: <tmp>/dist/apps/work-app/browser (the app build) and
// <tmp>/landings/dist (the Astro build). The script resolves both relative to
// its working directory, so cwd = <tmp>/landings keeps it inside the fixture.
test('assemble moves the landing and writes the shell beside it', () => {
  const tmp = mkdtempSync(join(tmpdir(), 'sneat-work-assemble-'));
  const write = (path, body) => {
    mkdirSync(dirname(join(tmp, path)), { recursive: true });
    writeFileSync(join(tmp, path), body);
  };
  const fixture = (path) => readFileSync(join(tmp, path), 'utf8');
  const has = (path) => existsSync(join(tmp, path));
  const assemble = () =>
    spawnSync(process.execPath, [join(root, 'scripts', 'assemble-app.mjs')], {
      cwd: join(tmp, 'landings'),
      encoding: 'utf8',
    });
  const shell = '<html><body><work-root></work-root></body></html>';
  const landing = '<html><body><section id="modules"></section></body></html>';
  try {
    write('dist/apps/work-app/browser/index.html', shell);
    write('dist/apps/work-app/browser/main-ABC123.js', 'console.log(1)');
    write('dist/apps/work-app/browser/assets/i18n/index.html', 'nested');
    write('landings/dist/index.html', landing);
    write('landings/dist/en/team/index.html', 'team page');
    write('landings/dist/_redirects', '/ /landing 200');

    const run = assemble();
    assert.equal(run.status, 0, run.stderr);
    assert.equal(fixture('landings/dist/landing.html'), landing);
    assert.equal(fixture('landings/dist/app-shell.html'), shell);
    assert.equal(has('landings/dist/index.html'), false, 'no root index.html');
    assert.equal(fixture('landings/dist/main-ABC123.js'), 'console.log(1)');
    // Landing pages are kept; the app's own index.html files are never copied.
    assert.equal(fixture('landings/dist/en/team/index.html'), 'team page');
    assert.equal(fixture('landings/dist/_redirects'), '/ /landing 200');
    assert.equal(has('landings/dist/assets/i18n/index.html'), false);

    // A second run has no landing home to move: it fails rather than move
    // something else over landing.html.
    const again = assemble();
    assert.notEqual(again.status, 0);
    assert.match(again.stderr, /Landing home not found/);
    assert.equal(fixture('landings/dist/landing.html'), landing);

    // An app shell where the landing home should be is refused too.
    write('landings/dist/index.html', shell);
    const shellAsHome = assemble();
    assert.notEqual(shellAsHome.status, 0);
    assert.match(shellAsHome.stderr, /already the app shell/);

    // Without the app build it fails before touching dist/.
    rmSync(join(tmp, 'dist'), { recursive: true });
    write('landings/dist/index.html', landing);
    const noApp = assemble();
    assert.notEqual(noApp.status, 0);
    assert.match(noApp.stderr, /App build not found/);
    assert.equal(fixture('landings/dist/index.html'), landing);
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }
});

// Every source file under src/ (walked, so a new page or component is covered
// without editing this test) plus the public text files that carry links.
const linkSourceFiles = () => {
  const out = [];
  const walk = (dir) => {
    for (const entry of readdirSync(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name);
      if (entry.isDirectory()) walk(full);
      else if (/\.(astro|ts|mjs|js|md|mdx|html|css)$/.test(entry.name))
        out.push(full);
    }
  };
  walk(join(root, 'src'));
  out.push(join(root, 'public', 'llms.txt'));
  return out;
};

const escapeRegExp = (s) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

// A link to a legacy landing path, root-relative or absolute on sneat.work.
// Matches the path only when it ends there (quote, `/`+quote, `?`, `#`,
// whitespace, `)` or end of text), so /en/<page>/ and longer paths that merely
// start with it never trip it.
const legacyLinkPatterns = (page) => {
  const end = `\\/?(?=["'\`?#\\s)<]|$)`;
  const p = escapeRegExp(page);
  return [
    new RegExp(`https?://(?:www\\.)?sneat\\.work/${p}${end}`, 'm'),
    new RegExp(`["'\`(]/${p}${end}`, 'm'),
  ];
};

test('legacy-link check catches root-relative and absolute links only', () => {
  const [abs, rel] = legacyLinkPatterns('about/tech-stack');
  assert.match('const url = "https://sneat.work/about/tech-stack/";', abs);
  assert.match('see https://sneat.work/about/tech-stack', abs);
  assert.match('<a href="/about/tech-stack">', rel);
  assert.match("href: '/about/tech-stack/'", rel);
  assert.doesNotMatch(
    'const url = "https://sneat.work/en/about/tech-stack/";',
    abs,
  );
  assert.doesNotMatch('<a href="/en/about/tech-stack/">', rel);
  const [teamAbs, teamRel] = legacyLinkPatterns('team');
  assert.doesNotMatch('<a href="/teams/">', teamRel);
  assert.doesNotMatch('https://sneat.work/teamwork', teamAbs);
});

test('landing links point at /en/ pages and the same-origin app', () => {
  const files = linkSourceFiles();
  assert.ok(
    files.some((f) =>
      f.endsWith(join('en', 'about', 'tech-stack', 'index.astro')),
    ),
    'the src/ walk must reach nested pages',
  );
  for (const file of files) {
    const text = readFileSync(file, 'utf8');
    const name = file.slice(root.length);
    assert.doesNotMatch(
      text,
      /app\.sneat\.work/,
      `${name} links app.sneat.work`,
    );
    // Link the /en/ page itself: legacy paths and short aliases both cost a
    // 301 hop.
    for (const page of [
      ...LEGACY_LANDING_PATHS,
      ...Object.keys(LANDING_ALIASES),
    ]) {
      for (const pattern of legacyLinkPatterns(page)) {
        assert.doesNotMatch(
          text,
          pattern,
          `${name} links /${page}, a redirect (link its /en/ page)`,
        );
      }
    }
  }
});

// src/data/pricing.ts exports the shared plan terms. Node strips types on
// import, so the test reads the same values the pages render.
test('pricing data: EUR only, VAT included, savings add up', async () => {
  const pricing = await import('../src/data/pricing.ts');
  assert.equal(pricing.CURRENCY, 'EUR');
  assert.equal(pricing.CURRENCY_SYMBOL, '€');
  assert.match(pricing.VAT_LINE, /include VAT/);
  assert.equal(pricing.PRO_MONTHLY, 11);
  assert.equal(pricing.PRO_YEARLY, 99);
  assert.equal(pricing.PRO_YEARLY_SAVING_PERCENT, 25);
  assert.equal(pricing.BUSINESS_MONTHLY_PER_TEAM, 33);
  assert.equal(pricing.BUSINESS_YEARLY_PER_TEAM, 330);
  assert.equal(pricing.BUSINESS_YEARLY_MONTHS, 10);
  assert.equal(pricing.FREE_TEAM_CAP, 9);
  assert.equal(pricing.BUSINESS_AVAILABLE, false);
  assert.deepEqual(
    pricing.PLANS.map((plan) => plan.id),
    ['free', 'pro', 'business'],
  );
  // Nothing can be bought yet: no checkout link anywhere.
  assert.equal(pricing.CTA.free.href, '/main');
  assert.equal(pricing.CTA.pro.href, '/my/plan');
  assert.match(pricing.CTA.pro.note, /upgrades aren't available yet/);
  assert.match(
    read('src', 'pages', 'en', 'pricing.astro'),
    /href=\{CTA\.pro\.href\}/,
  );
  assert.match(pricing.CTA.business.href, /^mailto:support@sneat\.co\?/);
  // Every FAQ entry is plain text, so it can feed FAQPage JSON-LD as is.
  assert.ok(pricing.FAQS.length > 0);
  for (const faq of pricing.FAQS) {
    assert.doesNotMatch(faq.q, /[<>]/, faq.q);
    assert.doesNotMatch(faq.a, /[<>]/, faq.q);
  }
  // The 15-person example's arithmetic follows the cap.
  const big = pricing.EXAMPLES.find((e) => /-person team/.test(e.who));
  const size = Number(/(\d+)-person/.exec(big.who)[1]);
  const pro = size - pricing.FREE_TEAM_CAP;
  assert.ok(big.situation.includes(`All ${size} members want to post`));
  assert.ok(big.detail.includes(`All ${size} will be able to join and read`));
  assert.ok(
    big.detail.includes(
      `other ${pro} will need Pro to post at €${pricing.PRO_MONTHLY} each per month (€${pro * pricing.PRO_MONTHLY} in total)`,
    ),
  );
  // llms.txt is static; its numbers must match the data file.
  const llms = read('public', 'llms.txt');
  for (const amount of [
    pricing.PRO_MONTHLY,
    pricing.PRO_YEARLY,
    pricing.BUSINESS_MONTHLY_PER_TEAM,
    pricing.BUSINESS_YEARLY_PER_TEAM,
  ]) {
    assert.ok(llms.includes(`€${amount} `), `llms.txt lacks €${amount}`);
  }
  assert.ok(llms.includes(`first ${pricing.FREE_TEAM_CAP} Free members to join`));
  assert.ok(llms.includes(pricing.FREE_ROLLOUT));
  assert.ok(llms.includes("If you're number 10 or later, you'll still be able to join and read"));
  assert.ok(llms.includes('https://sneat.work/en/pricing/'));
  // Founder 2026-12-11: Free is one team, not one active space a month, and
  // joining a second team is not free. No copy may say otherwise.
  assert.equal(pricing.FREE_TEAMS, 1);
  assert.equal('FREE_WINDOW' in pricing, false);
  // Business's active-team answer legitimately says "during the calendar
  // month"; it is the only place a month may define what counts.
  const activeTeam = pricing.FAQS.find((f) => /active team/i.test(f.q));
  assert.match(activeTeam.a, /during the calendar month/);
  const copy = [
    JSON.stringify(pricing).replace(
      JSON.stringify(activeTeam.a).slice(1, -1),
      '',
    ),
    ...linkSourceFiles()
      .filter((f) => !f.endsWith(join('data', 'pricing.ts')))
      .map((f) => readFileSync(f, 'utf8')),
  ].join('\n');
  for (const pattern of [
    /joining (spaces )?is (always )?free/i,
    /free to join/i,
    /join any number of (spaces|teams)/i,
    /\b(per|each|a|every) (calendar )?month: a company/i,
    /(per|each|every) calendar month/i,
    /one (work space|team) (a|per) month/i,
  ]) {
    assert.doesNotMatch(copy, pattern);
  }
});

test('planned Free limits allow a tenth member to join and read while the first nine keep posting', async () => {
  const pricing = await import('../src/data/pricing.ts');
  const free = pricing.PLANS.find((plan) => plan.id === 'free');
  const points = free.points.join(' ');
  for (const summary of [points, pricing.FREE_AGILE_SUMMARY]) {
    assert.match(summary, /first 9 Free members to join( one team)? will be able to post standups/i);
    assert.match(summary, /take part in retros/);
  }
  assert.match(points, /edit lists and tasks/);
  assert.match(points, /If you're number 10 or later, you'll still be able to join and read/);
  assert.match(points, /You'll need Pro to post or edit/);
  assert.match(points, /Pro members won't take a Free place/);
  const faq = pricing.FAQS.find((entry) =>
    /already has 9 Free members/.test(entry.q),
  );
  assert.match(faq.a, /Under the planned rules, you will be able to join and read/);
  assert.match(faq.a, /will need Pro to post standups/);
  assert.match(faq.a, /leaves or goes Pro, the next Free member in join order/);

  // Catch stale templates, metadata and the static summary as well as pricing.ts.
  const admissionCap =
    /up to (?:9|nine|\$?\{FREE_TEAM_CAP\}) (?:Free )?members|pay only when .*team grows past/i;
  assert.match('one team of up to ${FREE_TEAM_CAP} members', admissionCap);
  assert.match('up to 9 Free members', admissionCap);
  for (const file of linkSourceFiles()) {
    assert.doesNotMatch(readFileSync(file, 'utf8'), admissionCap, file);
  }
});

test('pricing and search copy tie future limits to Pro availability', async () => {
  const pricing = await import('../src/data/pricing.ts');
  assert.match(pricing.FREE_ROLLOUT, /planned Free limits are not in effect/);
  assert.match(pricing.FREE_ROLLOUT, /only when Personal Pro is available/);
  assert.match(pricing.FREE_AGILE_SUMMARY, /^When Personal Pro launches/);
  for (const page of ['pricing.astro', 'team.astro']) {
    assert.match(read('src', 'pages', 'en', page), /\{FREE_ROLLOUT\}/);
  }
  assert.match(
    read('src', 'pages', 'en', 'pricing.astro'),
    /description=.*Free limits are planned for the Personal Pro launch/,
  );
  for (const sample of [
    JSON.stringify(pricing),
    ...linkSourceFiles()
      .filter((file) => !file.endsWith(join('data', 'pricing.ts')))
      .map((file) => readFileSync(file, 'utf8')),
  ]) {
    assert.doesNotMatch(
      sample,
      /first 9 Free members to join( one team)? can post|(?:you|they) need Pro to post|Ben needs Pro|Free covers one team/i,
    );
  }
});

const nonEuroPrice = /(?:\$|£)\s?\d|\b(?:USD|GBP)\s*\d|\d\s*(?:USD|GBP)\b/i;

test('non-euro price check catches $, £, USD and GBP only', () => {
  for (const bad of ['$9', 'US$ 9', '£9', 'USD 11', '11 USD', 'GBP11', '11gbp'])
    assert.match(bad, nonEuroPrice, bad);
  for (const ok of ['€11', '${amount}', '`${eur(PRO_MONTHLY)}`', 'USDA', 'v2 GBPS'])
    assert.doesNotMatch(ok, nonEuroPrice, ok);
});

test('no non-euro prices in landing sources', () => {
  for (const file of linkSourceFiles()) {
    const text = readFileSync(file, 'utf8');
    assert.doesNotMatch(
      text,
      nonEuroPrice,
      `${file.slice(root.length)} shows a non-euro price (EUR only)`,
    );
  }
});

test('pricing copy never lets Free members do company-level teamwork for free', async () => {
  // Founder 2026-12-11, R26: Free = one active space. Company-level teamwork
  // is a second active space: Free members who post there need Pro.
  const offending = (text) =>
    text
      .split(/(?<=[.!?])\s+/)
      .filter(
        (s) => /becomes an active space on Business/i.test(s) && !/\bPro\b/.test(s),
      );
  // The scan itself works: it flags the old sentence and passes the new one.
  assert.equal(
    offending(
      'If people run standups at company level, the company space becomes an active space on Business, and the cap of 9 Free members applies there too.',
    ).length,
    1,
  );
  assert.equal(
    offending('The space becomes an active space on Business; Free members need Pro.')
      .length,
    0,
  );
  for (const f of linkSourceFiles()) {
    assert.deepEqual(offending(readFileSync(f, 'utf8')), [], f);
  }
  // Structural checks on the data the page renders.
  const pricing = await import('../src/data/pricing.ts');
  const faq = pricing.FAQS.find((q) => /hundreds of members/i.test(q.q));
  assert.match(faq.a, /will never count/);
  assert.match(faq.a, /second active space/);
  assert.match(faq.a, /Free members who post there will need Pro/);
  assert.match(faq.a, /When Business launches, the company can cover that space/);
  const free = pricing.PLANS.find((p) => p.id === 'free');
  const points = free.points.join('\n');
  assert.doesNotMatch(points, /any space you collaborate in/);
  assert.doesNotMatch(points, /all included/);
  assert.match(points, /in one team/);
});
