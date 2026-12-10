// Pure grouping logic for the Sneat Work home page: which of the user's spaces
// are work spaces, how they group, and which product badges each one carries.
// Kept free of Angular so it is unit-tested directly.
//
// Everything is derived from the user record's `spaces` map alone, so the home
// page costs exactly one Firestore read (the user record it already watches).

/**
 * The slice of a user-record space brief this page reads. The backend's
 * UserSpaceBrief embeds SpaceBrief, so `modules` and `parentSpaceID` are part
 * of the brief's shape; they are rendered when present.
 */
export interface UserSpaceBriefLike {
  readonly title?: string;
  readonly type?: string;
  readonly modules?: readonly string[];
  readonly parentSpaceID?: string;
}

export interface ProductBadge {
  readonly id: string;
  readonly label: string;
}

/**
 * Products that register a work space for their own purpose (sneat-specs
 * decision 0006: a product records its extension id in the space's modules).
 * An allowlist on purpose: `modules` also holds capability markers that are
 * not products and must never render as badges.
 */
export const PRODUCT_BADGES: Readonly<Record<string, string>> = {
  commitius: 'CommittedMe',
  communitycentrum: 'CommunityCentrum',
  gametable: 'GameTable',
  schoolus: 'Schoolus',
};

/**
 * A team carrying this marker is a sports squad of a club — it belongs to
 * Sneat.club, not Sneat.work. Child teams inherit their parent's modules
 * (create_child_space), so the club marker reaches them.
 */
export const SPORT_CLUB_MODULE = 'sneatclub';

export type WorkSpaceGroupID = 'companies' | 'teams';

export interface WorkSpaceRow {
  readonly id: string;
  readonly type: 'company' | 'team';
  readonly title: string;
  readonly badges: readonly ProductBadge[];
  /** Title of the parent company, when it is one of the user's spaces. */
  readonly parentTitle?: string;
}

export interface WorkSpaceGroup {
  readonly id: WorkSpaceGroupID;
  readonly title: string;
  readonly rows: readonly WorkSpaceRow[];
}

export interface WorkSpaces {
  readonly groups: readonly WorkSpaceGroup[];
  /** Spaces this app does not show (family, personal, clubs, squads, …). */
  readonly otherSpacesCount: number;
}

export function productBadges(
  modules: readonly string[] | undefined,
): ProductBadge[] {
  return (modules ?? [])
    .filter((id) => Object.prototype.hasOwnProperty.call(PRODUCT_BADGES, id))
    .map((id) => ({ id, label: PRODUCT_BADGES[id] }));
}

const byTitle = (a: WorkSpaceRow, b: WorkSpaceRow): number =>
  a.title.localeCompare(b.title, undefined, { sensitivity: 'base' });

/**
 * Groups the user's spaces into "My companies" and "My teams". Both groups are
 * always returned (an empty group renders its own empty state).
 */
export function groupWorkSpaces(
  userSpaces: Readonly<Record<string, UserSpaceBriefLike>>,
): WorkSpaces {
  const companies: WorkSpaceRow[] = [];
  const teams: WorkSpaceRow[] = [];
  let otherSpacesCount = 0;

  for (const [id, brief] of Object.entries(userSpaces)) {
    const title = brief.title?.trim() || id;
    const badges = productBadges(brief.modules);
    if (brief.type === 'company') {
      companies.push({ id, type: 'company', title, badges });
    } else if (
      brief.type === 'team' &&
      !brief.modules?.includes(SPORT_CLUB_MODULE)
    ) {
      const parentID = brief.parentSpaceID;
      const parentTitle = parentID
        ? userSpaces[parentID]?.title?.trim() || undefined
        : undefined;
      teams.push({
        id,
        type: 'team',
        title,
        badges,
        ...(parentTitle ? { parentTitle } : {}),
      });
    } else {
      otherSpacesCount++;
    }
  }

  return {
    groups: [
      { id: 'companies', title: 'My companies', rows: companies.sort(byTitle) },
      { id: 'teams', title: 'My teams', rows: teams.sort(byTitle) },
    ],
    otherSpacesCount,
  };
}
