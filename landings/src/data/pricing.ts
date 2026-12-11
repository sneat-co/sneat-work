// Sneat Work pricing: the single source of truth for every price and plan rule
// shown on sneat.work. The pricing page (src/pages/en/pricing.astro) and the
// Team page's #pricing paragraph read from here; public/llms.txt is static and
// is kept in step by hand (test/routing.test.mjs checks its numbers).
//
// Model: founder rulings of 2026-12-11, umbrella sneat-co/backstage#898.
// - EUR only. Every advertised price includes VAT; nothing is added on top.
// - Free: collaborate in 1 work space per calendar month; up to 9 Free
//   members in any space where people collaborate, at any level.
// - Personal Pro: per person, paid by the person; any number of work spaces in
//   any number of organisations; does not count toward a space's 9.
// - Business: per active team, paid by the company. Not purchasable yet; it
//   launches after Free and Pro.
// - Collaboration is defined by actions, not membership: joining is free and
//   unlimited; billable actions (standup updates, retro participation, list
//   and task changes) are what counts, for the Free limit (1 work space per
//   calendar month) and for Business's "active team" alike.
//
// Keep prices as plain numbers; the page formats them. Plain strings only (no
// HTML) so the same text can feed the page and its FAQPage JSON-LD.

export const CURRENCY = "EUR";
export const CURRENCY_SYMBOL = "€";

/** "€11", "€8.25", "€0". */
export const eur = (amount: number): string =>
  `${CURRENCY_SYMBOL}${Number.isInteger(amount) ? amount : amount.toFixed(2)}`;

export const VAT_LINE = "All prices include VAT. No VAT is added on top.";

// --- What counts ------------------------------------------------------------

/** The one-line rule for what counts toward the Free limit and Business. */
export const WHAT_COUNTS =
  "Joining is always free. Teamwork is what counts: posting standups, taking part in retros and changing lists and tasks.";

/** Billable actions: they make a space count (Free) or active (Business). */
export const BILLABLE_ACTIONS =
  "a standup update, retro participation, or a list or task change";

/** Never billable. */
export const NON_BILLABLE_ACTIONS =
  "Joining or leaving a space and admin actions (accepting invites, renaming, archiving, settings)";

// --- Free ---------------------------------------------------------------------

/** Work spaces a Free user can collaborate in. */
export const FREE_WORK_SPACES = 1;

/**
 * Free members in any space where billable actions happen, at any level
 * (company, department or team): all Free members count; Pro members never
 * do. A space used only for reading is not capped.
 */
export const FREE_TEAM_CAP = 9;
/** What the cap counts (ruled 2026-12-11: all Free members). */
export const FREE_CAP_UNIT = "members";

/** The window over which Free counts work spaces (ruled 2026-12-11). */
export const FREE_WINDOW: string | undefined = "per calendar month";

/**
 * Where the 9 cap applies (ruled 2026-12-11): any space where people
 * collaborate, at any level, not only teams. Set to undefined to drop the
 * sentence from the FAQ.
 */
export const FREE_CAP_SCOPE_NOTE: string | undefined =
  `A company space can have hundreds of members while it is used only for reading. Once people collaborate there, it needs Business, or Pro for members beyond ${FREE_TEAM_CAP}.`;

// --- Personal Pro -------------------------------------------------------------

export const PRO_MONTHLY = 11;
export const PRO_YEARLY = 99;
/** 25: yearly saves 25% against 12 monthly payments. */
export const PRO_YEARLY_SAVING_PERCENT = Math.round(
  (1 - PRO_YEARLY / (PRO_MONTHLY * 12)) * 100,
);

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
    label: "Start free",
    href: APP_URL,
    note: "Upgrade to Pro when you collaborate in a second work space.",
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

const capPhrase = `up to ${FREE_TEAM_CAP} Free ${FREE_CAP_UNIT} in any space you collaborate in`;
const windowSuffix = FREE_WINDOW ? ` ${FREE_WINDOW}` : "";

export const PLANS: Plan[] = [
  {
    id: "free",
    name: "Free",
    tagline: "For one team.",
    monthly: { amount: eur(0), unit: "forever", note: "" },
    yearly: { amount: eur(0), unit: "forever", note: "" },
    points: [
      `Collaborate in ${FREE_WORK_SPACES} work space${windowSuffix}: a company, department or team`,
      "Join any number of spaces: joining is always free",
      `${capPhrase[0].toUpperCase()}${capPhrase.slice(1)}; Pro members don't count toward the ${FREE_TEAM_CAP}`,
      "Standups, retrospectives and lists all included",
      "Free users are full members",
    ],
  },
  {
    id: "pro",
    name: "Personal Pro",
    tagline: "For people in more than one team.",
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
      "Collaborate in any number of work spaces, in any number of organisations",
      `Doesn't count toward a space's ${FREE_TEAM_CAP} Free ${FREE_CAP_UNIT}`,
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
      "The company pays, on one company invoice with its VAT number",
      "Every member of a covered space is free, with no member limit",
      "Pay only for active teams: idle spaces cost nothing",
      `Yearly buys team places in advance; extra active teams in a month are billed at ${eur(BUSINESS_MONTHLY_PER_TEAM)}`,
    ],
  },
];

// --- Value proposition --------------------------------------------------------

export const HEADLINE = "One team. Free forever.";
export const SUBHEADLINE = "Unlimited teams. One Pro subscription.";
export const SUPPORTING_POINTS = [
  "No per-seat pricing",
  "No minimum number of paid users",
  "No organisation-wide upgrade required",
  "Pay only when you collaborate in more than one team",
];

// --- Examples -----------------------------------------------------------------
// Acme Ltd › Engineering › Backend and Frontend. Phrased as actions, since
// joining never counts.

export type Example = {
  who: string;
  situation: string;
  verdict: string;
  detail: string;
};

export const EXAMPLES: Example[] = [
  {
    who: "Ana",
    situation:
      "Posts standups and takes part in retros in the Backend team only. She can also see Engineering and Acme Ltd.",
    verdict: "Free",
    detail: "One work space where she collaborates. Seeing the parent spaces costs nothing.",
  },
  {
    who: "Ben",
    situation: "Posts standups in Backend and takes part in Frontend's retros.",
    verdict: `Pro, ${eur(PRO_MONTHLY)} a month`,
    detail: "Two work spaces, so Ben needs Pro, or nothing at all if Acme is on Business.",
  },
  {
    who: "A 15-person team",
    situation: "Everyone posts standups and takes part in retros in one team.",
    verdict: `${eur(6 * PRO_MONTHLY)} a month, or ${eur(BUSINESS_MONTHLY_PER_TEAM)} on Business`,
    detail: `${FREE_TEAM_CAP} people are Free. The other 6 need Pro: ${eur(6 * PRO_MONTHLY)} a month, paid by each of them. On Business, the company pays ${eur(BUSINESS_MONTHLY_PER_TEAM)} a month and all 15 are free.`,
  },
  {
    who: "Dana, a freelancer",
    situation: "Takes part in standups and retros at two client companies.",
    verdict: "Pro",
    detail: "One Pro subscription covers work spaces in any number of organisations.",
  },
];

// --- FAQ ----------------------------------------------------------------------

export type Faq = { q: string; a: string };

export const FAQS: Faq[] = [
  {
    q: "Our company space has hundreds of members. Does everyone need Pro?",
    a: `No. ${WHAT_COUNTS} Being a member of the company space is free, and people stay on Free as long as their teamwork happens in only one work space${windowSuffix}.${FREE_CAP_SCOPE_NOTE ? ` ${FREE_CAP_SCOPE_NOTE}` : ""}`,
  },
  {
    q: "How do companies, departments and teams count?",
    a: "Every work space counts the same, at any level: a company, a department or a team. What counts is where you do teamwork: standups, retros, lists and tasks. Access flows upwards only: a member of the Backend team can see its parents, Engineering and Acme Ltd, at no cost, but being a member of a parent never opens its teams.",
  },
  {
    q: "I work with more than one organisation. What do I need?",
    a: "Personal Pro. One subscription covers any number of work spaces in any number of organisations. It belongs to you, not to the organisations, and you pay for it yourself.",
  },
  {
    q: `What happens when a space has ${FREE_TEAM_CAP} Free members?`,
    a: `You can have ${capPhrase}. Pro members don't count toward the ${FREE_TEAM_CAP}, so the space can keep growing with Pro members. When Business launches, a company can cover the space instead, with no member limit.`,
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
