// Post-deploy smoke test: fail if sneat.work/login is not the working app (a
// non-200, no <work-root>, no sign-in UI), or if the live site is wired to the
// Firebase emulator instead of production. Catches the "127.0.0.1 refused to
// connect" class of bug (a dev/emulator bundle shipped to prod) before users do.
//
// Usage: node scripts/post-deploy-smoke.mjs [url]
//   url defaults to https://sneat.work (the app is root-mounted there; /login is
//   an app route). Routing checks: landings/scripts/post-deploy-smoke.mjs.
import { chromium } from '@playwright/test';

const url = process.argv[2] || 'https://sneat.work';
const loginUrl = url.replace(/\/$/, '') + '/login';

// Every step must succeed: a /login that is not a 200, an app shell that never
// renders <work-root>, or a login page without its sign-in buttons (broken JS
// bundle, wrong file served) fails the smoke instead of passing vacuously.
const STEP_TIMEOUT_MS = 30_000;
const failures = [];

const browser = await chromium.launch();
const page = await browser.newPage();

const emulatorHits = [];
page.on('request', (r) => {
  if (/127\.0\.0\.1|:9099|:8080|localhost/.test(r.url())) {
    emulatorHits.push(r.url().slice(0, 80));
  }
});
const consoleErrors = [];
page.on('console', (m) => {
  if (m.type() === 'error') consoleErrors.push(m.text());
});

try {
  console.log(`Smoke: loading ${loginUrl}`);
  const response = await page.goto(loginUrl, {
    waitUntil: 'domcontentloaded',
    timeout: STEP_TIMEOUT_MS,
  });
  const status = response?.status();
  if (status !== 200) {
    throw new Error(`GET ${loginUrl} returned HTTP ${status ?? 'no response'}`);
  }

  // The app shell (not the landing or the 404 page) was served and booted.
  await page
    .locator('work-root')
    .waitFor({ state: 'attached', timeout: STEP_TIMEOUT_MS })
    .catch(() => {
      throw new Error(
        `${loginUrl} did not render <work-root> (not the app shell?)`,
      );
    });

  // The login page rendered its sign-in options. Then trigger the auth flow,
  // which is where the emulator iframe would load if misconfigured.
  const google = page.getByText(/google/i).first();
  await google
    .waitFor({ state: 'visible', timeout: STEP_TIMEOUT_MS })
    .catch(() => {
      throw new Error(
        `${loginUrl} rendered no Google sign-in button (auth UI missing or the app failed to boot)`,
      );
    });
  await google.click({ timeout: STEP_TIMEOUT_MS });
  await page.waitForTimeout(6000);
} catch (error) {
  failures.push(error instanceof Error ? error.message : String(error));
} finally {
  await browser.close();
}

const emulatorMisconfig = consoleErrors.some((e) =>
  /Emulator config present on a non-localhost host/.test(e),
);

if (emulatorHits.length || emulatorMisconfig) {
  failures.push('production site is using the Firebase emulator.');
  if (emulatorHits.length) {
    failures.push(
      'emulator/localhost requests:\n' +
        emulatorHits.map((u) => '     - ' + u).join('\n'),
    );
  }
  if (emulatorMisconfig) {
    failures.push('init-firebase logged the non-localhost emulator guard.');
  }
}

if (failures.length) {
  console.error('❌ SMOKE FAILED:');
  failures.forEach((f) => console.error('   ' + f));
  if (consoleErrors.length) {
    console.error('   console errors:');
    consoleErrors.slice(0, 10).forEach((e) => console.error('     - ' + e));
  }
  process.exit(1);
}

console.log(
  '✅ SMOKE PASSED: /login is the app shell with the sign-in UI; no ' +
    'emulator/localhost traffic; production config active.',
);
