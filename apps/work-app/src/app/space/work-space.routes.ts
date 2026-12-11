import { Route } from '@angular/router';
import { scrumusRoutes } from '@sneat/ext-scrumspace-dailyscrum';
import { workRoutes, WorkSpaceMenuComponent } from '@sneat/extension-work';
import { SpaceComponentBaseParams } from '@sneat/space-components';

// Thin, work-only space shell. It provides SpaceComponentBaseParams (which
// resolves the active space from the :spaceType/:spaceID route params) to all
// children, then mounts only Work routes — unlike sneat-app's
// @sneat/space-pages, which bundles every extension. This keeps Sneat Work
// decoupled while reusing the published @sneat/space-components context wiring.
export const workSpaceRoutes: Route[] = [
  {
    path: '',
    providers: [SpaceComponentBaseParams],
    children: [
      {
        // work-specific side menu (space selector + the space's lists) instead
        // of the generic SpaceMenuComponent, which hardcodes every sneat-app
        // extension (Assets, Budget, Contacts, …) — none of which exist here.
        path: '',
        component: WorkSpaceMenuComponent,
        outlet: 'menu',
      },
      {
        path: '',
        pathMatch: 'full',
        redirectTo: 'lists',
      },
      ...workRoutes,
      // Daily standups (scrumus): scrum + scrums history, company/team spaces
      // only (the routes' own guard redirects other space types).
      ...scrumusRoutes,
    ],
  },
];
