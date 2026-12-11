# Hosting the landing site (`landings/`)

The `landings/` directory is a static **Astro** marketing site, deployed to
**Cloudflare** (Workers static assets) at your product's apex domain. It is the
public, crawlable front door. The signed-in Angular app is assembled into the
same deployment and root-mounted (backstage ADR-0001); see the Sneat Work
topology section below.

This follows the Sneat **site-hosting-pattern** — the canonical spec lives in
[`backstage/spec/features/site-hosting-pattern`](https://github.com/sneat-co/backstage/blob/main/spec/features/site-hosting-pattern/README.md).
Reference implementations built from this exact scaffold:
[`surpriseless`](https://github.com/sneat-co/surpriseless/tree/main/landings) and
[`requoter`](https://github.com/sneat-co/requoter/tree/main/landings).

---

## Local development

```sh
cd landings
pnpm install
pnpm dev       # local dev server
pnpm build     # static build -> landings/dist
```

---

## First-time Cloudflare setup

### 1. Prerequisite: the domain must be a zone in the Cloudflare account

The apex domain (e.g. `myproduct.com`) has to already exist as an **active
zone** in the Sneat Cloudflare account (domain registered + nameservers pointing
at Cloudflare). If it isn't, add it in the dashboard first.

### 2. Set your domain in three places

The scaffold ships with `example.com` placeholders. Replace them with your apex:

| File | Field |
|------|-------|
| `landings/astro.config.mjs` | `site: "https://myproduct.com"` |
| `landings/wrangler.jsonc` | the `routes[].pattern` custom-domain entry |
| `landings/public/robots.txt` | the `Sitemap:` line |

The worker `name` in `wrangler.jsonc` is `template` and is renamed to your
extension id by `customize.sh`.

### 3. Attach the apex as a Cloudflare Custom Domain

The worker serves the apex via a Cloudflare **Custom Domain** (Cloudflare
manages a proxied DNS record + TLS cert for it). There are two ways to create
it — **the permission matters** (see [Token scopes](#token-scopes--permissions)):

- **Dashboard (simplest):** Workers & Pages → your worker → **Settings → Domains
  & Routes → Add → Custom Domain** → add your apex. Cloudflare creates the DNS
  record + cert.
- **CLI / API:** `wrangler deploy` will attempt to attach the `custom_domain`
  routes from `wrangler.jsonc` — **but only if the deploy token has
  `Zone:DNS:Edit`.** A plain OAuth / `workers`-only token **cannot** create a
  custom domain (it fails at the `.../domains/records` step). Either run the
  one-time attach in the dashboard, or use a DNS-scoped token.

### 4. Deploy

Locally (once the custom domain exists):

```sh
cd landings
pnpm build
npx wrangler deploy --config wrangler.jsonc
```

Or via CI: the **Deploy landing (Cloudflare)** GitHub Action
(`.github/workflows/deploy-landings.yml`; on push to `main` and
`workflow_dispatch`), which also deploys the `app.sneat.work` redirect Worker
(see [`app.sneat.work` — redirect only](#appsneatwork--redirect-only)). It runs
on every push to `main` that touches what the deployed bundle is built from
(`landings/**`, `apps/**`, `libs/**`, the root `package.json`, `pnpm-lock.yaml`,
`pnpm-workspace.yaml`, `nx.json`, `tsconfig.base.json`, or the workflow
itself), and on demand. Runs share one concurrency group across all refs and
queue rather than cancel. Its Cloudflare configuration is org-level, so the
repository needs none of its own:

- `CLOUDFLARE_API_TOKEN` — org Actions **secret**: Workers Scripts:Edit (+
  Zone:DNS:Edit if CI must (re)attach custom domains)
- `CLOUDFLARE_ACCOUNT_ID` — org Actions **variable** (`vars.*`; an identifier,
  not a secret)

If either is empty for this repository, the job stops with an error before
deploying anything.

---

## `www` vs apex — **recommendation: apex-only**

**Default to apex-only (`myproduct.com`, no `www`).** `www` is a legacy
convention; a modern product does not need it, and apex-only is the simplest
correct setup. The scaffold is apex-only out of the box (one custom-domain route,
no `www`).

**Do NOT** make `www` work by adding it as a *second custom domain* — that
serves the same content on two hosts (duplicate content). And **do not** add a
redirect *worker* (`run_worker_first`) — that turns every request, apex included,
into a billed Worker invocation just to handle a few `www` visitors.

### If you do want `www` → use a zone Redirect Rule (301 to apex)

A **Redirect Rule** runs at Cloudflare's edge, before Workers, costs nothing,
and keeps static serving free. Two requirements:

**a) A proxied `www` DNS record must exist.** A Redirect Rule only fires if the
request reaches Cloudflare for that hostname, which needs a **proxied
(orange-cloud)** `www` record. The content is irrelevant — a dummy
`AAAA www 100::` (proxied) is ideal, because the redirect happens at the edge and
no origin is ever contacted. (Add it in the dashboard; creating it needs
`Zone:DNS:Edit`.)

**b) The rule itself.** Dashboard → your zone → **Rules → Redirect Rules →
Create rule**:

- **When incoming requests match:** Hostname `equals` `www.myproduct.com`
- **Then (URL Redirect):**
  - Type = **Dynamic**
  - Expression = `concat("https://myproduct.com", http.request.uri.path)`
  - Status code = **301**
  - **Preserve query string** = **On**

Verify:

```sh
curl -sI https://www.myproduct.com/some/path?x=1 | grep -i location
# -> location: https://myproduct.com/some/path?x=1
```

> Creating Redirect Rules via API needs a token with **Zone → Dynamic Redirect:
> Edit** (the `workers`-only and read-only tokens can't). The dashboard is
> usually the quickest path for a single rule.

Every page also emits `<link rel="canonical">` pointing at the apex (from
`astro.config.mjs`'s `site`), so search engines are told the canonical host
regardless.

---

## Token scopes & permissions

What each action requires — useful when a deploy "partially fails":

| Action | Needs |
|--------|-------|
| Deploy the worker + upload assets | `Workers Scripts:Edit` |
| Attach / create a **Custom Domain** | `Zone:DNS:Edit` (creates the proxied DNS record + cert) |
| Create a `www` placeholder DNS record | `Zone:DNS:Edit` |
| Create a **Redirect Rule** | `Zone → Dynamic Redirect:Edit` |
| Read zones / workers / domains | `Zone:Read`, `Account:Read` |

A plain `wrangler login` OAuth token typically has Workers write + `Zone:Read`
only — enough to **deploy the worker**, but **not** to create custom domains,
DNS records, or redirect rules. Do those one-time, zone-level steps in the
dashboard (or with a purpose-scoped API token).

---

## Sneat Work topology: root-mounted on `sneat.work`

> Model: [backstage ADR-0001](https://github.com/sneat-co/backstage/blob/main/docs/decisions/0001-root-mounted-app-routing.md)
> (root-mounted app, locale-prefixed content), the same setup as sneat.app.
> Decision: the founder's 2026-12-10 ruling (Sneat App on sneat.app, Sneat Work on
> sneat.work, each root-mounted with its own sign-in), being recorded as backstage
> ADR 0039. It supersedes the `app.sneat.work` split of
> [`sneat-specs` 0005](https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0005-sneat-work-hosting-and-team-merge.md).

`sneat.work` is ONE **assets-only** deployment (worker `sneat-work`, no `main`,
`not_found_handling: "404-page"`). No request invokes a Worker script, so none is
billed:

| Path on `sneat.work` | Served by |
|------|--------|
| `/` | `public/_redirects` rewrite to `dist/landing.html` (Astro home) |
| `/en/*`, `/robots.txt`, `/sitemap-index.xml`, `/llms.txt`, assets | the file itself |
| `/team`, `/flow`, `/privacy`, `/about/tech-stack` (± trailing `/`), `/en`, `/landing` | 301 in `_redirects` to `/en/<page>/` (or `/`); the request query string is kept |
| `/agile`, `/standups`, `/retros` (± trailing `/`) | short aliases (`LANDING_ALIASES`): 301 in `_redirects` to `/en/agile/`, `/en/agile/daily-standup/`, `/en/agile/retrospective/`; query kept |
| `/main`, `/space`, `/my`, `/signed-out`, `/login`, `/sign-in-from-email-link`, `/sso`, `/spaces` (+ `/*`) | 200 proxy to `dist/app-shell.html` (URL kept) + `X-Robots-Tag: noindex` |
| anything else | `dist/404.html`, HTTP 404 |
| `/bench*` | zone route to the independent `sneat-dev/workbench-web` Worker |
| `/__/*` | zone route to `firebase-auth-proxy` (unchanged) |

The app prefixes are listed once in `landings/app-shell-routes.mjs`;
`landings/test/routing.test.mjs` fails if `_redirects`, `_headers` or
`apps/work-app/src/app/app.routes.ts` drift from it, and
`landings/test/routing-http.test.mjs` runs the real rules in `wrangler dev`.
`scripts/assemble-app.mjs` moves the Astro home to `dist/landing.html` and the
Angular shell to `dist/app-shell.html` (not `index.html`: `html_handling` folds
`/index.html` into `/`).

The signed-in home is `/main` (`''` redirects to it, as in sneat-app), because
the landing owns `/`. Sign-in uses `authDomain` `auth.sneat.co`, the default of
`appEnvironmentConfig` in `@sneat/app`, so it does not depend on the serving
origin. Because the app and the landing share the origin, the landing can read
the app's Firebase session (per-origin IndexedDB); showing signed-in state on the
landing is not built yet — it links "Open the app" to `/main`.

### `app.sneat.work` — redirect only

`app.sneat.work` served the app until 2026-12-10. It is now a custom domain of a
separate, tiny Worker, `sneat-work-app-redirect`
(`landings/redirect-worker/`), which answers every request with
`301 https://sneat.work<path><query>`. It is a separate Worker so the main
deployment stays assets-only; only `app.sneat.work` hits are billed.

CI (`.github/workflows/deploy-landings.yml`) deploys both Workers in **one job
from one build**, `sneat-work` **first**. The shared `sneat-co/cicd`
`cf-deploy.yml` deploys one wrangler config per job and cannot pass its `dist/`
to another job, so the job runs the same steps itself (same
`CLOUDFLARE_API_TOKEN` secret and `CLOUDFLARE_ACCOUNT_ID` variable, landings'
pinned wrangler):

1. **Build and test once:** the landings `pnpm build` (routing and
   redirect-Worker tests, Astro build, work-app build, assembly). Nothing
   deploys unless it passes.
2. **Look up `app.sneat.work`** (`GET /accounts/<id>/workers/domains?hostname=app.sneat.work`).
   It is kept on `sneat-work` in the next step only while Cloudflare says
   `sneat-work` owns it. If the API lookup fails, `app.sneat.work` itself is
   probed: a 301/308 to `https://sneat.work` means it is already redirected
   and is never taken back; a 200 means `sneat-work` still serves it, so it is
   kept; any other answer stops the job before anything deploys.
3. **Deploy `sneat-work`** (the new bundle on `sneat.work`). wrangler publishes
   custom domains with `override_scope`, so a domain missing from the deploy is
   detached. While `app.sneat.work` is still on `sneat-work` (the cutover run),
   this step adds `--domain app.sneat.work` (additive to `routes` in wrangler
   4.171.0), so `app.sneat.work` keeps working and serves the new bundle too.
4. **Deploy `sneat-work-app-redirect`.** On its first run this creates the
   script and is expected to move `app.sneat.work` to it (non-interactive
   wrangler sends `override_existing_origin: true`; expected, not yet observed:
   the existing DNS record and certificate are reused). It starts 301ing only
   now, when `sneat.work` already serves the new bundle with `/main`.
5. **Smoke** (`landings/scripts/post-deploy-smoke.mjs`): the landing, the
   `/en/` pages, the legacy and short-alias 301s, the app shell and
   `app.sneat.work/space/team/x?q=1` → `301 https://sneat.work/space/team/x?q=1`.

Failure modes — none leaves `app.sneat.work` sending users to an old
`sneat.work` without `/main`:

| Fails at | Result |
|----------|--------|
| 1 build/tests | Nothing deploys. |
| 2 lookup | `app.sneat.work` is kept on `sneat-work` only while Cloudflare says `sneat-work` owns it. If the API lookup fails, `app.sneat.work` is probed: a 301/308 to `https://sneat.work` means it is already redirected and is never taken back; a 200 means step 3 keeps it and step 4 moves it as usual; any other answer fails the job before anything deploys (re-run once Cloudflare answers). |
| 3 `sneat-work` deploy | The redirect is not deployed. Failing before the upload: both hosts keep serving what they served before. Failing at the custom-domain step (wrangler uploads the version first): `sneat.work` may already serve the new bundle, and `app.sneat.work` keeps its previous owner, so it serves the new bundle too or 301s to it. |
| 4 redirect deploy | `sneat.work` has the new bundle. Cutover run: `app.sneat.work` is still on `sneat-work` and serves the same new bundle (no 301 yet). Later runs: the previous redirect Worker keeps 301ing to the new `sneat.work`. Re-run the workflow. |
| 5 smoke | Both are live and the job is red; investigate, `wrangler rollback` per Worker if needed. |

After the cutover, step 2 finds the redirect Worker, step 3 deploys
`sneat.work` alone, and step 4 changes no domain.

Token permissions for the org `CLOUDFLARE_API_TOKEN`. sneat-co/cicd's README
documents it as `Workers Scripts:Edit`, with Workers Routes / `Zone:DNS:Edit`
"only needed when CI must (re)attach custom domains"; the actual grants are not
visible from any repo. Every current `sneat-work` deploy already reconciles both
custom domains, so the token can publish custom domains for its own script (see
[Token scopes](#token-scopes--permissions)):

| Step | Needs |
|------|-------|
| Create/upload the `sneat-work-app-redirect` script | `Account → Workers Scripts: Edit` (already used by every deploy) |
| Look up who owns `app.sneat.work` (step 2) | Read access to the account's Workers custom domains; expected (not verified) to come with `Workers Scripts: Edit`. Without it the lookup fails safe (see the table above). |
| Move the existing `app.sneat.work` custom domain to it | `Account → Workers Scripts: Edit` and `Zone → Workers Routes: Edit` on `sneat.work` at least (the access every `sneat-work` deploy already uses to reconcile its custom domains). Unverified whether reassigning an attached domain also needs `Zone → DNS: Edit`; budget for it. |

If the token cannot move the domain, step 4 fails after `sneat.work` deployed;
`app.sneat.work` stays on `sneat-work` serving the new bundle. Do the move once
by hand — Workers & Pages → `sneat-work-app-redirect` → Settings →
Domains & Routes → Add → Custom Domain → `app.sneat.work` (detach it from
`sneat-work` first if the dashboard refuses) — then re-run the workflow. The
script exists after the failed run, because wrangler uploads it before it
publishes custom domains.

Alternative without a Worker: a zone **Redirect Rule** (Rules → Redirect
Rules, zone `sneat.work`): `http.host eq "app.sneat.work"` → dynamic
`concat("https://sneat.work", http.request.uri.path)`, 301, preserve query string
On. It needs `Zone → Dynamic Redirect: Edit` and a proxied `app.sneat.work` DNS
record that is not a Worker custom domain (a custom domain answers first). If
that rule is ever adopted, delete `landings/redirect-worker/` and its CI steps.

**Never** add a zone rule that sends `sneat.work/space/*` (or any app path) to
`app.sneat.work`: with the redirect above it would loop. (Earlier versions of
this file recommended one; it was not live on 2026-12-10.)

`app.sneat.work/__/*` is still a zone route to `firebase-auth-proxy`; a more
specific zone route wins over the custom domain, so those paths are not
redirected. Nothing signs in through `app.sneat.work` any more (authDomain is
`auth.sneat.co`), so the route can be removed; that needs
`Zone → Workers Routes: Edit`.

### Firebase Auth

`sneat.work` must be in the Firebase Auth **Authorised domains** of
`sneat-eur3-1` (Authentication → Settings) for sign-in on the apex. That list has
no repo representation; check it there. `app.sneat.work` can stay listed until
nobody lands there any more.

### Legacy `sneat.team` → `sneat.work/en/team/`

The former Sneat.team site (`sneat.team-website`) is now a **redirect worker**
(301 → `https://sneat.work/team/…`, query preserved), which `sneat.work` now 301s
again to `/en/team/…`. Point that worker at `/en/team/` to drop the second hop. Its apex Cloudflare zone
exists but nameservers may not yet point to Cloudflare — enable the routes once
they do (see that repo's `wrangler.jsonc`). `app.sneat.team` is not built; if ever
attached, point it at `sneat.work`.

## Topology recap

- **Landing** = Astro static build, owns `sneat.work/` and `/en/*`.
- **App** = the Angular SPA (`apps/work-app`), assembled into the same `dist/`
  and root-mounted on **`sneat.work`** (`/main`, `/space/*`, `/my`, `/login`, …).
- **One assets-only worker** (`sneat-work`), no Worker script; routing lives in
  `public/_redirects`. See the
  [site-hosting-pattern spec](https://github.com/sneat-co/backstage/blob/main/spec/features/site-hosting-pattern/README.md)
  and ADR-0001.
- **`app.sneat.work`** = redirect only (`sneat-work-app-redirect` Worker).
- **Developer products** have canonical marketing pages at
  [Sneat Workbench](https://sneat.dev/workbench/) and [Sneat Cockpit](https://sneat.dev/cockpit/).
  The independent `sneat-dev/workbench-web` Worker redirects legacy `/bench`
  URLs on `sneat.work`.
