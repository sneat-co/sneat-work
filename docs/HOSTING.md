# Hosting the landing site (`landings/`)

The `landings/` directory is a static **Astro** marketing site, deployed to
**Cloudflare** (Workers static assets) at your product's apex domain. It is the
public, crawlable front door; the signed-in Angular app deploys separately and
mounts under a path prefix (`/app/`, or `/pwa/` on `.app` domains).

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

Or via CI: the **Deploy landings (Cloudflare)** GitHub Action
(`.github/workflows/deploy-landings.yml`, `workflow_dispatch`). It needs two
repository secrets:

- `CLOUDFLARE_API_TOKEN` — Workers Scripts:Edit (+ Zone:DNS:Edit if you want CI
  to (re)attach custom domains)
- `CLOUDFLARE_ACCOUNT_ID`

Once the secrets exist you can switch the trigger to `push` on `landings/**`.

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

## Sneat.work topology: marketing at the apex, app on `app.sneat.work`

> Decision: [`sneat-specs/spec/decisions/0005-sneat-work-hosting-and-team-merge.md`](https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0005-sneat-work-hosting-and-team-merge.md).

Sneat.work uses **two custom domains on one worker** (`sneat-work`), serving
static assets. Only `/` needs code (it is host-dependent); `wrangler.jsonc` sets
`run_worker_first: ["/"]`, so every other request is a free static-asset hit:

| Host | Serves |
|------|--------|
| `sneat.work` | Public product & module landings (`/`, `/team/`, `/flow/`, `/privacy/`) |
| `sneat.work/bench` | WB Workbench website from the independent `workbench-web` Worker |
| `app.sneat.work` | The authenticated Sneat Work Angular app (root-mounted SPA) |

The Angular app is assembled into the single `dist/` (see
`scripts/assemble-app.mjs`): the app shell is `dist/index.html` (served for every
unknown path by `not_found_handling: single-page-application`, i.e. app deep
links) and the Astro landing home is `dist/landing.html`. `worker.js` runs for `/`
only: `app.sneat.work/` -> app shell, `sneat.work/` -> `landing.html`. The app's real route
scheme is `/space/:spaceType/:spaceID` (+ module segments like `/lists`, `/retros`),
so deep links look like `https://app.sneat.work/space/{spaceType}/{spaceID}`.

### Independent Workbench route

The private `sneat-co/workbench-web` repository owns the Workbench website and
deploys the `workbench-web` Cloudflare Worker. Cloudflare route matching includes
the query string, so the route is `sneat.work/bench*`; an exact `/bench` route
would miss `/bench?source=docs`. Inside the Worker, a strict pathname check serves
only `/bench` and `/bench/*`. The original query remains on the request, including
at the canonical root. Lookalike prefixes such as `/benchmark` delegate unchanged
through the `SNEAT_WORK` service binding to the parent `sneat-work` Worker.

The parent no longer reserves `/bench`: a missing or nondispatched Bench request
falls through to the static-assets SPA fallback (app shell, 200) on `sneat.work`;
the zone redirect rule above does not match it, so it is not sent to `app.sneat.work`.

The same repository deploys a separate redirect-only `wb-sneat-dev` Worker for
the legacy `wb.sneat.dev` hostname. It returns a 308 redirect to
`https://sneat.work/bench`, preserving the request's path suffix and query
string. There is no service binding between these Workers.

Firebase Auth's more-specific `app.sneat.work/__/*` zone route is unchanged and
continues to target `firebase-auth-proxy`; it is outside both Bench routes.

> **Departure from ADR-0001 (recorded, deliberate).** [ADR-0001](https://github.com/sneat-co/backstage/blob/main/docs/decisions/0001-root-mounted-app-routing.md)
> mandates a same-origin root-mount so the marketing page can read the app's
> per-origin Firebase auth session. Serving the app on `app.sneat.work` means the
> `sneat.work` marketing pages **cannot** read that session (different origin) — so
> they link out ("Open the app") instead of showing signed-in state. In exchange,
> redirect-based auth is fully self-contained on the app origin. See decision 0005.

### Zone rules that complement the static setup (Cloudflare, not in the repo)

Without a Worker on every request, behaviour that used to live in `worker.js`
and depended on the host moves to zone rules (Rules -> Redirect Rules, zone
`sneat.work`):

1. **Legacy app deep links on the marketing host** (recommended, keeps one
   canonical app origin). Single Redirect, 301, dynamic, preserve query string:
   - When: `http.host eq "sneat.work" and (starts_with(http.request.uri.path, "/space/") or http.request.uri.path in {"/my" "/login" "/signed-out"})`
   - Then: `concat("https://app.sneat.work", http.request.uri.path)`
   Unknown `sneat.work` paths otherwise get the app shell (200) in place instead
   of a 404 (the SPA fallback cannot differ per host).
2. `www.sneat.work` -> apex (see the `www` section above), unchanged.

`app.sneat.work/__/*` and `sneat.work/bench*` zone routes are unchanged.

### Manual (provider/DNS) steps for `app.sneat.work` — cannot be done from the repo

1. **Cloudflare — attach `app.sneat.work` as a Custom Domain** on the `sneat-work`
   worker (Workers & Pages → `sneat-work` → Settings → Domains & Routes → Add →
   Custom Domain). Needs `Zone:DNS:Edit`; creates the proxied DNS record + TLS.
2. **Cloudflare zone route** `app.sneat.work/__/*` → the `firebase-auth-proxy`
   worker (or serve the Firebase `/__/auth/handler` on the app origin), or
   redirect-based sign-in breaks. Same as the existing `sneat.work/__/*` route.
3. **Firebase Auth console** (`sneat-eur3-1`) → Authentication → Settings →
   **Authorised domains** → add `app.sneat.work`. (This list has no repo
   representation.)
4. **OAuth providers** (Google etc.) → add `https://app.sneat.work/__/auth/handler`
   to authorised redirect URIs and `https://app.sneat.work` to JS origins, if the
   handler is served from the app host rather than proxied.
5. **Redeploy.** No app code change is
   needed: `authDomain` auto-defaults to the serving origin (`app.sneat.work`).
6. **Verify** end to end on `app.sneat.work`: sign-in, sign-out, refresh on a deep
   link (`/space/...`), invitation links, opening a work space, navigating modules.

### Legacy `sneat.team` → `sneat.work/team/`

The former Sneat.team site (`sneat.team-website`) is now a **redirect worker**
(301 → `https://sneat.work/team/…`, query preserved). Its apex Cloudflare zone
exists but nameservers may not yet point to Cloudflare — enable the routes once
they do (see that repo's `wrangler.jsonc`). `app.sneat.team` is not built; if ever
attached, point it at `app.sneat.work`.

## Topology recap

- **Landing** = Astro static build (Cloudflare Workers static assets), owns
  `sneat.work` `/` and the module pages.
- **Workbench** = independent static site from private `sneat-co/workbench-web`,
  dispatched to `workbench-web` by `sneat.work/bench*`, strictly served only at
  pathname `/bench` and `/bench/*`, with other matches delegated through
  `SNEAT_WORK`; its separate `wb-sneat-dev` Worker redirects the legacy hostname.
- **App** = the Angular SPA (`apps/work-app`), assembled into the same `dist/` and
  served on **`app.sneat.work`** (root-mounted), not under `/app/`.
- **One worker, two custom domains**, static assets with `/` hostname-routed in `worker.js` — a single
  canonical deployment. See the
  [site-hosting-pattern spec](https://github.com/sneat-co/backstage/blob/main/spec/features/site-hosting-pattern/README.md)
  and decision 0005.
