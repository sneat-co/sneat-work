// Recomputes every disclosure hash of consent-view-text-digest-wire.json
// from the view's own fields, independently of the Go code (A7):
//   node testdata/gen_view_hash_vectors.mjs > testdata/consent-view-hash-vectors.json
// canonical = JSON.stringify of {facts, kind, locale, occurrence (a call
// prompt only: the view's occurrence), scheme, textDigest (when present),
// version, wordingId}, every object's keys sorted, every string NFC.
import { readFileSync } from 'node:fs';
import { createHash } from 'node:crypto';

const views = JSON.parse(readFileSync(new URL('./consent-view-text-digest-wire.json', import.meta.url), 'utf8'));
const sorted = (v) => {
  if (typeof v === 'string') return v.normalize('NFC');
  if (v === null || typeof v !== 'object' || Array.isArray(v)) return v;
  return Object.fromEntries(Object.keys(v).map((k) => k.normalize('NFC')).sort().map((k) => [k, sorted(v[k])]));
};
const vectors = [];
for (const name of Object.keys(views).sort()) {
  const view = views[name];
  for (const [object, d, call] of [['disclosure', view.disclosure, false], ['request.disclosure', view.request.disclosure, view.request.scope === 'call']]) {
    const input = { facts: d.facts, kind: d.kind, locale: d.locale, scheme: 'meetingus.consent-disclosure.v1', version: d.version, wordingId: d.wordingId };
    if (d.textDigest) input.textDigest = d.textDigest;
    if (call) input.occurrence = { id: view.occurrence.id, revision: view.occurrence.revision, start: view.occurrence.start };
    const canonical = JSON.stringify(sorted(input));
    vectors.push({ view: name, object, canonical, hash: createHash('sha256').update(canonical, 'utf8').digest('hex') });
  }
}
process.stdout.write(JSON.stringify({ note: 'computed by gen_view_hash_vectors.mjs (node) from consent-view-text-digest-wire.json alone', vectors }, null, 1) + '\n');
