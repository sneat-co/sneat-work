import { SCRUMUS_SPACE_TYPES } from '@sneat/ext-scrumspace-dailyscrum';
import { SpaceExtensionNavItem } from '@sneat/space-components';
import {
  barChartOutline,
  calendarOutline,
  listOutline,
  peopleCircleOutline,
  peopleOutline,
  todayOutline,
} from 'ionicons/icons';

/**
 * The module items of Sneat Work's space side menu, rendered by the shared
 * `sneat-space-extension-links` (@sneat/space-components), like sneat-app's
 * catalog (sneat-apps apps/sneat-app/src/app/space-extension-nav-items.ts).
 * Each `path` is a page mounted by work-space.routes.ts. The menu sorts the
 * items by title, so their order here does not matter.
 */
export const workSpaceNavItems: readonly SpaceExtensionNavItem[] = [
  {
    // calendarius
    id: 'calendar',
    title: 'Calendar',
    path: 'calendar',
    icon: calendarOutline,
  },
  {
    // contactus
    id: 'contacts',
    title: 'Contacts',
    path: 'contacts',
    icon: peopleOutline,
  },
  {
    // scrumus: a work-team ritual, so companies and teams only — the same
    // space types its routes' guard accepts.
    id: 'scrums',
    title: 'Daily standups',
    path: 'scrum',
    icon: todayOutline,
    spaceTypes: SCRUMUS_SPACE_TYPES,
  },
  {
    // listus
    id: 'lists',
    title: 'Lists',
    path: 'lists',
    icon: listOutline,
  },
  {
    // contactus
    id: 'members',
    title: 'Members',
    path: 'members',
    icon: peopleCircleOutline,
  },
  {
    // trackus
    id: 'trackers',
    title: 'Trackers',
    path: 'trackers',
    icon: barChartOutline,
  },
];
