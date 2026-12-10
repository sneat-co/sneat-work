import { Route } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';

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
    // redirect to the login page (where the sign-in form is shown).
    path: 'signed-out',
    pathMatch: 'full',
    redirectTo: 'login',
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
