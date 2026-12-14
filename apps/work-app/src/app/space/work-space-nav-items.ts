import type { SpaceType } from '@sneat/core';
import { SpaceExtensionNavItem } from '@sneat/space-components';
import {
  barChartOutline,
  calendarOutline,
  listOutline,
  peopleCircleOutline,
  peopleOutline,
  syncOutline,
  todayOutline,
} from 'ionicons/icons';

/**
 * The space types the daily standups support. A copy of the package's
 * SCRUMUS_SPACE_TYPES (pinned equal by work-space.routes.spec.ts): importing
 * it would add a static edge to @sneat/ext-scrumspace-dailyscrum, which
 * work-space.routes.ts loads only on demand.
 */
export const STANDUP_SPACE_TYPES: readonly SpaceType[] = ['team', 'company'];

/**
 * The space types the retrospectives support. A copy of the package's
 * RETROSPECTUS_SPACE_TYPES (pinned equal by work-space.routes.spec.ts), for the
 * same reason as STANDUP_SPACE_TYPES: work-space.routes.ts loads
 * @sneat/ext-scrumspace-retrospectives only on demand.
 */
export const RETRO_SPACE_TYPES: readonly SpaceType[] = ['team', 'company'];

/**
 * The paths of the package's retrospectusRoutes (pinned equal by
 * work-space.routes.spec.ts). work-space.routes.ts matches the retrospectives
 * branch on them only.
 */
export const RETRO_PATHS: readonly string[] = [
  'retros',
  'retrospectives',
  'retrospective',
];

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
    spaceTypes: STANDUP_SPACE_TYPES,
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
    // retrospectus: a work-team ritual, like the standups.
    id: 'retrospectives',
    title: 'Retrospectives',
    path: 'retros',
    icon: syncOutline,
    spaceTypes: RETRO_SPACE_TYPES,
  },
  {
    // trackus
    id: 'trackers',
    title: 'Trackers',
    path: 'trackers',
    icon: barChartOutline,
  },
];
