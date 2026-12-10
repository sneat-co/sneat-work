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
 * Sneat.club, not Sneat Work. Child teams inherit their parent's modules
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

/** Club spaces (and their squads) belong to Sneat.club, not Sneat Work. */
export const SPACE_TYPE_CLUB = 'club';

const modulesOf = (brief: UserSpaceBriefLike | null | undefined): string[] =>
  Array.isArray(brief?.modules) ? (brief.modules as string[]) : [];

/**
 * Product badges for a space, in `modules` order. De-duplicated: a repeated
 * module ID would otherwise crash `@for … track badge.id` (NG0955).
 */
export function productBadges(
  modules: readonly string[] | undefined,
): ProductBadge[] {
  const ids = new Set(
    (Array.isArray(modules) ? modules : []).filter((id) =>
      Object.prototype.hasOwnProperty.call(PRODUCT_BADGES, id),
    ),
  );
  return [...ids].map((id) => ({ id, label: PRODUCT_BADGES[id] }));
}

/**
 * A sports-club squad: the team carries the club marker itself, or its parent
 * (when the parent is one of the user's spaces) is a club or carries the
 * marker. The parent check covers briefs written before the club marker was
 * backfilled onto child teams.
 */
function isClubSquad(
  brief: UserSpaceBriefLike,
  userSpaces: Readonly<Record<string, UserSpaceBriefLike | null | undefined>>,
): boolean {
  if (modulesOf(brief).includes(SPORT_CLUB_MODULE)) {
    return true;
  }
  const parent = brief.parentSpaceID
    ? userSpaces[brief.parentSpaceID]
    : undefined;
  return (
    !!parent &&
    (parent.type === SPACE_TYPE_CLUB ||
      modulesOf(parent).includes(SPORT_CLUB_MODULE))
  );
}

const byTitle = (a: WorkSpaceRow, b: WorkSpaceRow): number =>
  a.title.localeCompare(b.title, undefined, { sensitivity: 'base' });

/**
 * Groups the user's spaces into "My companies" and "My teams". Both groups are
 * always returned (an empty group renders its own empty state).
 */
export function groupWorkSpaces(
  userSpaces: Readonly<Record<string, UserSpaceBriefLike | null | undefined>>,
): WorkSpaces {
  const companies: WorkSpaceRow[] = [];
  const teams: WorkSpaceRow[] = [];
  let otherSpacesCount = 0;

  for (const [id, brief] of Object.entries(userSpaces ?? {})) {
    if (!brief || typeof brief !== 'object') {
      // A null/invalid brief is not a space the user can open: skip it.
      continue;
    }
    const title = brief.title?.trim() || id;
    const badges = productBadges(brief.modules);
    if (brief.type === 'company') {
      companies.push({ id, type: 'company', title, badges });
    } else if (brief.type === 'team' && !isClubSquad(brief, userSpaces)) {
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
