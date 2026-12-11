/**
 * Top-level URL prefixes the Angular app (apps/work-app) owns on sneat.work.
 *
 * Cloudflare static assets use not_found_handling "404-page", so a path with
 * no file is a real 404 (dist/404.html). These prefixes are 200-proxied to
 * APP_SHELL_PATH in public/_redirects — exact path and splat — and marked
 * noindex in public/_headers. The shell file is dist/app-shell.html, not
 * dist/index.html: html_handling folds /index and /index.html into `/`, which
 * is the landing, and Wrangler rejects a proxy to them as a loop.
 *
 * Add a prefix here (and to public/_redirects + public/_headers; the routing
 * test enforces all three) when a new top-level route appears in
 * apps/work-app/src/app/app.routes.ts or in @sneat/auth-ui's authRoutes
 * (login, sign-in-from-email-link, sso, spaces/:spaceID/settings/sso).
 * Otherwise that URL 404s at the edge.
 */
export const APP_SHELL_PATH = '/app-shell';

export const APP_SHELL_PREFIXES = [
  // apps/work-app/src/app/app.routes.ts
  'main',
  'space',
  'my',
  'signed-out',
  // @sneat/auth-ui authRoutes
  'login',
  'sign-in-from-email-link',
  'sso',
  'spaces',
  // Mass-invite links (@sneat/extension-contactus-ui InviteLinksComponent)
  // open join/:spaceType?id=<spaceID>#pin=<pin>.
  'join',
];

/**
 * Landing pages that used to live at the root and now live under /en/.
 * public/_redirects 301s each old path (with and without the trailing slash)
 * to its /en/ equivalent; the routing test enforces it.
 */
export const LEGACY_LANDING_PATHS = [
  'team',
  'flow',
  'privacy',
  'about/tech-stack',
];

/**
 * Short, memorable aliases for landing pages (campaigns, slides, chat links).
 * public/_redirects 301s each alias (with and without the trailing slash) to
 * its /en/ page in one hop; the routing test enforces it, checks that every
 * target is a real landing page, and that no alias collides with an app route.
 * Landing pages link the /en/ target, never the alias.
 */
export const LANDING_ALIASES = {
  agile: '/en/agile/',
  standups: '/en/agile/daily-standup/',
  retros: '/en/agile/retrospective/',
  pricing: '/en/pricing/',
};
