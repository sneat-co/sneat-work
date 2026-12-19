# sneat-work

**Sneat Work** — the professional / work side of the Sneat platform, served at
**[sneat.work](https://sneat.work)**. It is the work counterpart to **Sneat.family**
(personal & family life) and **Sneat.club** (sports clubs & teams): a **modular
workspace** for organising teams, customers, operations and the work itself.

Sneat Work is **team-first**. Its people-and-organisation foundation is the **Team**
module, whose public home is **[Sneat.team](https://sneat.team)** (business/work teams —
sport teams live in Sneat.club). Other modules — Flow, Contacts, Calendar, Booking,
Documents, Assets, Forms, Renewals, Reminders and more — are activated per space and
reuse shared Sneat capabilities. **Flow** (one module, not the whole product) connects
work from idea to delivery and, for engineering teams, integrates with **SpecsCore.md**
and **SpecsCore Studio** ([specscore.org](https://specscore.org) /
[specscore.studio](https://specscore.studio)). The retired _AgiLedger_ brand is
superseded by Flow.

> Positioning source of truth:
> [`sneat-co/backstage` → `spec/ideas/sneat-work.md`](https://github.com/sneat-co/backstage/blob/main/spec/ideas/sneat-work.md)
> (supersedes the earlier engineering-platform framing in
> [`marketing/brand-strategy/sneat-work-capabilities-and-flow.md`](https://github.com/sneat-co/backstage/blob/main/marketing/brand-strategy/sneat-work-capabilities-and-flow.md)).

Scaffolded from [`sneat-ext-template`](https://github.com/sneat-co/sneat-ext-template)
(`./customize.sh work`) and follows the same layout + hosting pattern as
[`requoter`](https://github.com/sneat-co/requoter).

## Layout

```
apps/
  work-app/            # the standalone Ionic app (composition root)
  work-app-e2e/        # Playwright e2e
libs/extensions/work/
  runtime/             # @sneat/extension-work — the Work space side menu (WorkSpaceMenuComponent)
landings/              # Astro landing + assembly/deploy config for sneat.work (app root-mounted)
```

The app is the composition root. Its space route
(`apps/work-app/src/app/space/work-space.routes.ts`) mounts the published Sneat
extension pages Work offers (Lists from listus, Contacts and Members from
contactus, Calendar from calendarius, Trackers from trackus, Daily standups
from scrumspace-dailyscrum, Retrospectives from scrumspace-retrospectives) and
provides the services those pages need from the space (the standup and retro
services are root-provided by their packages). The side menu's
items are the app's catalog (`work-space-nav-items.ts`), rendered alphabetically
by the shared `sneat-space-extension-links` from `@sneat/space-components`.

## Flow backend

The Go backend of the Flow cluster (Meetingus, and the meeting types Scrumus
and Retrospectus) lives in `sneat-co/meetingus`, module
`github.com/sneat-co/meetingus/backend` (`meetingusext`, `scrumus/scrumusext`,
`retrospectus/retrospectusext`). It moved there with its history on
2026-11-19 and sneat-go mounts it from there; this repository has no Go code.

## Standalone app (`work-app`)

`work-app` is the standalone composition root that mounts the `work` extension on the
Sneat app shell (auth, spaces, UI). The same extension libraries also mount inside the
main Sneat app.

```sh
pnpm install
pnpm exec nx serve work-app          # dev server
pnpm exec nx build work-app          # prod build -> dist/apps/work-app/browser
pnpm exec nx run-many -t lint test build
```

## Hosting — Sneat Work, root-mounted on `sneat.work`

One assets-only Cloudflare deployment (worker `sneat-work`, **no Worker
script**) serves the landing and the app from the same origin, the model of
[backstage ADR-0001](https://github.com/sneat-co/backstage/blob/main/docs/decisions/0001-root-mounted-app-routing.md)
and the same setup as sneat.app. The founder's 2026-12-10 decision (Sneat App on
sneat.app, Sneat Work on sneat.work, each root-mounted with its own sign-in) is
being recorded as backstage ADR 0039; it supersedes the `app.sneat.work` split of
[`sneat-specs` 0005](https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0005-sneat-work-hosting-and-team-merge.md).

| URL                                                             | Serves                                                                                    |
| --------------------------------------------------------------- | ----------------------------------------------------------------------------------------- |
| `sneat.work/`                                                   | Astro landing home                                                                        |
| `sneat.work/en/*`                                               | Landing pages: `/en/team/`, `/en/flow/`, `/en/privacy/`, `/en/about/tech-stack/`          |
| `sneat.work/team/`, `/flow/`, `/privacy/`, `/about/tech-stack/` | 301 to the `/en/` page (query kept)                                                       |
| `sneat.work/main`, `/space/*`, `/my`, `/login`, …               | The Angular app (`work-app`) shell; `/main` is the signed-in home                         |
| anything else                                                   | 404                                                                                       |
| `sneat.work/bench*`                                             | Redirect to Sneat Workbench (`sneat.dev/workbench/`), owned by the `workbench-web` Worker |
| `app.sneat.work/<path>?<query>`                                 | 301 to `https://sneat.work/<path>?<query>` (redirect Worker; never serves the app)        |

The app prefixes live in `landings/app-shell-routes.mjs` and are mirrored in
`landings/public/_redirects` (200 proxies to `/app-shell`) and
`landings/public/_headers` (noindex); `landings/test/routing.test.mjs` keeps the
three in sync with `apps/work-app/src/app/app.routes.ts`. Add a top-level app
route there, or it 404s at the edge.

Team (the merged former **Sneat.team**) lives at
[`sneat.work/en/team/`](https://sneat.work/en/team/); Flow at
[`sneat.work/en/flow/`](https://sneat.work/en/flow/). App deep links use
`sneat.work/space/:spaceType/:spaceID`.

The independent `sneat-dev/workbench-web` Worker handles the old
`sneat.work/bench*` route. It sends visitors directly to
[**Sneat Workbench**](https://sneat.dev/workbench/), preserving equivalent deep links and query parameters.
The footer also links to [Sneat Cockpit](https://sneat.dev/cockpit/), the developer control centre.

```sh
cd landings
pnpm install
pnpm dev            # local dev (landing only)
pnpm test           # routing tests (static + wrangler dev) and redirect Worker tests
pnpm build          # tests + astro build + app build + assemble -> landings/dist
pnpm smoke          # live routing checks against https://sneat.work + app.sneat.work
```

Deploy config: `landings/wrangler.jsonc` (assets-only worker `sneat-work`,
custom domain `sneat.work`) and `landings/redirect-worker/wrangler.jsonc`
(worker `sneat-work-app-redirect`, custom domain `app.sneat.work`). CI:
`.github/workflows/deploy-landings.yml` builds once, deploys `sneat-work` (keeping
`app.sneat.work` attached until the redirect Worker has it), then the redirect
Worker, then runs the smoke. Cloudflare and Firebase steps outside the
repo: [`docs/HOSTING.md`](docs/HOSTING.md).

## Standards

Build against the shared Sneat platform standards — see
[`CLAUDE.md`](CLAUDE.md) and the
[extension standards](https://github.com/sneat-co/sneat-libs/blob/main/docs/extension-standards/README.md).
