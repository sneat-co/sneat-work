import { CanMatchFn, Route } from '@angular/router';
import { WorkSpaceMenuComponent } from '@sneat/extension-work';
import {
  calendariusRoutes,
  provideCalendarius,
} from '@sneat/extension-calendarius';
import { SOURCE_LINKED_DATE_TASK_NAVIGATOR } from '@sneat/extension-calendarius-contract';
import { contactusRoutes, provideContactus } from '@sneat/extension-contactus';
import { provideContactsRoleTabs } from '@sneat/extension-contactus-ui';
import { provideListus } from '@sneat/extension-listus';
import {
  ListusSourceLinkedDateTaskNavigator,
  listusRoutes,
} from '@sneat/extension-listus-ui';
import { provideTrackus, trackusSpaceRoutes } from '@sneat/extension-trackus';
import {
  provideSpaceExtensionNavItems,
  SpaceComponentBaseParams,
} from '@sneat/space-components';
import {
  SPACE_NAV_SERVICE,
  SpaceNavService,
  SpaceService,
} from '@sneat/space-services';
import { ClassName } from '@sneat/ui';
import { RETRO_PATHS, workSpaceNavItems } from './work-space-nav-items';
import { workSpaceContactsRoleTabs } from './work-contacts-role-tabs';

// Lets the retrospectives branch match only its own pages, so the router
// never loads the retrospectives package to try a standup/lists URL (canMatch
// runs before loadChildren), and a retro URL never reaches the standups.
export const matchRetroPages: CanMatchFn = (_route, segments) =>
  RETRO_PATHS.includes(segments[0]?.path ?? '');

// Thin, work-only space shell. It provides, once, for every space page (the
// side menu, the Sneat extension pages, the daily standup pages and the
// retrospective pages):
//
// - SpaceComponentBaseParams: resolves the active space from the
//   :spaceType/:spaceID route params.
// - SpaceService: SpaceBaseComponent injects it. Its constructor watches
//   spaces/<id> for every space in the user record (Firestore reads), so it is
//   provided here, on this lazy route, not at the root: none on the home page
//   (/main reads only the user record). The daily standup pages share this
//   one. The menu's sneat-space-selector and the published extension pages
//   import SpaceServiceModule and so get their own, as in sneat-app; the
//   shell adds no further SpaceService provider.
// - The services of the Sneat extensions whose pages Work mounts, exactly as
//   sneat-app's space route provides them (sneat-apps
//   apps/sneat-app/src/app/sneat-app-space.routes.ts). They share one scope
//   because the extensions inject each other's contract tokens (a contact
//   page shows calendar items, a list item links to a calendar task, …).
//   Services are created only when a page injects them.
//
// It then mounts only the pages Work needs — unlike sneat-app's
// @sneat/space-pages, which bundles every extension. Every page is a
// loadComponent, so a visit to one never loads another's code.
export const workSpaceRoutes: Route[] = [
  {
    path: '',
    providers: [
      SpaceComponentBaseParams,
      SpaceService,
      { provide: SPACE_NAV_SERVICE, useExisting: SpaceNavService },
      ...provideCalendarius(),
      ...provideContactus(),
      // Contacts tabs for a business (All, Clients, Suppliers), not
      // contactus's default logistics roles (Agents, Buyers, Truckers…).
      provideContactsRoleTabs(workSpaceContactsRoleTabs),
      ...provideListus(),
      ...provideTrackus(),
      // A calendar task created from a list item opens that list item.
      ListusSourceLinkedDateTaskNavigator,
      {
        provide: SOURCE_LINKED_DATE_TASK_NAVIGATOR,
        useExisting: ListusSourceLinkedDateTaskNavigator,
      },
      // The side menu's module items (WorkSpaceMenuComponent).
      provideSpaceExtensionNavItems(workSpaceNavItems),
    ],
    children: [
      {
        // Work's setup of the shared Sneat space menu: the space selector and
        // workSpaceNavItems (Calendar, Contacts, Daily standups, Lists,
        // Members, Retrospectives, Trackers), A to Z.
        path: '',
        component: WorkSpaceMenuComponent,
        outlet: 'menu',
      },
      {
        path: '',
        pathMatch: 'full',
        redirectTo: 'lists',
      },
      // Lists: listus, the lists Sneat App shows (spaces/<id>/ext/listus).
      ...listusRoutes,
      // Calendar: calendar, new-happening, happening/:happeningID, …
      ...calendariusRoutes,
      // Contacts and members: contacts, new-contact, contact/:contactID, …,
      // members, new-member, member/:contactID.
      ...contactusRoutes,
      // Trackers: trackers, trackers/new-tracker, trackers/:trackerID.
      ...trackusSpaceRoutes,
      {
        // Retrospectives (retrospectus): retros + retrospective?id=,
        // company/team spaces only (the routes' own guard redirects other
        // space types). Path '' so :spaceType/:spaceID still reach them;
        // canMatch keeps the package unloaded on every other page.
        // RetrospectivePageComponent extends SneatBaseComponent, which injects
        // ClassName, but does not provide it (in sneat-app the
        // SpaceShellComponent wrapping every space page does: sneat-apps
        // libs/space/pages/src/lib/space/space-routing.module.ts); this route
        // provides it instead.
        path: '',
        canMatch: [matchRetroPages],
        providers: [{ provide: ClassName, useValue: 'RetrospectivePage' }],
        loadChildren: () =>
          import('@sneat/ext-scrumspace-retrospectives').then(
            (m) => m.retrospectusRoutes,
          ),
      },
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
