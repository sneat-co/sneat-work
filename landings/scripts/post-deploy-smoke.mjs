// Post-deploy smoke test for sneat.work routing (backstage ADR 0001 model,
// public/_redirects). Asserts both halves render — the static Astro LANDING
// and the root-mounted Angular APP shell — that legacy landing paths 301 to
// /en/, and that app.sneat.work 301s to the same path on sneat.work. A broken
// deploy (blank page, 404, wrong half served, lost redirect) fails here.
//
// Fetch-only (no browser). The Firebase-emulator guard is the separate
// Playwright smoke at ../scripts/post-deploy-smoke.mjs (repo root).
//
// Usage: node scripts/post-deploy-smoke.mjs [baseUrl] [legacyAppUrl]
//   baseUrl      defaults to https://sneat.work
//   legacyAppUrl defaults to https://app.sneat.work ("-" skips that check)

const base = (process.argv[2] || 'https://sneat.work').replace(/\/$/, '');
const legacyApp = (process.argv[3] || 'https://app.sneat.work').replace(
  /\/$/,
  '',
);

const failures = [];
const check = (cond, msg) => {
  if (!cond) failures.push(msg);
};

async function get(url, redirect = 'follow') {
  let res;
  let body;
  try {
    // A stalled connection (DNS/TLS while the edge propagates) fails fast
    // and is retried instead of hanging the job; covers the body read too.
    res = await fetch(url, { redirect, signal: AbortSignal.timeout(15_000) });
    body = await res.text();
  } catch (error) {
    // A network error (DNS, reset, TLS while the edge propagates) fails this
    // attempt like any other check; the retry loop below runs it again.
    throw new Error(
      `GET ${url} threw: ${error instanceof Error ? error.message : error}`,
      { cause: error },
    );
  }
  return { status: res.status, body, res };
}

/** First Angular JS file the shell references, resolved like a browser. */
function firstShellScript(shellUrl, html) {
  const baseHref = /<base\s+href="([^"]*)"/i.exec(html)?.[1] ?? '/';
  const src =
    /<script\b[^>]*\bsrc="([^"]+\.js)"/i.exec(html)?.[1] ??
    /<link\b[^>]*rel="modulepreload"[^>]*href="([^"]+\.js)"/i.exec(html)?.[1];
  return src ? new URL(src, new URL(baseHref, shellUrl)).href : undefined;
}

const isAppShell = (b) => /<work-root>/.test(b);
// The landing home's module grid anchor; structural, not copy.
const isLanding = (b) => /id="modules"/.test(b) && !isAppShell(b);

async function runChecks() {
  console.log(`Smoke: ${base}`);

  // --- Landing home owns `/`, with or without a query string ---
  for (const path of ['/', '/?utm_source=smoke']) {
    const r = await get(base + path);
    check(r.status === 200, `GET ${path} → ${r.status}, want 200`);
    check(isLanding(r.body), `${path} should serve the landing home`);
    check(!isAppShell(r.body), `${path} must NOT serve the Angular app shell`);
  }

  // --- Landing pages live under /en/ ---
  for (const path of [
    '/en/team/',
    '/en/flow/',
    '/en/privacy/',
    '/en/about/tech-stack/',
    '/en/agile/',
    '/en/agile/daily-standup/',
    '/en/agile/retrospective/',
    '/en/pricing/',
  ]) {
    const r = await get(base + path, 'manual');
    check(r.status === 200, `GET ${path} → ${r.status}, want 200`);
    check(!isAppShell(r.body), `${path} must NOT serve the Angular app shell`);
  }

  // --- Legacy landing paths and short aliases 301 to /en/, query preserved ---
  for (const [from, to] of [
    ['/team/', '/en/team/'],
    ['/team', '/en/team/'],
    ['/flow/', '/en/flow/'],
    ['/privacy', '/en/privacy/'],
    ['/about/tech-stack/', '/en/about/tech-stack/'],
    ['/team/?ref=smoke', '/en/team/?ref=smoke'],
    ['/en/', '/'],
    ['/landing', '/'],
    ['/landing/', '/'],
    ['/agile', '/en/agile/'],
    ['/standups/', '/en/agile/daily-standup/'],
    ['/retros?ref=smoke', '/en/agile/retrospective/?ref=smoke'],
    ['/pricing', '/en/pricing/'],
    ['/pricing/?ref=smoke', '/en/pricing/?ref=smoke'],
  ]) {
    const r = await get(base + from, 'manual');
    const loc = r.res.headers.get('location') || '';
    const target = loc && new URL(loc, base + from);
    check(
      r.status === 301 && target && target.pathname + target.search === to,
      `GET ${from} → ${r.status} ${loc}, want 301 to ${to}`,
    );
  }

  // --- Application prefixes proxy to the shell (URL kept), noindex ---
  for (const path of [
    '/main',
    '/space/team/x',
    '/my',
    '/login',
    '/sign-in-from-email-link',
  ]) {
    const r = await get(base + path, 'manual');
    check(r.status === 200, `GET ${path} → ${r.status}, want 200`);
    check(isAppShell(r.body), `${path} should serve the Angular app shell`);
    const robots = r.res.headers.get('x-robots-tag') || '';
    check(
      /\bnoindex\b/i.test(robots),
      `${path} X-Robots-Tag is "${robots}", want noindex (public/_headers)`,
    );
  }

  // --- The shell's JS is served (a blank page otherwise) ---
  {
    const shell = await get(base + '/main', 'manual');
    const chunk = firstShellScript(base + '/main', shell.body);
    check(!!chunk, '/main HTML references no Angular JS chunk');
    if (chunk) {
      const r = await get(chunk, 'manual');
      const type = r.res.headers.get('content-type') || '';
      check(r.status === 200, `GET ${chunk} → ${r.status}, want 200`);
      check(
        /javascript/i.test(type) && !/^\s*</.test(r.body),
        `${chunk} should be JavaScript, got "${type}"`,
      );
    }
  }

  // --- Anything else is a real 404, not a soft 200 shell ---
  for (const path of [
    '/smoke-unlisted-route',
    '/en/definitely-not-a-page',
    '/assets/missing.js',
  ]) {
    const r = await get(base + path);
    check(r.status === 404, `GET ${path} → ${r.status}, want 404`);
    check(!isAppShell(r.body), `${path} must NOT serve the Angular app shell`);
  }

  for (const path of [
    '/robots.txt',
    '/sitemap-index.xml',
    '/llms.txt',
    '/favicon.svg',
  ]) {
    const r = await get(base + path);
    check(r.status === 200, `GET ${path} → ${r.status}, want 200`);
  }

  // --- app.sneat.work is a permanent redirect, same path + query ---
  if (legacyApp !== '-') {
    console.log(`Smoke: ${legacyApp} → ${base}`);
    for (const path of [
      '/space/team/x?q=1',
      '/',
      '/my',
      '/login?returnTo=%2Fmain',
    ]) {
      const r = await get(legacyApp + path, 'manual');
      const loc = r.res.headers.get('location');
      check(
        r.status === 301 && loc === base + path,
        `GET ${legacyApp}${path} → ${r.status} ${loc}, want 301 to ${base}${path}`,
      );
    }
  }
}

// A fresh deploy can take a moment to reach every edge location, so a failed
// pass is retried before the smoke fails the job.
const ATTEMPTS = Number(process.env.SMOKE_ATTEMPTS || 3);
const RETRY_DELAY_MS = Number(process.env.SMOKE_RETRY_DELAY_MS || 15_000);
for (let attempt = 1; attempt <= ATTEMPTS; attempt++) {
  failures.length = 0;
  try {
    await runChecks();
  } catch (error) {
    failures.push(error instanceof Error ? error.message : String(error));
  }
  if (!failures.length || attempt === ATTEMPTS) break;
  console.warn(
    `Attempt ${attempt}/${ATTEMPTS}: ${failures.length} failure(s); retrying in ${RETRY_DELAY_MS / 1000}s`,
  );
  await new Promise((resolve) => setTimeout(resolve, RETRY_DELAY_MS));
}

if (failures.length) {
  console.error(`\n❌ SMOKE FAILED (${failures.length}):`);
  failures.forEach((f) => console.error('   - ' + f));
  process.exit(1);
}
console.log(
  '✅ SMOKE PASSED: landing, app shell, legacy 301s and app.sneat.work redirect.',
);
