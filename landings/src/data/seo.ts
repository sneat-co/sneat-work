// Structured data shared by the landing pages. Strategy and plan:
// sneat-co/backstage spec/ideas/sneat-work-seo.md and
// spec/plans/sneat-work-seo/README.md.
//
// Claim only what the app does today, and keep prices in ./pricing.ts.

import { CURRENCY } from "./pricing";

export const SITE = "https://sneat.work";

/** The publisher of every page. Used on the home page. */
export const organizationLd = {
  "@context": "https://schema.org",
  "@type": "Organization",
  name: "Sneat Co.",
  url: "https://sneat.co",
  logo: `${SITE}/favicon.svg`,
  sameAs: ["https://github.com/sneat-co"],
};

/**
 * A free web app (a SoftwareApplication with a €0 offer). `name` is the
 * product as the page presents it, e.g. "Sneat Work daily standups".
 */
export function freeWebAppLd(name: string, url: string, description: string) {
  return {
    "@context": "https://schema.org",
    "@type": "SoftwareApplication",
    name,
    url,
    description,
    applicationCategory: "BusinessApplication",
    applicationSubCategory: "Agile team collaboration",
    operatingSystem: "Web browser",
    isAccessibleForFree: true,
    offers: {
      "@type": "Offer",
      price: "0",
      priceCurrency: CURRENCY,
      url: `${SITE}/en/pricing/`,
    },
    publisher: { "@type": "Organization", name: "Sneat Co.", url: "https://sneat.co" },
  };
}

type Crumb = { name: string; path: string };

/** BreadcrumbList from "Sneat Work" (home) down to the current page. */
export function breadcrumbLd(crumbs: Crumb[]) {
  const all: Crumb[] = [{ name: "Sneat Work", path: "/" }, ...crumbs];
  return {
    "@context": "https://schema.org",
    "@type": "BreadcrumbList",
    itemListElement: all.map((c, i) => ({
      "@type": "ListItem",
      position: i + 1,
      name: c.name,
      item: `${SITE}${c.path}`,
    })),
  };
}

type Faq = { q: string; a: string };

/** FAQPage from plain-text question/answer pairs (no HTML in answers). */
export function faqLd(faqs: Faq[]) {
  return {
    "@context": "https://schema.org",
    "@type": "FAQPage",
    mainEntity: faqs.map((f) => ({
      "@type": "Question",
      name: f.q,
      acceptedAnswer: { "@type": "Answer", text: f.a },
    })),
  };
}
