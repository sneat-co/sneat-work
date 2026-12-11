import { inject } from '@angular/core';
import { CanActivateFn, Route, Router } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';
import { authRoutes } from '@sneat/auth-ui';

/** The signed-in home: where sign-in lands unless a target is given. */
export const SIGNED_IN_HOME = '/main';

/**
 * Whether @sneat/auth-ui's login page accepts `value` as a post-login target.
 *
 * A copy of auth-ui's `safeAuthReturnPath` (lib/pages/login-page/
 * safe-auth-return-path, @sneat/auth-ui 0.27.54), which the package does not
 * export. It must accept exactly what the login page accepts: a value the
 * guard keeps but the login page drops sends the user to the family-space
 * fallback. Keep in step with auth-ui when it changes.
 */
function isAuthReturnPath(value: unknown): value is string {
  if (
    typeof value !== 'string' ||
    !value ||
    !value.startsWith('/') ||
    value.startsWith('//') ||
    value.includes('\\') ||
    value.includes('#') ||
    // eslint-disable-next-line no-control-regex -- URLs may normalize controls during parsing.
    /[\u0000-\u001f\u007f]/.test(value)
  ) {
    return false;
  }
  try {
    const url = new URL(value, 'https://sneat.invalid');
    if (url.origin !== 'https://sneat.invalid') return false;
    const decodedPath = decodeURIComponent(url.pathname);
    if (
      !url.pathname.startsWith('/') ||
      url.pathname.startsWith('//') ||
      decodedPath.startsWith('//') ||
      decodedPath.includes('\\') ||
      // eslint-disable-next-line no-control-regex -- Reject decoded controls too.
      /[\u0000-\u001f\u007f]/.test(decodedPath)
    ) {
      return false;
    }
    const credentialLikeQueryKey =
      /(token|secret|credential|password|authorization|api[_-]?key)/i;
    const authProtocolQueryKey =
      /(^|[_-])(auth|code|state|nonce|verifier)([_-]|$)/i;
    for (const key of url.searchParams.keys()) {
      if (credentialLikeQueryKey.test(key) || authProtocolQueryKey.test(key)) {
        return false;
      }
    }
    return true;
  } catch {
    return false;
  }
}

/**
 * Sign-in steps, never a post-login target: landing back on one after sign-in
 * shows the login page again (or a dead callback). Matched on the whole path
 * (`/login`, `/login/x`, `/sso`, `/sso/callback/...`); `/sso/setup` is a real,
 * guarded page and stays allowed.
 */
const AUTH_FLOW_PATH =
  /^\/(?:(?:login|signed-out|sign-in-from-email-link)(?:\/|$)|sso(?:\/callback(?:\/|$)|$))/;

/**
 * Whether `value` is a post-login target the login page accepts AND a Sneat
 * Work destination: its first path segment is a top-level route of this app
 * (WORK_APP_ROUTE_PREFIXES, all of them app-shell prefixes on sneat.work) and
 * it is not a sign-in step. Rejects landing pages (`/en/...`, `/`), which are
 * not app routes: navigating to one in-app fails with NG04002 and strands the
 * user on the login page's spinner.
 *
 * Checked on the parsed, percent-decoded pathname, as the login page
 * navigates to `pathname + search`, so `/main/../login`, `/%6Cogin` or
 * `/sso/callback;x=1` cannot slip through.
 */
export function isWorkReturnPath(value: unknown): value is string {
  if (!isAuthReturnPath(value)) {
    return false;
  }
  let path: string;
  try {
    path = decodeURIComponent(new URL(value, 'https://sneat.invalid').pathname);
  } catch {
    return false;
  }
  // `(...)` is Angular's named-outlet syntax; no Sneat Work URL has one, and
  // the primary-outlet `**` fallback cannot catch it (NG04002 after sign-in).
  // Checked before matrix parameters are stripped: `/main;x=1(aux:y)` too.
  if (/[()]/.test(path)) {
    return false;
  }
  path = path
    // Angular matrix parameters (`/sso/callback;x=1`) belong to their
    // segment; the router would still match `callback`.
    .split('/')
    .map((segment) => segment.split(';')[0])
    .join('/')
    .replace(/\/+$/, '');
  const firstSegment = path.split('/')[1] ?? '';
  return (
    WORK_APP_ROUTE_PREFIXES.includes(firstSegment) && !AUTH_FLOW_PATH.test(path)
  );
}

/** Where @sneat/auth-ui's AuthPanelComponent keeps an OAuth sign-in's target. */
export const LOGIN_REDIRECT_INTENT_KEY = 'sneat.auth.login-redirect-intent';
const LOGIN_REDIRECT_INTENT_MAX_AGE_MS = 10 * 60 * 1000;

/**
 * The target auth-ui saved before a redirect-based (OAuth) sign-in left the
 * page, when it is still valid: auth-ui's login-redirect-intent
 * (`{ createdAt, returnTo }` in sessionStorage, honoured for 10 minutes;
 * @sneat/auth-ui 0.27.54, not exported). Read WITHOUT removing it: the login
 * page consumes it itself.
 */
function savedLoginRedirectTarget(): string | undefined {
  try {
    if (typeof sessionStorage === 'undefined') return undefined;
    const value = sessionStorage.getItem(LOGIN_REDIRECT_INTENT_KEY);
    if (!value) return undefined;
    const intent = JSON.parse(value) as {
      createdAt?: unknown;
      returnTo?: unknown;
    } | null;
    const age = Date.now() - Number(intent?.createdAt);
    if (
      !Number.isFinite(age) ||
      age < 0 ||
      age > LOGIN_REDIRECT_INTENT_MAX_AGE_MS
    ) {
      return undefined;
    }
    return isWorkReturnPath(intent?.returnTo) ? intent.returnTo : undefined;
  } catch {
    return undefined;
  }
}

/**
 * Makes @sneat/auth-ui's login page return to a Sneat Work page after sign-in.
 *
 * Its LoginPageComponent picks the post-login target as: a `#/<path>` fragment
 * (read from the raw `location.hash`), else the `returnTo` query parameter,
 * else the target saved before an OAuth redirect, else the last opened space,
 * else the user's FAMILY space, else `/`. A Sneat Work user with a family
 * space would land in /space/family/<id>, which Sneat Work does not serve, and
 * auth-ui has no config for that default. So this guard (composition, not a
 * library patch) resolves the target the same way, but accepts only Sneat Work
 * destinations (isWorkReturnPath), and always hands it to the login page as
 * `returnTo`:
 *
 * - a usable `#/<path>` fragment (what sneatAuthGuard sends) becomes
 *   `returnTo`, and the fragment is removed. The target then never depends on
 *   `location.hash`, which an OAuth redirect may drop or rewrite, and which
 *   the login page reads raw (not decoded, unlike the router: `#%2Fmy`);
 * - else a usable `returnTo` is kept;
 * - else a usable, unexpired OAuth target saved by auth-ui is used;
 * - else `/main`.
 *
 * Any other `#/...` fragment is dropped; a non-path fragment (`#action=x`) and
 * other query parameters are kept. The result passes this guard unchanged.
 */
export const loginReturnsToWorkHome: CanActivateFn = (route) => {
  const fragment = route.fragment ?? undefined;
  const fragmentIsPath = !!fragment?.startsWith('/');
  const queryReturnTo: unknown = route.queryParams['returnTo'];
  if (!fragmentIsPath && isWorkReturnPath(queryReturnTo)) {
    return true;
  }
  const returnTo =
    (fragmentIsPath && isWorkReturnPath(fragment) ? fragment : undefined) ??
    (isWorkReturnPath(queryReturnTo) ? queryReturnTo : undefined) ??
    savedLoginRedirectTarget() ??
    SIGNED_IN_HOME;
  return inject(Router).createUrlTree(['/login'], {
    queryParams: { ...route.queryParams, returnTo },
    fragment: fragmentIsPath ? undefined : fragment,
  });
};

/**
 * A guard that removes the `returnTo` query parameter unless `keep` accepts
 * it, keeping the rest of the URL. Only for top-level routes.
 */
function keepsReturnToOnlyIf(
  keep: (returnTo: string) => boolean,
): CanActivateFn {
  return (route) => {
    const returnTo: unknown = route.queryParams['returnTo'];
    if (
      returnTo === undefined ||
      (typeof returnTo === 'string' && keep(returnTo))
    ) {
      return true;
    }
    const queryParams = { ...route.queryParams };
    delete queryParams['returnTo'];
    return inject(Router).createUrlTree(
      ['/', ...route.url.map((segment) => segment.path)],
      { queryParams, fragment: route.fragment ?? undefined },
    );
  };
}

/**
 * On auth-ui's Company SSO page (`/sso`), keeps only an explicit Work
 * destination as `returnTo`.
 *
 * Its SsoLoginPageComponent sends a regular sign-in for a domain without SSO
 * to `returnTo` when one is given, and to `/sso/setup?domain=<domain>` (SSO
 * onboarding) only when it is not. The login page's "Sign in with Company SSO"
 * button forwards the login page's `returnTo`, which loginReturnsToWorkHome
 * defaults to `/main`; kept, that default would make SSO setup unreachable.
 * So `/main` (the default, and where no `returnTo` ends anyway: the SSO
 * callback falls back to `/`, which redirects to /main) and anything that is
 * not a Work destination (isWorkReturnPath) are dropped; a deep link such as
 * `/space/company/acme` stays.
 */
export const ssoKeepsExplicitReturnTo: CanActivateFn = keepsReturnToOnlyIf(
  (returnTo) => isWorkReturnPath(returnTo) && returnTo !== SIGNED_IN_HOME,
);

/**
 * On auth-ui's email-link sign-in page, keeps `returnTo` only when it is a
 * Work destination. The page navigates to `returnTo ?? '/'` after signing in,
 * so an unusable target (a sign-in step, a landing page) is dropped and the
 * user lands on the home (`/` redirects to /main).
 */
export const emailLinkKeepsWorkReturnTo: CanActivateFn =
  keepsReturnToOnlyIf(isWorkReturnPath);

const WORK_AUTH_GUARDS: ReadonlyMap<string, CanActivateFn> = new Map([
  ['login', loginReturnsToWorkHome],
  ['sso', ssoKeepsExplicitReturnTo],
  ['sign-in-from-email-link', emailLinkKeepsWorkReturnTo],
]);

/**
 * auth-ui's routes with Work's post-sign-in targets: the login page defaults
 * to /main, and the SSO and email-link pages keep only usable targets.
 *
 * `runGuardsAndResolvers: 'always'`: these routes have no path parameters, so
 * Angular's default ('paramsChange') would skip the guard when only the query
 * or fragment changes on the same route, e.g. the menu's link to /login while
 * on /login?returnTo=..., sneatAuthGuard's /login#/main while on /login, or
 * Back/Forward between /login URLs. Re-running cannot loop: each guard
 * returns `true` for the URL it redirects to.
 */
export function withWorkLoginDefaults(routes: readonly Route[]): Route[] {
  return routes.map((route) => {
    const guard = WORK_AUTH_GUARDS.get(route.path ?? '');
    return guard
      ? {
          ...route,
          runGuardsAndResolvers: 'always',
          canActivate: [...(route.canActivate ?? []), guard],
        }
      : route;
  });
}

export const appRoutes: Route[] = [
  {
    // sneat.work/ is the public landing (a full page load never reaches the
    // app at `/`), so the signed-in home lives at /main, as in sneat-app.
    // In-app navigation to '/' (e.g. @sneat/auth-ui's post-login fallback)
    // lands on /main.
    path: '',
    pathMatch: 'full',
    redirectTo: 'main',
  },
  {
    // Signed-in home: lists the user's work spaces. Unauthenticated visitors
    // are redirected to /login by the auth guard.
    path: 'main',
    loadComponent: () =>
      import('./home/work-home-page.component').then(
        (m) => m.WorkHomePageComponent,
      ),
    canActivate: [sneatAuthGuard],
  },
  {
    // sneat.work 200-proxies exact /spaces and /space to the app shell (they
    // are app-shell prefixes), and @sneat/space-services'
    // SpaceNavService.navigateToSpaces() opens 'spaces'. Sneat Work's list of
    // spaces is the home, so both land there instead of a blank outlet.
    path: 'spaces',
    pathMatch: 'full',
    redirectTo: 'main',
  },
  {
    path: 'space',
    pathMatch: 'full',
    redirectTo: 'main',
  },
  {
    // Space-scoped routes host Work pages, mirroring sneat-app's
    // space/:spaceType/:spaceID mount point.
    path: 'space/:spaceType/:spaceID',
    loadChildren: () =>
      import('./space/work-space.routes').then((m) => m.workSpaceRoutes),
  },
  {
    // Mass-invite links from the Members > Add page
    // (@sneat/extension-contactus-ui InviteLinksComponent) open
    // join/:spaceType?id=<spaceID>#pin=<pin>; same page and path as sneat-app.
    // Not guarded: the page asks a signed-out visitor to sign in.
    path: 'join/:spaceType',
    loadComponent: () =>
      import('@sneat/extension-contactus-ui').then(
        (m) => m.JoinSpacePageComponent,
      ),
  },
  {
    // sneat-auth-menu-item navigates here on sign-out; mirror sneat-app and
    // redirect to the login page (where the sign-in form is shown), returning
    // to the Work home after the next sign-in (not auth-ui's family fallback).
    path: 'signed-out',
    pathMatch: 'full',
    redirectTo: `/login?returnTo=${encodeURIComponent(SIGNED_IN_HOME)}`,
  },
  {
    // User profile (linked auth accounts, country). Linked from the side menu's
    // sneat-auth-menu-item "signed in as" row. Guarded like the home page.
    path: 'my',
    loadComponent: () =>
      import('./my/my-profile-page.component').then(
        (m) => m.MyProfilePageComponent,
      ),
    canActivate: [sneatAuthGuard],
    data: { title: 'My profile' },
  },
];

/**
 * The complete route list the app boots with (main.ts): the app's routes,
 * then @sneat/auth-ui's with the Work-home login default, then a fallback.
 * Any other path under an app-shell prefix (served the app shell by
 * sneat.work's _redirects, e.g. /main/x or /space/company) redirects to the
 * home instead of failing with NG04002 and leaving the outlet blank. The
 * fallback must stay last.
 */
export function workAppRoutes(auth: readonly Route[] = authRoutes): Route[] {
  return [
    ...appRoutes,
    ...withWorkLoginDefaults(auth),
    { path: '**', redirectTo: 'main' },
  ];
}

/**
 * First path segments of the app's own routes and @sneat/auth-ui's: the only
 * prefixes a post-login `returnTo` may start with (isWorkReturnPath). Each is
 * an app-shell prefix on sneat.work (landings/app-shell-routes.mjs;
 * app.routes.spec.ts enforces it), so a landing page never qualifies.
 */
export const WORK_APP_ROUTE_PREFIXES: readonly string[] = [
  ...new Set(
    [...appRoutes, ...authRoutes]
      .map((route) => route.path?.split('/')[0] ?? '')
      .filter((prefix) => prefix && !prefix.includes('*')),
  ),
];
