import { sneatAuthGuard } from '@sneat/auth-core';
import { appRoutes } from './app.routes';

describe('appRoutes', () => {
  it('redirects the root path to the signed-in home at /main', () => {
    // sneat.work/ is the public landing; the app's home is /main (as in
    // sneat-app). In-app navigation to '/' (auth-ui's post-login fallback)
    // must still land on the home, so '' redirects rather than renders.
    const root = appRoutes.find((r) => r.path === '');
    expect(root?.pathMatch).toBe('full');
    expect(root?.redirectTo).toBe('main');
    expect(root?.loadComponent).toBeUndefined();
  });

  it('serves the guarded work home component at /main', () => {
    const main = appRoutes.find((r) => r.path === 'main');
    expect(main?.redirectTo).toBeUndefined();
    expect(typeof main?.loadComponent).toBe('function');
    // Unauthenticated visitors go to login instead of seeing the home.
    expect(main?.canActivate?.[0]).toBe(sneatAuthGuard);
  });

  it('mounts the space-scoped routes lazily', () => {
    const space = appRoutes.find((r) => r.path === 'space/:spaceType/:spaceID');
    expect(space).toBeDefined();
    expect(typeof space?.loadChildren).toBe('function');
  });

  it('sends signed-out visitors to the login page', () => {
    const signedOut = appRoutes.find((r) => r.path === 'signed-out');
    expect(signedOut?.redirectTo).toBe('login');
  });
});
