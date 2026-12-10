import { inject } from '@angular/core';
import { CanActivateFn, Route, Router } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';

/** The signed-in home: where sign-in lands unless a target is given. */
export const SIGNED_IN_HOME = '/main';

/**
 * Makes @sneat/auth-ui's login page return to the Work home after sign-in.
 *
 * Its LoginPageComponent picks the post-login target as: a `#/<path>` fragment,
 * else the `returnTo` query parameter, else the last opened space, else the
 * user's FAMILY space, else `/`. A Sneat Work user with a family space would
 * land in /space/family/<id>, which Sneat Work does not serve. auth-ui has no
 * config for that default, so this guard (composition, not a library patch)
 * adds `returnTo=/main` to a bare /login, keeping other query parameters and
 * the fragment. An explicit `returnTo` or a `#/<path>` fragment (what
 * sneatAuthGuard sends) is left alone.
 */
export const loginReturnsToWorkHome: CanActivateFn = (route) => {
  const fragment = route.fragment ?? undefined;
  if (route.queryParamMap.has('returnTo') || fragment?.startsWith('/')) {
    return true;
  }
  return inject(Router).createUrlTree(['/login'], {
    queryParams: { ...route.queryParams, returnTo: SIGNED_IN_HOME },
    fragment,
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
