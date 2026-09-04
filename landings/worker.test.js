import assert from 'node:assert/strict';
import test from 'node:test';

import worker from './worker.js';

const existingLandingPaths = new Set(['/', '/team/', '/flow/', '/privacy/']);

function testEnv() {
  return {
    APP_SPLIT_ENABLED: 'true',
    ASSETS: {
      async fetch(request) {
        const pathname = new URL(request.url).pathname;
        if (existingLandingPaths.has(pathname)) {
          return new Response(`landing:${pathname}`, { status: 200 });
        }
        if (pathname === '/index.app.html') {
          return new Response('app-shell', { status: 200 });
        }
        return new Response('missing', { status: 404 });
      },
    },
  };
}

async function fetchPath(path, host = 'sneat.work') {
  return worker.fetch(new Request(`https://${host}${path}`), testEnv());
}

for (const pathname of existingLandingPaths) {
  test(`serves existing landing route ${pathname}`, async () => {
    const response = await fetchPath(pathname);
    assert.equal(response.status, 200);
    assert.equal(await response.text(), `landing:${pathname}`);
  });
}

test('redirects a legacy application deep link with path and query intact', async () => {
  const response = await fetchPath('/space/work/acme/lists?filter=open');

  assert.equal(response.status, 301);
  assert.equal(
    response.headers.get('location'),
    'https://app.sneat.work/space/work/acme/lists?filter=open',
  );
});

for (const pathname of ['/bench', '/bench/', '/bench/commands']) {
  test(`keeps missing reserved Workbench route ${pathname} as a 404`, async () => {
    const response = await fetchPath(pathname);
    assert.equal(response.status, 404);
    assert.equal(response.headers.get('location'), null);
  });
}

test('continues to serve application-host deep links from the app shell', async () => {
  const response = await fetchPath('/space/work/acme', 'app.sneat.work');
  assert.equal(response.status, 200);
  assert.equal(await response.text(), 'app-shell');
});
