// Sneat Work pricing. The public page and the signed-in comparison share
// one set of personal plan terms. The Team page and llms.txt also show prices
// (test/routing.test.mjs checks the static copy).
import {
  CURRENCY,
  CURRENCY_SYMBOL,
  eur,
  FREE_TEAM_CAP,
  PRO_MONTHLY,
  PRO_YEARLY,
  PRO_YEARLY_SAVING_PERCENT,
} from "@sneat/work-plans";

export {
  CURRENCY,
  CURRENCY_SYMBOL,
  eur,
  FREE_TEAM_CAP,
  PRO_MONTHLY,
  PRO_YEARLY,
  PRO_YEARLY_SAVING_PERCENT,
};

// Model: founder rulings of 2026-12-11, umbrella sneat-co/backstage#898.
// - EUR only. Every advertised price includes VAT; nothing is added on top.
// - Free: a member of 1 team; joining a second team needs Pro. The company
//   and departments above your team come with it automatically and never
//   count. The first 9 Free members by join order can work in their active
//   space. Later members can still join and read (R23, R26).
// - Personal Pro: per person, paid by the person; any number of teams in any
//   number of organisations; does not count toward a space's 9.
// - Business: per active team, paid by the company. Not purchasable yet; it
//   launches after Free and Pro.
// - Business's "active team": any space, at any level, with a billable action
//   (standup update, retro participation, list or task change) that month.
//   Billable actions also decide what a Free member may do: teamwork in a
//   second space (e.g. company level) needs Pro (R26).
//
// Keep prices as plain numbers; the page formats them. Plain strings only (no
// HTML) so the same text can feed the page and its FAQPage JSON-LD.

export const VAT_LINE = "All prices include VAT. No VAT is added on top.";

// --- What counts ------------------------------------------------------------

/** The one-line rule for what counts toward the Free limit. */
export const WHAT_COUNTS =
  "Only your team counts. The company and departments above it come with it and never count.";

/** Billable actions: they make a space active on Business and, for Free members, need Pro in a second space (R26). */
export const BILLABLE_ACTIONS =
  "a standup update, retro participation, or a list or task change";

/** Never billable on Business. */
export const NON_BILLABLE_ACTIONS =
  "Joining or leaving a space and admin actions (accepting invites, renaming, archiving, settings)";

// --- Free ---------------------------------------------------------------------

// public/og.png (source scripts/og/og.html) says "Free for one team": regenerate
// it if the Free offer stops being one free team.
/** Teams a Free user can be a member of; the spaces above it don't count. */
export const FREE_TEAMS = 1;

/** Shared by the Agile pages, their metadata and the home page. */
export const FREE_AGILE_SUMMARY =
  `In one team, the first ${FREE_TEAM_CAP} Free members to join can post standups and take part in retros.`;

export const FREE_TEAM_SUMMARY =
  `The first ${FREE_TEAM_CAP} Free members to join can post standups, take part in retros and edit lists and tasks in your one team.`;

export const LATER_MEMBERS =
  "Later members can still join and read. Until a Free place opens up, they need Pro to post or edit.";

// --- Business (coming soon) ---------------------------------------------------

export const BUSINESS_MONTHLY_PER_TEAM = 33;
export const BUSINESS_YEARLY_PER_TEAM = 330;
/** 10: a yearly team place costs 10 months' price. */
export const BUSINESS_YEARLY_MONTHS = Math.round(
  BUSINESS_YEARLY_PER_TEAM / BUSINESS_MONTHLY_PER_TEAM,
);
/** False until Business can be bought; it launches after Free and Pro. */
export const BUSINESS_AVAILABLE = false;

// --- Calls to action (to be confirmed by the founder; change them here) -------

export const APP_URL = "/main";
export const CTA = {
  free: { label: "Start free", href: APP_URL },
  pro: {
    label: "View plans in the app",
    href: "/my/plan",
    note: "Sign-in required. Personal Pro upgrades aren't available yet.",
  },
  business: {
    status: "Coming soon",
    label: "Tell me when it's ready",
    href: "mailto:support@sneat.co?subject=Sneat%20Work%20Business",
  },
} as const;

// --- Plans --------------------------------------------------------------------

export type Price = {
  /** Big number, e.g. "€11". */
  amount: string;
  /** Unit after the number, e.g. "per month". */
  unit: string;
  /** Small line under the price; empty for none. */
  note: string;
};

export type Plan = {
  id: "free" | "pro" | "business";
  name: string;
  /** Who it is for, one line. */
  tagline: string;
  monthly: Price;
  yearly: Price;
  points: string[];
  highlight?: boolean;
};

export const PLANS: Plan[] = [
  {
    id: "free",
    name: "Free",
    tagline: "For one team.",
    monthly: { amount: eur(0), unit: "forever", note: "" },
    yearly: { amount: eur(0), unit: "forever", note: "" },
    points: [
      "Be a member of one team. The company and departments above it come with it and don't count.",
      FREE_TEAM_SUMMARY,
      LATER_MEMBERS,
      "Pro members don't take a Free place.",
    ],
  },
  {
    id: "pro",
    name: "Personal Pro",
    tagline: "For working across teams or beyond the Free limit.",
    monthly: {
      amount: eur(PRO_MONTHLY),
      unit: "per month",
      note: `or ${eur(PRO_YEARLY)} a year: save ${PRO_YEARLY_SAVING_PERCENT}%`,
    },
    yearly: {
      amount: eur(PRO_YEARLY),
      unit: "per year",
      note: `Save ${PRO_YEARLY_SAVING_PERCENT}% against ${eur(PRO_MONTHLY)} a month`,
    },
    points: [
      "Per person, paid by the person",
      "Be a member of any number of teams, in any number of organisations",
      "Post and edit even when all Free places are taken",
    ],
    highlight: true,
  },
  {
    id: "business",
    name: "Business",
    tagline: "For companies that pay for their teams.",
    monthly: {
      amount: eur(BUSINESS_MONTHLY_PER_TEAM),
      unit: "per active team per month",
      note: `or ${eur(BUSINESS_YEARLY_PER_TEAM)} per team a year`,
    },
    yearly: {
      amount: eur(BUSINESS_YEARLY_PER_TEAM),
      unit: "per team per year",
      note: `${BUSINESS_YEARLY_MONTHS} months' price`,
    },
    points: [
      "The company will be billed on one company invoice with its VAT number",
      "Everyone in a covered space will be able to work without a personal subscription",
      "Pay only for active teams: idle spaces cost nothing",
    ],
  },
];

// --- Value proposition --------------------------------------------------------

export const HEADLINE = "Start with one team on Free.";
export const SUBHEADLINE = "Unlimited teams. One Pro subscription.";
export const SUPPORTING_POINTS = [
  "No per-seat pricing",
  "No minimum number of paid users",
  "No organisation-wide upgrade required",
  `The first ${FREE_TEAM_CAP} Free members to join keep working when the team grows`,
];

// --- Examples -----------------------------------------------------------------
// Acme Ltd › Engineering › Backend and Frontend. Membership of a team brings
// membership of the spaces above it, which never counts.

export type Example = {
  who: string;
  situation: string;
  verdict: string;
  detail: string;
};

/** Example 3: a team bigger than the Free cap. */
const EXAMPLE_TEAM_SIZE = 15;
const EXAMPLE_PRO_COUNT = EXAMPLE_TEAM_SIZE - FREE_TEAM_CAP;
const EXAMPLE_PRO_TOTAL = eur(EXAMPLE_PRO_COUNT * PRO_MONTHLY);

export const EXAMPLES: Example[] = [
  {
    who: "Ana",
    situation:
      "A member of the Backend team only. She automatically belongs to Engineering and Acme Ltd above it.",
    verdict: "Free",
    detail: "One team. The spaces above it come with it and don't count.",
  },
  {
    who: "Ben",
    situation: "A member of both the Backend and Frontend teams.",
    verdict: `Pro, ${eur(PRO_MONTHLY)} a month`,
    detail: "Two teams, so Ben needs Pro, or nothing at all if Acme is on Business.",
  },
  {
    who: `A ${EXAMPLE_TEAM_SIZE}-person team`,
    situation: `All ${EXAMPLE_TEAM_SIZE} members want to post standups in their only team.`,
    verdict: `${EXAMPLE_PRO_COUNT} Personal Pro subscriptions`,
    detail: `All ${EXAMPLE_TEAM_SIZE} can join and read. The first ${FREE_TEAM_CAP} Free members to join can post for free. The other ${EXAMPLE_PRO_COUNT} need Pro to post at ${eur(PRO_MONTHLY)} each per month (${EXAMPLE_PRO_TOTAL} in total). When Business launches, the company could cover this active team for ${eur(BUSINESS_MONTHLY_PER_TEAM)} a month.`,
  },
  {
    who: "Dana, a freelancer",
    situation: "A member of a team at each of two client companies.",
    verdict: "Pro",
    detail: "One Pro subscription covers any number of teams in any number of organisations.",
  },
];

// --- FAQ ----------------------------------------------------------------------

export type Faq = { q: string; a: string };

export const FAQS: Faq[] = [
  {
    q: "Our company space has hundreds of members. Does everyone need Pro?",
    a: `No. Everyone in a company's teams is automatically a member of the company space, so it can have hundreds of members, and that never counts toward anyone's free team. Teamwork at company level (standups, retros, lists, tasks) is a second active space, so Free members who post there need Pro. When Business launches, the company can cover that space instead.`,
  },
  {
    q: "How do companies, departments and teams count?",
    a: "Only the team you are a member of counts. When you join a team, you automatically become a member of the company and departments above it, and those never count. Access flows upwards only: a member of the Backend team can see Engineering and Acme Ltd, but being a member of a parent never opens its teams.",
  },
  {
    q: "Can I switch teams on Free?",
    a: "Yes. Leave your team and join another one.",
  },
  {
    q: "I work with more than one organisation. What do I need?",
    a: "Personal Pro. One subscription covers any number of teams in any number of organisations. It belongs to you, not to the organisations, and you pay for it yourself.",
  },
  {
    q: `Can I join my first team if it already has ${FREE_TEAM_CAP} Free members?`,
    a: `Yes. You can join and read. The first ${FREE_TEAM_CAP} Free members to join keep working on Free. You need Pro to post standups, take part in retros or edit lists and tasks until a Free place opens up. If one of the first ${FREE_TEAM_CAP} leaves or goes Pro, the next Free member in join order gets that place.`,
  },
  {
    q: "What happens if I cancel or downgrade?",
    a: "Nobody is removed from a team and no data is deleted.",
  },
  {
    q: "Do prices include VAT? Can we get a business invoice?",
    a: `Yes, every price includes VAT; no VAT is added on top. When Business launches, it will be billed to the company on one company invoice with its VAT number.`,
  },
  {
    q: "What is an active team on Business?",
    a: `Any work space, at any level, where at least one member did teamwork during the calendar month: ${BILLABLE_ACTIONS}. ${NON_BILLABLE_ACTIONS} never count, and idle spaces cost nothing. For example, standups in the Backend team and retros at company level in the same month bill as 2 teams.`,
  },
];
