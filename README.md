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
  contract/            # @sneat/extension-work-contract  — tokens & DTOs
  internal/            # @sneat/extension-work-internal   — service impls + provideWorkInternal()
  shared/              # @sneat/extension-work-shared      — pages/components
landings/              # static Astro marketing site — the public apex (sneat.work)
```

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

## Landing site (`landings/`) — sneat.work

Static **Astro** marketing site that owns the public apex `sneat.work`, deployed to
**Cloudflare Workers static assets** (worker `sneat-work`), separately from the app
(the site-hosting-pattern: landing at `/`, app under `/app/`).

```sh
cd landings
pnpm install
pnpm dev            # local dev
pnpm build          # static build -> landings/dist
npx wrangler deploy --config wrangler.jsonc
```

Deploy config: `landings/wrangler.jsonc` (worker `sneat-work`, apex custom domain
`sneat.work`). CI: `.github/workflows/deploy-landings.yml` (`workflow_dispatch`; needs
`CLOUDFLARE_API_TOKEN` + `CLOUDFLARE_ACCOUNT_ID` repo secrets). See
[`docs/HOSTING.md`](docs/HOSTING.md) for custom-domain + token-scope details.

## Standards

Build against the shared Sneat platform standards — see
[`CLAUDE.md`](CLAUDE.md) and the
[extension standards](https://github.com/sneat-co/sneat-libs/blob/main/docs/extension-standards/README.md).
