import assert from 'node:assert/strict';
import test from 'node:test';

import worker from './worker.js';

const requested = [];
const env = {
  ASSETS: {
    async fetch(request) {
      const pathname = new URL(request.url).pathname;
      requested.push(pathname);
      if (pathname === '/') return new Response('app-shell', { status: 200 });
      if (pathname === '/landing') return new Response('landing-home', { status: 200 });
      return new Response('missing', { status: 404 });
    },
  },
};

async function fetchRoot(host, search = '') {
  requested.length = 0;
  return worker.fetch(new Request(`https://${host}/${search}`), env);
}

test('app.sneat.work root is the app shell', async () => {
  const response = await fetchRoot('app.sneat.work');
  assert.equal(response.status, 200);
  assert.equal(await response.text(), 'app-shell');
  assert.deepEqual(requested, ['/']);
});

test('sneat.work root is the landing home', async () => {
  const response = await fetchRoot('sneat.work', '?utm=x');
  assert.equal(response.status, 200);
  assert.equal(await response.text(), 'landing-home');
  assert.deepEqual(requested, ['/landing']);
});

test('workers.dev previews serve the landing home', async () => {
  const response = await fetchRoot('sneat-work.example.workers.dev');
  assert.equal(await response.text(), 'landing-home');
});
