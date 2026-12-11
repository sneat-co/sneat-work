import { SpaceExtensionNavItem } from '@sneat/space-components';
import {
  sortNavItemsByTitle,
  spacePageOfUrl,
} from './work-space-menu.component';

const item = (id: string, title: string): SpaceExtensionNavItem => ({
  id,
  title,
  path: id,
  icon: 'x',
});

describe('sortNavItemsByTitle', () => {
  it('orders the items by their displayed title, A to Z', () => {
    const sorted = sortNavItemsByTitle([
      item('trackers', 'Trackers'),
      item('lists', 'Lists'),
      item('scrums', 'Daily standups'),
      item('members', 'Members'),
      item('calendar', 'Calendar'),
      item('contacts', 'Contacts'),
    ]);
    expect(sorted.map((i) => i.title)).toEqual([
      'Calendar',
      'Contacts',
      'Daily standups',
      'Lists',
      'Members',
      'Trackers',
    ]);
  });

  it('sorts by the label, not the id or path, ignoring case', () => {
    const sorted = sortNavItemsByTitle([
      item('a', 'zebra'),
      item('z', 'Apple'),
      item('m', 'banana'),
    ]);
    expect(sorted.map((i) => i.id)).toEqual(['z', 'm', 'a']);
  });

  it('does not reorder the catalog it was given', () => {
    const catalog = [item('b', 'B'), item('a', 'A')];
    sortNavItemsByTitle(catalog);
    expect(catalog.map((i) => i.id)).toEqual(['b', 'a']);
  });

  it('gives no items for a missing catalog', () => {
    expect(sortNavItemsByTitle(undefined)).toEqual([]);
    expect(sortNavItemsByTitle(null)).toEqual([]);
  });
});

describe('spacePageOfUrl', () => {
  it.each([
    ['/space/company/acme/lists', 'lists'],
    ['/space/company/acme/list/do/x1', 'list'],
    ['/space/team/devs/members?x=1', 'members'],
    ['/space/team/devs/contacts#top', 'contacts'],
    ['/space/team/devs', ''],
    ['/main', ''],
  ])('%s opens the %s page', (url, page) => {
    expect(spacePageOfUrl(url)).toBe(page);
  });
});
