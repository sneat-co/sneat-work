import { workRoutes } from './work-routing';

describe('workRoutes', () => {
  it('exposes the lists overview route', () => {
    expect(workRoutes.some((r) => r.path === 'lists')).toBe(true);
  });

  it('exposes the list detail route with listType + listID params', () => {
    expect(
      workRoutes.some((r) => r.path === 'list/:listType/:listID'),
    ).toBe(true);
  });

  it('lazy-loads every route via loadComponent', () => {
    for (const route of workRoutes) {
      expect(typeof route.loadComponent).toBe('function');
    }
  });
});
