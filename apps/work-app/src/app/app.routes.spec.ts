import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Route, Router } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';
import { authRoutes } from '@sneat/auth-ui';
// The single list of top-level paths sneat.work serves the app shell for
// (public/_redirects + _headers, enforced by the landings routing test).
// Imported, not copied, so this spec checks the list the edge really uses.
// landings/ is a separate Nx project with no npm-scoped entry point; this
// test-only import is the one deliberate exception to module boundaries.
// eslint-disable-next-line @nx/enforce-module-boundaries
import { APP_SHELL_PREFIXES } from '../../../../landings/app-shell-routes.mjs';
import {
  appRoutes,
  isWorkReturnPath,
  LOGIN_REDIRECT_INTENT_KEY,
  loginReturnsToWorkHome,
  WORK_APP_ROUTE_PREFIXES,
  workAppRoutes,
  withWorkLoginDefaults,
} from './app.routes';

@Component({ template: '' })
class BlankPageComponent {}

const topLevelPrefixes = (routes: readonly Route[]): string[] => [
  ...new Set(
    routes
      .map((route) => route.path?.split('/')[0] ?? '')
      .filter((prefix) => prefix && prefix !== '**'),
  ),
];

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

describe('sneat.work serves the app shell for every app route', () => {
  it("covers every top-level prefix of @sneat/auth-ui's real authRoutes", () => {
    const authPrefixes = topLevelPrefixes(authRoutes);
    // Positive control: this is the real, non-empty list.
    expect(authPrefixes).toEqual(
      expect.arrayContaining(['login', 'sign-in-from-email-link', 'sso']),
    );
    for (const prefix of authPrefixes) {
      expect(APP_SHELL_PREFIXES, `/${prefix}`).toContain(prefix);
    }
  });

  it('covers every top-level prefix of the routes the app boots with', () => {
    const prefixes = topLevelPrefixes(workAppRoutes());
    expect(prefixes).toEqual(expect.arrayContaining(['main', 'login']));
    for (const prefix of prefixes) {
      expect(APP_SHELL_PREFIXES, `/${prefix}`).toContain(prefix);
    }
  });

  it('accepts post-login targets only under app-shell prefixes', () => {
    expect(WORK_APP_ROUTE_PREFIXES).toEqual(
      expect.arrayContaining(['main', 'my', 'space', 'spaces', 'sso']),
    );
    for (const prefix of WORK_APP_ROUTE_PREFIXES) {
      expect(APP_SHELL_PREFIXES, `/${prefix}`).toContain(prefix);
    }
  });
});

describe('unrouted app paths', () => {
  // The real route list, with lazy pages and guards swapped for a blank page
  // so the router resolves URLs without loading features or auth.
  const blank = (routes: readonly Route[]): Route[] =>
    routes.map((route) =>
      route.redirectTo !== undefined
        ? route
        : {
            path: route.path,
            ...(route.pathMatch ? { pathMatch: route.pathMatch } : {}),
            component: BlankPageComponent,
          },
    );

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [provideRouter(blank(workAppRoutes()))],
    });
  });

  const navigate = async (url: string): Promise<string> => {
    const router = TestBed.inject(Router);
    await router.navigateByUrl(url);
    return router.url;
  };

  it('ends with the ** fallback, after the auth routes', () => {
    const routes = workAppRoutes();
    expect(routes[routes.length - 1]).toEqual({
      path: '**',
      redirectTo: 'main',
    });
    expect(routes.filter((r) => r.path === '**')).toHaveLength(1);
    expect(routes.findIndex((r) => r.path === 'login')).toBeGreaterThan(
      routes.findIndex((r) => r.path === 'main'),
    );
    // Booted with auth-ui's real routes, the login one guarded.
    expect(routes.find((r) => r.path === 'login')?.canActivate).toContain(
      loginReturnsToWorkHome,
    );
  });

  it('redirects /spaces, /space and unknown paths to /main', async () => {
    for (const url of [
      '/spaces',
      '/space',
      '/space/company',
      '/main/nope',
      '/my/nope',
      '/nope',
    ]) {
      expect(await navigate(url), url).toBe('/main');
    }
  });

  it('keeps routed app paths, including auth-ui routes under /spaces', async () => {
    for (const url of [
      '/main',
      '/my',
      '/space/company/acme',
      '/spaces/acme/settings/sso',
      '/sso/setup',
      '/sign-in-from-email-link',
    ]) {
      expect(await navigate(url), url).toBe(url);
    }
  });
});

describe('isWorkReturnPath', () => {
  it('accepts Sneat Work destinations', () => {
    for (const path of [
      '/main',
      '/my',
      '/my?tab=1',
      '/space/company/acme',
      '/space/team/devs/lists',
      '/spaces/acme/settings/sso',
      '/sso/setup',
    ]) {
      expect(isWorkReturnPath(path), path).toBe(true);
    }
  });

  it('rejects sign-in steps, landing pages and non-app paths', () => {
    for (const path of [
      '/',
      '/login',
      '/login/',
      '/login?mode=sign-up',
      '/signed-out',
      '/sign-in-from-email-link',
      '/sso',
      '/sso/callback',
      '/en/team/',
      '/en',
      '/landing',
      '/team',
      '/app-shell',
      '/mainx',
      // Normalised and decoded before the check, as the login page navigates.
      '/main/../login',
      '/%6Cogin',
      '/%2F%2Fevil.com',
      // Unsafe for the login page itself.
      '//evil.com',
      'main',
      '/main#x',
      '/x?code=1',
      undefined,
      42,
    ]) {
      expect(isWorkReturnPath(path), String(path)).toBe(false);
    }
  });
});

describe('login returns to the Work home', () => {
  beforeEach(() => {
    sessionStorage.clear();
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

  afterEach(() => sessionStorage.clear());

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

  it('keeps an explicit returnTo', async () => {
    expect(await navigate('/login?returnTo=%2Fmy')).toBe(
      '/login?returnTo=%2Fmy',
    );
    expect(await navigate('/login?returnTo=%2Fmy%3Ftab%3D1')).toBe(
      '/login?returnTo=%2Fmy%3Ftab%3D1',
    );
  });

  it('turns the auth guard #/<path> into returnTo and drops the fragment', async () => {
    // The login page reads the raw location.hash, which an OAuth redirect may
    // drop or rewrite; a returnTo query parameter survives.
    expect(await navigate('/login#/space/company/acme')).toBe(
      '/login?returnTo=%2Fspace%2Fcompany%2Facme',
    );
    expect(await navigate('/login?mode=sign-up#/my')).toBe(
      '/login?mode=sign-up&returnTo=%2Fmy',
    );
    // The fragment wins over returnTo, as on the login page.
    expect(await navigate('/login?returnTo=%2Fmain#/my')).toBe(
      '/login?returnTo=%2Fmy',
    );
  });

  it('handles a percent-encoded #/ fragment the same way', async () => {
    // The router decodes the fragment to '/my'; the login page would test the
    // raw '#%2Fmy' and miss it. As returnTo, both agree.
    expect(await navigate('/login#%2Fmy')).toBe('/login?returnTo=%2Fmy');
    expect(await navigate('/login#%2Fspace%2Fteam%2Fdevs')).toBe(
      '/login?returnTo=%2Fspace%2Fteam%2Fdevs',
    );
  });

  it('rejects sign-in steps and landing pages as targets', async () => {
    for (const target of [
      '/login',
      '/signed-out',
      '/sign-in-from-email-link',
      '/sso',
      '/en/team/',
      '/',
    ]) {
      expect(
        await navigate(`/login?returnTo=${encodeURIComponent(target)}`),
        target,
      ).toBe('/login?returnTo=%2Fmain');
      expect(await navigate(`/login#${target}`), `#${target}`).toBe(
        '/login?returnTo=%2Fmain',
      );
    }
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
    // A safe returnTo still wins over an unsafe fragment, which is dropped.
    expect(await navigate('/login?returnTo=%2Fmy#//evil.com')).toBe(
      '/login?returnTo=%2Fmy',
    );
  });

  describe("auth-ui's saved OAuth target (sessionStorage)", () => {
    const saveIntent = (intent: unknown) =>
      sessionStorage.setItem(
        LOGIN_REDIRECT_INTENT_KEY,
        typeof intent === 'string' ? intent : JSON.stringify(intent),
      );
    const minutesAgo = (minutes: number) => Date.now() - minutes * 60_000;

    it('keeps a valid, unexpired target instead of /main, without removing it', async () => {
      // An OAuth redirect came back to a bare /login (the #/... was lost).
      const intent = JSON.stringify({
        createdAt: minutesAgo(2),
        returnTo: '/space/team/devs',
      });
      saveIntent(intent);
      expect(await navigate('/login')).toBe(
        '/login?returnTo=%2Fspace%2Fteam%2Fdevs',
      );
      // The login page consumes it itself.
      expect(sessionStorage.getItem(LOGIN_REDIRECT_INTENT_KEY)).toBe(intent);
    });

    it('ranks below a usable fragment or returnTo, as on the login page', async () => {
      saveIntent({ createdAt: minutesAgo(1), returnTo: '/space/team/devs' });
      expect(await navigate('/login?returnTo=%2Fmy')).toBe(
        '/login?returnTo=%2Fmy',
      );
      expect(await navigate('/login#/my')).toBe('/login?returnTo=%2Fmy');
      // An unusable returnTo falls through to the saved target.
      expect(await navigate('/login?returnTo=%2Fen%2Fteam%2F')).toBe(
        '/login?returnTo=%2Fspace%2Fteam%2Fdevs',
      );
    });

    it.each([
      [
        'expired (over 10 minutes)',
        { createdAt: minutesAgo(11), returnTo: '/my' },
      ],
      ['future-dated', { createdAt: Date.now() + 60_000, returnTo: '/my' }],
      ['without createdAt', { returnTo: '/my' }],
      ['a landing page', { createdAt: minutesAgo(1), returnTo: '/en/team/' }],
      ['the login page', { createdAt: minutesAgo(1), returnTo: '/login' }],
      ['unsafe', { createdAt: minutesAgo(1), returnTo: '//evil.com' }],
      ['not a string', { createdAt: minutesAgo(1), returnTo: 42 }],
      ['malformed JSON', '{not json'],
      ['JSON null', 'null'],
    ])('ignores a saved target that is %s', async (_, intent) => {
      saveIntent(intent);
      expect(await navigate('/login')).toBe('/login?returnTo=%2Fmain');
      expect(sessionStorage.getItem(LOGIN_REDIRECT_INTENT_KEY)).not.toBeNull();
    });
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
