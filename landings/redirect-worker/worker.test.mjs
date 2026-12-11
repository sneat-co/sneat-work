import assert from 'node:assert/strict';
import test from 'node:test';

import worker, { TARGET_ORIGIN } from './worker.js';

const redirect = (url) => worker.fetch(new Request(url));

test('app.sneat.work 301s every path to sneat.work, query kept', async () => {
  for (const [from, to] of [
    ['https://app.sneat.work/', 'https://sneat.work/'],
    [
      'https://app.sneat.work/space/team/x?q=1',
      'https://sneat.work/space/team/x?q=1',
    ],
    [
      'https://app.sneat.work/login?returnTo=%2Fmy&a=b',
      'https://sneat.work/login?returnTo=%2Fmy&a=b',
    ],
    ['https://app.sneat.work/my', 'https://sneat.work/my'],
    ['https://app.sneat.work/team/', 'https://sneat.work/team/'],
    ['https://app.sneat.work/a%20b/c', 'https://sneat.work/a%20b/c'],
  ]) {
    const res = await redirect(from);
    assert.equal(res.status, 301, from);
    assert.equal(res.headers.get('location'), to, from);
  }
});

test('fragments and non-GET methods do not change the target', async () => {
  const res = await worker.fetch(
    new Request('https://app.sneat.work/sso/callback?code=1#state', {
      method: 'POST',
    }),
  );
  assert.equal(res.status, 301);
  assert.equal(
    res.headers.get('location'),
    'https://sneat.work/sso/callback?code=1',
  );
});

test('the target is the apex over https', () => {
  assert.equal(TARGET_ORIGIN, 'https://sneat.work');
});
