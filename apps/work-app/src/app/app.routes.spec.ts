import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';
import { authRoutes } from '@sneat/auth-ui';
import {
  appRoutes,
  loginReturnsToWorkHome,
  withWorkLoginDefaults,
} from './app.routes';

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
    expect(signedOut?.redirectTo).toBe('/login?returnTo=%2Fmain');
  });
});

describe('login returns to the Work home', () => {
  @Component({ template: '' })
  class BlankPageComponent {}

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideRouter([
          { path: 'elsewhere', component: BlankPageComponent },
          ...appRoutes.filter((r) => r.path === 'signed-out'),
          ...withWorkLoginDefaults([
            { path: 'login', component: BlankPageComponent },
          ]),
        ]),
      ],
    });
  });

  const navigate = async (url: string): Promise<string> => {
    const router = TestBed.inject(Router);
    // Each case enters /login from another page, as a real visit does.
    await router.navigateByUrl('/elsewhere');
    await router.navigateByUrl(url);
    return router.url;
  };

  it('signed-out lands on /login with returnTo=/main', async () => {
    expect(await navigate('/signed-out')).toBe('/login?returnTo=%2Fmain');
  });

  it('a bare /login defaults returnTo to /main, keeping other params', async () => {
    expect(await navigate('/login')).toBe('/login?returnTo=%2Fmain');
    expect(await navigate('/login?mode=sign-up')).toBe(
      '/login?mode=sign-up&returnTo=%2Fmain',
    );
    expect(await navigate('/login#action=x')).toBe(
      '/login?returnTo=%2Fmain#action=x',
    );
  });

  it('keeps an explicit target (returnTo or the auth guard #/<path>)', async () => {
    expect(await navigate('/login?returnTo=%2Fmy')).toBe(
      '/login?returnTo=%2Fmy',
    );
    expect(await navigate('/login?returnTo=%2Fmy%3Ftab%3D1')).toBe(
      '/login?returnTo=%2Fmy%3Ftab%3D1',
    );
    expect(await navigate('/login#/space/company/acme')).toBe(
      '/login#/space/company/acme',
    );
  });

  it('replaces a returnTo the login page would ignore with /main', async () => {
    // auth-ui's login page drops these (safeAuthReturnPath) and falls back to
    // the user's family space, so the guard must not treat them as targets.
    for (const returnTo of [
      '',
      'https://evil.com',
      '//evil.com',
      '/\\evil.com',
      'main',
      '/%2F%2Fevil.com',
      '/x?code=1',
    ]) {
      expect(
        await navigate(`/login?returnTo=${encodeURIComponent(returnTo)}`),
      ).toBe('/login?returnTo=%2Fmain');
    }
    expect(
      await navigate('/login?mode=sign-up&returnTo=https://evil.com'),
    ).toBe('/login?mode=sign-up&returnTo=%2Fmain');
  });

  it('drops an unsafe #/ fragment and returns to /main', async () => {
    expect(await navigate('/login#//evil.com')).toBe('/login?returnTo=%2Fmain');
    expect(await navigate('/login#/\\evil.com')).toBe(
      '/login?returnTo=%2Fmain',
    );
    // A safe returnTo still wins over an unsafe fragment, as on the login page.
    expect(await navigate('/login?returnTo=%2Fmy#//evil.com')).toBe(
      '/login?returnTo=%2Fmy#//evil.com',
    );
  });

  it("guards @sneat/auth-ui's real login route", () => {
    const login = withWorkLoginDefaults(authRoutes).find(
      (r) => r.path === 'login',
    );
    expect(login?.canActivate).toContain(loginReturnsToWorkHome);
    expect(typeof login?.loadComponent).toBe('function');
    // Other auth routes are untouched.
    const others = withWorkLoginDefaults(authRoutes).filter(
      (r) => r.path !== 'login',
    );
    expect(others).toEqual(authRoutes.filter((r) => r.path !== 'login'));
  });
});
