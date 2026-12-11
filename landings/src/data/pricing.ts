/**
 * LOCAL COPY — pending @sneat/astro@0.2.0 publish. DO NOT edit the ladder
 * here; edit it upstream in sneat-astro and re-copy.
 * ---------------------------------------------------------------------
 * This is a byte-for-byte copy of @sneat/astro's `src/data/pricing.ts`,
 * added in sneat-astro PR "feat: PricingTiers component + canonical
 * sneatWorkPricing dataset" (https://github.com/sneat-co/sneat-astro/pull/2).
 *
 * sneat-work does not currently depend on @sneat/astro at all — no
 * workspace/`file:` link, no npm dependency — and that package's publish
 * workflow (`sneat-astro/.github/workflows/publish.yml`) is manual
 * `workflow_dispatch` only (no auto-publish on merge or tag), so there is
 * no published version to install yet. This file (+ the sibling
 * `../components/PricingTiers.astro`) is an inline stand-in so
 * sneat.work/en/team/ can ship the settled ladder now, on the site's own
 * repo layout, without a new dependency install.
 *
 * TODO(after sneat-co/sneat-astro is released with this dataset, target
 * @sneat/astro@0.2.0 or later):
 *   1. In landings/package.json, add `"@sneat/astro": "^0.2.0"` and
 *      `pnpm install` (landings/ has its own lockfile, separate from the
 *      repo-root nx workspace).
 *   2. Delete this file and `../components/PricingTiers.astro`.
 *   3. In `pages/team.astro`, swap the local relative imports for
 *      `@sneat/astro/components/PricingTiers.astro` and
 *      `@sneat/astro/data/pricing`.
 *   4. Drop the `pricingTiers` CTA-href remap in `team.astro` once/if this
 *      page grows its own waitlist or checkout target — see the comment
 *      at that call site for why it exists.
 *
 * === Original header from @sneat/astro/src/data/pricing.ts ===
 * `PricingTier` is the shape `<PricingTiers>` renders — pure data, no
 * product copy baked into the component. `sneatWorkPricing` is the one
 * canonical ladder every Sneat Work-family site should import rather than
 * re-typing: the SETTLED ladder v2 (backstage: strategy/pricing.md §
 * "SETTLED ladder v2", founder decision 2026-07-24), first published on
 * sneat.team-website (src/pages/index.astro). Sites that need a different
 * ladder pass their own `PricingTier[]` — the component doesn't care where
 * the array came from.
 *
 * Published tiers only: Free, Pro, Team, Company, plus the Team Lifetime
 * launch card. Business ($19/seat, hierarchical, ≤1000 users) and Enterprise
 * (custom) are defined in the pricing strategy but not published yet — that
 * is exactly what `sneatWorkPricingContactLine` is for: a quiet "talk to us"
 * line instead of two more cards.
 *
 * Pricing is flat per account except Company, which is per seat — see each
 * tier's `unit`. Keep this array as the single source of truth; do not fork
 * the numbers per consuming site.
 */

export interface PricingTierCta {
  label: string;
  href: string;
}

/** One subscription-pricing card. Structure only — every word is data. */
export interface PricingTier {
  /** Stable id, also rendered as `data-tier` on the card and its CTA. */
  id: string;
  name: string;
  /** Headline price as already-formatted display text, e.g. "$9/mo". */
  price: string;
  /** Small text under the price, e.g. "flat · per account, not per seat". */
  priceNote?: string;
  /**
   * Flat per-account billing vs metered per-seat billing. Typed data for
   * consumers (filtering, analytics, alternate renderings) — the
   * reader-facing wording belongs in `priceNote`, which the component
   * renders verbatim.
   */
  unit?: 'account' | 'seat';
  features: string[];
  /** Small launch/status ribbon, e.g. "Launch offer — first 100 teams". */
  badge?: string;
  /** Visually highlight this card (accent border + tint). */
  featured?: boolean;
  cta: PricingTierCta;
}

/** The quiet "too big for these tiers?" line under the grid. */
export interface PricingContactLine {
  /** Text before the link, e.g. "Larger organization? …controls —". */
  text: string;
  linkLabel: string;
  href: string;
}

export const sneatWorkPricing: PricingTier[] = [
  {
    id: 'free',
    name: 'Free',
    price: '$0',
    priceNote: 'free forever · per account',
    unit: 'account',
    features: [
      '1 team, up to 5 members',
      'Starter usage: AI-testing turns & saved recordings',
      'The whole suite included',
      'IssueNumber.One public boards — free forever',
    ],
    cta: { label: 'Join the waitlist', href: '#waitlist' },
  },
  {
    id: 'pro',
    name: 'Pro',
    price: '$9/mo',
    priceNote: 'per account',
    unit: 'account',
    features: [
      'Everything in Free, with much higher usage',
      'More AI-testing turns & saved recordings',
      "For individuals and tiny crews who hit Free's limits",
      'The whole suite included',
    ],
    cta: { label: 'Join the waitlist', href: '#waitlist' },
  },
  {
    id: 'team',
    name: 'Team',
    price: '$29/mo',
    priceNote: 'flat · per account, not per seat',
    unit: 'account',
    features: [
      '1 team, up to 10 members',
      'Whole-team price — invite everyone, no per-seat math',
      'Full history',
      'Sprints & Retros, standups, Moodometer, IssueNumber.One',
    ],
    cta: { label: 'Join the waitlist — launch pricing locked in', href: '#waitlist' },
  },
  {
    id: 'lifetime',
    name: 'Team Lifetime',
    badge: 'Launch offer — first 100 teams',
    price: '$299',
    priceNote: 'one-time · then $499',
    features: [
      "Lifetime deducts the Team subscription's cost from whatever plan you're on — forever",
      'One payment, no subscription',
      'Only the first 100 teams pay $299',
      '90-day money-back guarantee — full refund, no questions',
    ],
    cta: { label: 'Reserve for $299', href: '#waitlist' },
    featured: true,
  },
  {
    id: 'company',
    name: 'Company',
    price: '$9/seat/mo',
    priceNote: 'per seat, per month',
    unit: 'seat',
    features: [
      'Multiple flat teams, each with its own silo',
      'Up to 100 users',
      'Everything in Team, for every team',
    ],
    cta: { label: 'Join the waitlist', href: '#waitlist' },
  },
];

/**
 * Default contact line for the published ladder above — points at the
 * Business/Enterprise rungs that exist but aren't public cards yet. Sites
 * with no mail handler for `hello@sneat.co` should override `href`.
 */
export const sneatWorkPricingContactLine: PricingContactLine = {
  text: 'Larger organization? Hierarchical teams and enterprise controls —',
  linkLabel: 'talk to us',
  href: 'mailto:hello@sneat.co?subject=Sneat%20Work%20%E2%80%94%20Business%2FEnterprise%20plan',
};
