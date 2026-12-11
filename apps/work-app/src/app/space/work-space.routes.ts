import { Route } from '@angular/router';
import { scrumusRoutes } from '@sneat/ext-scrumspace-dailyscrum';
import { TimerFactory } from '@sneat/extension-meetingus-ui';
import { workRoutes, WorkSpaceMenuComponent } from '@sneat/extension-work';
import { SpaceComponentBaseParams } from '@sneat/space-components';
import { SpaceService } from '@sneat/space-services';
import { ClassName } from '@sneat/ui';

/**
 * What the daily standup pages (@sneat/ext-scrumspace-dailyscrum) need from
 * their host that sneat-app supplies through its space shell. Scoped to the
 * standup routes only, so nothing here is created for /main or the lists:
 *
 * - SpaceService: SpaceBaseComponent injects it. Its constructor watches
 *   spaces/<id> for every space in the user record (Firestore reads), which
 *   is why it must never reach the home page (one read: the user record).
 *   Work's own pages get theirs from SpaceServiceModule.
 * - TimerFactory: the scrum page's meeting timer.
 * - ClassName: SneatBaseComponent injects it. dailyscrum 0.3.1 provides it on
 *   its pages (theirs wins); this keeps 0.3.0 from failing with NG0201.
 *
 * RandomIdService and RANDOM_ID_OPTIONS are in app.config.ts: ScrumService is
 * providedIn 'root'.
 */
export const scrumusHostProviders = [
  { provide: ClassName, useValue: 'WorkScrumusRoutes' },
  SpaceService,
  TimerFactory,
];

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
      {
        // Daily standups (scrumus): scrum + scrums history, company/team
        // spaces only (the routes' own guard redirects other space types).
        // Componentless and path '', so :spaceType/:spaceID still reach them.
        path: '',
        providers: scrumusHostProviders,
        children: scrumusRoutes,
      },
    ],
  },
];
