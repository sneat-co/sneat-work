import { Route } from '@angular/router';
import { workRoutes, WorkSpaceMenuComponent } from '@sneat/extension-work';
import { SpaceComponentBaseParams } from '@sneat/space-components';
import { SpaceService } from '@sneat/space-services';

// Thin, work-only space shell. It provides, once, for every space page (the
// side menu, Work's lists pages and the daily standup pages):
//
// - SpaceComponentBaseParams: resolves the active space from the
//   :spaceType/:spaceID route params.
// - SpaceService: SpaceBaseComponent injects it. Its constructor watches
//   spaces/<id> for every space in the user record (Firestore reads), so it is
//   provided here, on this lazy route, and nowhere else: one instance (one set
//   of watches) for all space pages, and none on the home page (/main reads
//   only the user record). The pages and the menu must not re-provide it.
//
// It then mounts only Work routes — unlike sneat-app's @sneat/space-pages,
// which bundles every extension. This keeps Sneat Work decoupled while reusing
// the published @sneat/space-components context wiring.
export const workSpaceRoutes: Route[] = [
  {
    path: '',
    providers: [SpaceComponentBaseParams, SpaceService],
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
      {
        // Daily standups (scrumus): scrum + scrums history, company/team
        // spaces only (the routes' own guard redirects other space types).
        // Path '', so :spaceType/:spaceID still reach them. Loaded on demand:
        // a visit to the lists never loads the standups package. The pages
        // provide their own ClassName and TimerFactory.
        path: '',
        loadChildren: () =>
          import('@sneat/ext-scrumspace-dailyscrum').then(
            (m) => m.scrumusRoutes,
          ),
      },
    ],
  },
];
