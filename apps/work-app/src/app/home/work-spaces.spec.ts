import { groupWorkSpaces, productBadges } from './work-spaces';

describe('groupWorkSpaces', () => {
  const userSpaces = {
    fam: { title: 'Family', type: 'family' },
    me: { title: 'Me', type: 'personal' },
    club: { title: 'FC Example', type: 'club', modules: ['sneatclub'] },
    acme: { title: 'Acme', type: 'company', modules: ['some-capability'] },
    venue: {
      title: 'Board Game Cafe',
      type: 'company',
      modules: ['gametable', 'some-capability'],
    },
    devs: { title: 'Developers', type: 'team', parentSpaceID: 'acme' },
    u14: {
      title: 'Girls U14',
      type: 'team',
      parentSpaceID: 'club',
      modules: ['sneatclub'],
    },
  };

  it('shows only companies and teams, grouped and sorted by title', () => {
    const { groups } = groupWorkSpaces(userSpaces);
    expect(groups.map((g) => g.title)).toEqual(['My companies', 'My teams']);
    expect(groups[0].rows.map((r) => r.id)).toEqual(['acme', 'venue']);
    expect(groups[1].rows.map((r) => r.id)).toEqual(['devs']);
  });

  it('badges a company registered by a niche product, ignoring capability markers', () => {
    const companies = groupWorkSpaces(userSpaces).groups[0].rows;
    expect(companies.find((r) => r.id === 'venue')?.badges).toEqual([
      { id: 'gametable', label: 'GameTable' },
    ]);
    expect(companies.find((r) => r.id === 'acme')?.badges).toEqual([]);
  });

  it('names the parent company of a team', () => {
    const team = groupWorkSpaces(userSpaces).groups[1].rows[0];
    expect(team.parentTitle).toBe('Acme');
  });

  it('hides sports-club squads and counts non-work spaces', () => {
    const result = groupWorkSpaces(userSpaces);
    expect(result.groups[1].rows.some((r) => r.id === 'u14')).toBe(false);
    // family, personal, club, and the squad
    expect(result.otherSpacesCount).toBe(4);
  });

  it('lists briefs that carry no modules, without badges', () => {
    const { groups } = groupWorkSpaces({
      a: { title: 'A', type: 'company' },
      t: { title: 'T', type: 'team' },
    });
    expect(groups[0].rows[0].badges).toEqual([]);
    expect(groups[1].rows[0].parentTitle).toBeUndefined();
  });

  it('returns both groups empty for a user with no work spaces', () => {
    const result = groupWorkSpaces({
      fam: { title: 'Family', type: 'family' },
    });
    expect(result.groups.map((g) => g.rows.length)).toEqual([0, 0]);
    expect(result.otherSpacesCount).toBe(1);
  });
});

describe('groupWorkSpaces edge cases', () => {
  it('hides a squad of a club parent even without the club marker (pre-backfill brief)', () => {
    const result = groupWorkSpaces({
      club: { title: 'FC Example', type: 'club' },
      u12: { title: 'Boys U12', type: 'team', parentSpaceID: 'club' },
    });
    expect(result.groups[1].rows).toEqual([]);
    expect(result.otherSpacesCount).toBe(2);
  });

  it('hides a squad of a sport_club parent (the other @sneat/core club type)', () => {
    const result = groupWorkSpaces({
      club: { title: 'Riverside Rowing', type: 'sport_club' },
      u16: { title: 'Juniors', type: 'team', parentSpaceID: 'club' },
    });
    expect(result.groups[1].rows).toEqual([]);
    expect(result.otherSpacesCount).toBe(2);
  });

  it('hides a team whose parent carries the club marker', () => {
    const result = groupWorkSpaces({
      org: { title: 'Org', type: 'company', modules: ['sneatclub'] },
      t: { title: 'T', type: 'team', parentSpaceID: 'org' },
    });
    expect(result.groups[1].rows).toEqual([]);
    expect(result.otherSpacesCount).toBe(1);
  });

  it('keeps a team whose parent is not among the user spaces', () => {
    const { groups } = groupWorkSpaces({
      t: { title: 'T', type: 'team', parentSpaceID: 'unknown' },
    });
    expect(groups[1].rows.map((r) => r.id)).toEqual(['t']);
    expect(groups[1].rows[0].parentTitle).toBeUndefined();
  });

  it('skips null brief entries without crashing or counting them', () => {
    const result = groupWorkSpaces({
      gone: null,
      missing: undefined,
      acme: { title: 'Acme', type: 'company' },
      t: { title: 'T', type: 'team', parentSpaceID: 'gone' },
    });
    expect(result.groups[0].rows.map((r) => r.id)).toEqual(['acme']);
    expect(result.groups[1].rows.map((r) => r.id)).toEqual(['t']);
    expect(result.otherSpacesCount).toBe(0);
  });

  it('de-duplicates repeated product modules on a row', () => {
    const { groups } = groupWorkSpaces({
      cafe: {
        title: 'Cafe',
        type: 'company',
        modules: ['gametable', 'gametable', 'schoolus'],
      },
    });
    expect(groups[0].rows[0].badges.map((b) => b.id)).toEqual([
      'gametable',
      'schoolus',
    ]);
  });
});

describe('"My teams" grouping', () => {
  const rows = (userSpaces: Parameters<typeof groupWorkSpaces>[0]) =>
    groupWorkSpaces(userSpaces).groups[1].rows.map((r) => [
      r.parentTitle ?? null,
      r.title,
    ]);

  it('groups teams by parent company, then by team title', () => {
    // Sorting by team title alone would interleave the companies:
    // Alpha (Acme), Middle (Beta), Zeta (Acme).
    expect(
      rows({
        acme: { title: 'Acme', type: 'company' },
        beta: { title: 'beta', type: 'company' },
        zeta: { title: 'Zeta', type: 'team', parentSpaceID: 'acme' },
        middle: { title: 'Middle', type: 'team', parentSpaceID: 'beta' },
        alpha: { title: 'alpha', type: 'team', parentSpaceID: 'acme' },
      }),
    ).toEqual([
      ['Acme', 'alpha'],
      ['Acme', 'Zeta'],
      ['beta', 'Middle'],
    ]);
  });

  it('lists teams without a known parent last, by title', () => {
    expect(
      rows({
        acme: { title: 'Acme', type: 'company' },
        orphan: { title: 'Orphans', type: 'team', parentSpaceID: 'gone' },
        free: { title: 'Freelancers', type: 'team' },
        zeta: { title: 'Zeta', type: 'team', parentSpaceID: 'acme' },
        alpha: { title: 'Alpha', type: 'team', parentSpaceID: 'acme' },
      }),
    ).toEqual([
      ['Acme', 'Alpha'],
      ['Acme', 'Zeta'],
      [null, 'Freelancers'],
      [null, 'Orphans'],
    ]);
  });

  it('still sorts companies by title alone', () => {
    const { groups } = groupWorkSpaces({
      z: { title: 'Zed', type: 'company' },
      a: { title: 'acme', type: 'company' },
    });
    expect(groups[0].rows.map((r) => r.title)).toEqual(['acme', 'Zed']);
  });
});

describe('productBadges', () => {
  it('maps only allowlisted product ids', () => {
    expect(productBadges(['toString', 'schoolus'])).toEqual([
      { id: 'schoolus', label: 'Schoolus' },
    ]);
    expect(productBadges(undefined)).toEqual([]);
  });

  it('de-duplicates module ids (a repeat would crash @for track, NG0955)', () => {
    expect(productBadges(['gametable', 'gametable'])).toEqual([
      { id: 'gametable', label: 'GameTable' },
    ]);
  });

  it('ignores a non-array modules value', () => {
    expect(productBadges('gametable' as unknown as string[])).toEqual([]);
  });
});
