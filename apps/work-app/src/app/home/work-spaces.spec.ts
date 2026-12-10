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

describe('productBadges', () => {
  it('maps only allowlisted product ids', () => {
    expect(productBadges(['toString', 'schoolus'])).toEqual([
      { id: 'schoolus', label: 'Schoolus' },
    ]);
    expect(productBadges(undefined)).toEqual([]);
  });
});
