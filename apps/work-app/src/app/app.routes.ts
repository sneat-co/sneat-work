import { inject } from '@angular/core';
import { CanActivateFn, Route, Router } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';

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
 * Makes @sneat/auth-ui's login page return to the Work home after sign-in.
 *
 * Its LoginPageComponent picks the post-login target as: a `#/<path>` fragment,
 * else the `returnTo` query parameter, else the last opened space, else the
 * user's FAMILY space, else `/`. A Sneat Work user with a family space would
 * land in /space/family/<id>, which Sneat Work does not serve. auth-ui has no
 * config for that default, so this guard (composition, not a library patch)
 * sets `returnTo=/main` on a /login without a usable target, keeping other
 * query parameters and a non-path fragment. A `returnTo` or `#/<path>`
 * fragment (what sneatAuthGuard sends) counts as a target only when the login
 * page would accept it; an unusable one is replaced (returnTo) or dropped
 * (`#/...` fragment).
 */
export const loginReturnsToWorkHome: CanActivateFn = (route) => {
  const fragment = route.fragment ?? undefined;
  const fragmentIsPath = !!fragment?.startsWith('/');
  if (
    (fragmentIsPath && isAuthReturnPath(fragment)) ||
    isAuthReturnPath(route.queryParams['returnTo'])
  ) {
    return true;
  }
  return inject(Router).createUrlTree(['/login'], {
    queryParams: { ...route.queryParams, returnTo: SIGNED_IN_HOME },
    fragment: fragmentIsPath ? undefined : fragment,
  });
};

/** auth-ui's routes with the Work-home default on its `login` route. */
export function withWorkLoginDefaults(routes: readonly Route[]): Route[] {
  return routes.map((route) =>
    route.path === 'login'
      ? {
          ...route,
          canActivate: [...(route.canActivate ?? []), loginReturnsToWorkHome],
        }
      : route,
  );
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
    // Space-scoped routes host Work pages, mirroring sneat-app's
    // space/:spaceType/:spaceID mount point.
    path: 'space/:spaceType/:spaceID',
    loadChildren: () =>
      import('./space/work-space.routes').then((m) => m.workSpaceRoutes),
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
