# sneat-work

**Sneat.work** — the professional / work side of the Sneat platform, served at
**[sneat.work](https://sneat.work)**. It is the work counterpart to **Sneat.family**
(personal & family life) and **Sneat.club** (sports clubs & teams): a **modular
workspace** for organising teams, customers, operations and the work itself.

Sneat.work is **team-first**. Its people-and-organisation foundation is the **Team**
module, whose public home is **[Sneat.team](https://sneat.team)** (business/work teams —
sport teams live in Sneat.club). Other modules — Flow, Contacts, Calendar, Booking,
Documents, Assets, Forms, Renewals, Reminders and more — are activated per space and
reuse shared Sneat capabilities. **Flow** (one module, not the whole product) connects
work from idea to delivery and, for engineering teams, integrates with **SpecScore.md**
and **SpecScore Studio** ([specscore.md](https://specscore.md) /
[specscore.studio](https://specscore.studio)). The retired *AgiLedger* brand is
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
  runtime/             # @sneat/extension-work — implementation, UI, and provideWork()
backend/               # Go Flow implementation: Meetingus, Scrumus, Retrospectus
landings/              # static Astro marketing site — the public apex (sneat.work)
```

The public `@sneat/extension-work-contract` package owns Work tokens and DTOs;
this private repository owns the runtime implementation. The app is the
composition root and calls `provideWork()` at bootstrap.

## Flow backend

`backend/` is the Go module `github.com/sneat-co/sneat-work/backend`. It owns
the Flow cluster—Meetingus, Scrumus, and Retrospectus—and is deliberately
independent of sibling implementation backends. Cross-extension data uses
`ext-*/backend` contracts; the narrow `flowcontactus` adapter reads the stable
Contactus space record using contract types only. App hosts compose the module;
this repository owns its implementation and tests.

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

## Hosting — `sneat.work` (marketing) + `app.sneat.work` (app)

The `sneat-work` Cloudflare worker serves **two custom domains** from one
deployment (static assets; only `/` is hostname-routed, in `landings/worker.js`):

| Host | Serves |
|------|--------|
| `sneat.work` | Public **Astro** landings: `/`, `/team/`, `/flow/`, `/privacy/` |
| `sneat.work/bench` | WB Workbench website, independently deployed by the `workbench-web` Worker from private `sneat-co/workbench-web` |
| `app.sneat.work` | The authenticated **Angular** app (`work-app`, root-mounted SPA) |

Team (the merged former **Sneat.team**) lives at [`sneat.work/team/`](https://sneat.work/team/);
Flow at [`sneat.work/flow/`](https://sneat.work/flow/). `sneat.team` → `sneat.work/team/`
(301). App deep links use `app.sneat.work/space/:spaceType/:spaceID`.

The Workbench site is owned and deployed independently by the private
`sneat-co/workbench-web` repository through the `workbench-web` Cloudflare Worker.
Cloudflare dispatches `sneat.work/bench*` to that Worker so requests such as
`/bench?source=docs` are included. The Worker serves only pathname `/bench` or
`/bench/*`; lookalike prefixes such as `/benchmark` delegate unchanged through
its `SNEAT_WORK` service binding to this `sneat-work` Worker. This repository
reserves the Bench namespace and links to it but does not build or deploy its assets.
The repository's separate redirect-only `wb-sneat-dev` Worker keeps the former
`wb.sneat.dev` host and redirects permanently (308) to
`https://sneat.work/bench`, preserving the remainder of the path and the query string.

```sh
cd landings
pnpm install
pnpm dev            # local dev (landing only)
pnpm build          # astro build + app build + assemble -> landings/dist
npx wrangler deploy --config wrangler.jsonc
```

Deploy config: `landings/wrangler.jsonc` (worker `sneat-work`; custom domains
`sneat.work` + `app.sneat.work`; `run_worker_first: ["/"]`). CI:
`.github/workflows/deploy-landings.yml`. Attaching `app.sneat.work`, the Firebase
authorised domain, and the auth `/__/*` route are **manual** steps — see
[`docs/HOSTING.md`](docs/HOSTING.md). Decision:
[`sneat-specs` 0005](https://github.com/sneat-co/sneat-specs/blob/main/spec/decisions/0005-sneat-work-hosting-and-team-merge.md).

## Standards

Build against the shared Sneat platform standards — see
[`CLAUDE.md`](CLAUDE.md) and the
[extension standards](https://github.com/sneat-co/sneat-libs/blob/main/docs/extension-standards/README.md).
