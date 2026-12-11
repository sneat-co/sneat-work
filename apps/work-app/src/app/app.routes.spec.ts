import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Route, Router } from '@angular/router';
import { sneatAuthGuard } from '@sneat/auth-core';
import { authRoutes } from '@sneat/auth-ui';
import { JoinSpacePageComponent } from '@sneat/extension-contactus-ui';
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
  emailLinkKeepsWorkReturnTo,
  loginReturnsToWorkHome,
  ssoKeepsExplicitReturnTo,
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

  it('mounts the contactus join page for mass-invite links, unguarded', async () => {
    // InviteLinksComponent links to join/<spaceType>?id=<spaceID>#pin=<pin>;
    // a visitor who is not signed in yet must reach the page.
    const join = appRoutes.find((r) => r.path === 'join/:spaceType');
    expect(join?.canActivate).toBeUndefined();
    expect(await join?.loadComponent?.()).toBe(JoinSpacePageComponent);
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
  // The real route tree, including lazy children (loadChildren is resolved),
  // with pages, guards and providers swapped for a blank page so the router
  // resolves URLs without rendering features or checking auth. Keeping the
  // child structure means a wildcard added inside the space routes later
  // would shadow auth-ui's space-scoped routes here too.
  const blank = async (routes: readonly Route[]): Promise<Route[]> =>
    Promise.all(
      routes.map(async (route): Promise<Route> => {
        if (route.redirectTo !== undefined) {
          return route;
        }
        let children = route.children;
        if (route.loadChildren) {
          const loaded: unknown = await route.loadChildren();
          if (!Array.isArray(loaded)) {
            throw new Error(`/${route.path}: loadChildren is not a Route[]`);
          }
          children = loaded as Route[];
        }
        const hasPage = !!(route.component || route.loadComponent);
        return {
          path: route.path,
          ...(route.pathMatch ? { pathMatch: route.pathMatch } : {}),
          ...(route.outlet ? { outlet: route.outlet } : {}),
          ...(hasPage || !children ? { component: BlankPageComponent } : {}),
          ...(children ? { children: await blank(children) } : {}),
        };
      }),
    );

  beforeEach(async () => {
    TestBed.configureTestingModule({
      providers: [provideRouter(await blank(workAppRoutes()))],
    });
  });

  /** The primary-outlet route config paths the router activated. */
  const activatedPaths = (): string[] => {
    const paths: string[] = [];
    let node = TestBed.inject(Router).routerState.snapshot.root.firstChild;
    while (node) {
      if (node.routeConfig?.path) paths.push(node.routeConfig.path);
      node = node.firstChild;
    }
    return paths;
  };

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
      '/space/company/acme/nope',
      '/space/company/acme/lists/nope',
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
      '/space/company/acme/lists',
      '/space/team/devs/list/buy/l1',
      '/spaces/acme/settings/sso',
      '/sso/setup',
      '/sign-in-from-email-link',
    ]) {
      expect(await navigate(url), url).toBe(url);
    }
    // A space opens on its lists (the space routes' own '' redirect).
    expect(await navigate('/space/company/acme')).toBe(
      '/space/company/acme/lists',
    );
  });

  it("routes auth-ui's pages to auth-ui, not to the space routes or **", async () => {
    for (const [url, path] of [
      [
        '/space/company/acme/settings/sso',
        'space/:spaceType/:spaceID/settings/sso',
      ],
      ['/spaces/acme/settings/sso', 'spaces/:spaceID/settings/sso'],
      ['/sso', 'sso'],
      ['/sso/callback', 'sso/callback'],
      ['/sso/setup', 'sso/setup'],
      ['/login', 'login'],
    ]) {
      expect(await navigate(url), url).toBe(url);
      expect(activatedPaths(), url).toEqual([path]);
    }
  });

  it('routes space pages through the lazy space routes', async () => {
    await navigate('/space/company/acme/lists');
    expect(activatedPaths()).toEqual(['space/:spaceType/:spaceID', 'lists']);
  });

  it('routes daily standups (scrum, scrums) through the space routes', async () => {
    for (const page of ['scrum', 'scrums']) {
      for (const space of ['/space/company/acme', '/space/team/devs']) {
        const url = `${space}/${page}`;
        expect(await navigate(url), url).toBe(url);
        expect(activatedPaths(), url).toEqual([
          'space/:spaceType/:spaceID',
          page,
        ]);
      }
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
      '/sso/setup?domain=acme.com',
      // Matrix parameters are ignored, not rejected.
      '/main;x=1',
      '/space;a=1/company/acme',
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
      // Matrix parameters are stripped per segment before the check.
      '/sso/callback;x=1',
      '/sso;x=1',
      '/login;x=1',
      '/signed-out;a=b/',
      // Named-outlet syntax the primary `**` fallback cannot catch.
      '/main/(aux:x)',
      '/my(menu:x)',
      '/main;x=1(aux:y)',
      '/main;(aux:y)',
      '/main;x=1(y',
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
            { path: 'sso', component: BlankPageComponent },
            { path: 'sign-in-from-email-link', component: BlankPageComponent },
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

  describe('same-route navigations (only the query or fragment changes)', () => {
    // No /elsewhere hop: the router stays on the same route config, where
    // Angular's default runGuardsAndResolvers ('paramsChange') would skip the
    // guards (e.g. the side menu's "Please sign in" link to /login while on
    // /login?returnTo=..., or Back/Forward between /login URLs).
    const go = async (url: string): Promise<string> => {
      const router = TestBed.inject(Router);
      await router.navigateByUrl(url);
      return router.url;
    };

    it('normalises every /login visit', async () => {
      expect(await go('/login?returnTo=%2Fmy')).toBe('/login?returnTo=%2Fmy');
      expect(await go('/login')).toBe('/login?returnTo=%2Fmain');
      expect(await go('/login#/space/company/acme')).toBe(
        '/login?returnTo=%2Fspace%2Fcompany%2Facme',
      );
      // sneatAuthGuard's redirect from /main while already on /login.
      expect(await go('/login#/main')).toBe('/login?returnTo=%2Fmain');
      expect(await go('/login?returnTo=%2Fen%2Fteam%2F')).toBe(
        '/login?returnTo=%2Fmain',
      );
      expect(await go('/login?mode=sign-up')).toBe(
        '/login?mode=sign-up&returnTo=%2Fmain',
      );
    });

    it('normalises every /sso visit', async () => {
      expect(await go('/sso')).toBe('/sso');
      expect(await go('/sso?returnTo=%2Fmain')).toBe('/sso');
      expect(await go('/sso?returnTo=%2Fspace%2Fcompany%2Facme')).toBe(
        '/sso?returnTo=%2Fspace%2Fcompany%2Facme',
      );
      expect(await go('/sso?returnTo=%2Flogin')).toBe('/sso');
    });

    it('normalises every email-link visit', async () => {
      expect(await go('/sign-in-from-email-link?oobCode=c1')).toBe(
        '/sign-in-from-email-link?oobCode=c1',
      );
      expect(
        await go('/sign-in-from-email-link?oobCode=c2&returnTo=%2Flogin'),
      ).toBe('/sign-in-from-email-link?oobCode=c2');
    });
  });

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

  describe('Company SSO (/sso) keeps only an explicit Work target', () => {
    it('drops the default /main, so an unconfigured domain goes on to SSO setup', async () => {
      // auth-ui's SsoLoginPageComponent prefers returnTo over
      // /sso/setup?domain=<domain>; the login page's SSO button forwards the
      // login page's returnTo, which the login guard defaults to /main.
      expect(await navigate('/login')).toBe('/login?returnTo=%2Fmain');
      expect(await navigate('/sso?returnTo=%2Fmain')).toBe('/sso');
      expect(await navigate('/sso?domain=acme.com&returnTo=%2Fmain#x')).toBe(
        '/sso?domain=acme.com#x',
      );
    });

    it('keeps an explicit deep link', async () => {
      for (const url of [
        '/sso',
        '/sso?returnTo=%2Fspace%2Fcompany%2Facme',
        '/sso?returnTo=%2Fmy%3Ftab%3D1',
        '/sso?returnTo=%2Fsso%2Fsetup%3Fdomain%3Dacme.com',
      ]) {
        expect(await navigate(url), url).toBe(url);
      }
    });

    it('drops a returnTo that is not a Work destination', async () => {
      for (const returnTo of [
        '/login',
        '/signed-out',
        '/sso',
        '/en/team/',
        '/',
        '//evil.com',
        '/sso/callback;x=1',
      ]) {
        expect(
          await navigate(`/sso?returnTo=${encodeURIComponent(returnTo)}`),
          returnTo,
        ).toBe('/sso');
      }
      expect(await navigate('/sso?returnTo=%2Fmy&returnTo=%2Fmain')).toBe(
        '/sso',
      );
    });
  });

  describe('email-link sign-in keeps only a Work target', () => {
    it('keeps a Work destination, /main included, and the link parameters', async () => {
      for (const url of [
        '/sign-in-from-email-link?oobCode=c1&returnTo=%2Fmain',
        '/sign-in-from-email-link?oobCode=c1&returnTo=%2Fspace%2Fteam%2Fdevs',
        '/sign-in-from-email-link?oobCode=c1',
      ]) {
        expect(await navigate(url), url).toBe(url);
      }
    });

    it('drops a sign-in step or landing page as returnTo', async () => {
      for (const returnTo of [
        '/login',
        '/en/team/',
        '/sign-in-from-email-link',
      ]) {
        expect(
          await navigate(
            `/sign-in-from-email-link?oobCode=c1&returnTo=${encodeURIComponent(returnTo)}`,
          ),
          returnTo,
        ).toBe('/sign-in-from-email-link?oobCode=c1');
      }
    });
  });

  it("guards @sneat/auth-ui's real login, SSO and email-link routes", () => {
    const guarded = withWorkLoginDefaults(authRoutes);
    const guardOf = (path: string) =>
      guarded.find((r) => r.path === path)?.canActivate;
    expect(guardOf('login')).toContain(loginReturnsToWorkHome);
    expect(guardOf('sso')).toContain(ssoKeepsExplicitReturnTo);
    expect(guardOf('sign-in-from-email-link')).toContain(
      emailLinkKeepsWorkReturnTo,
    );
    for (const path of ['login', 'sso', 'sign-in-from-email-link']) {
      const route = guarded.find((r) => r.path === path);
      expect(typeof route?.loadComponent, path).toBe('function');
      // Guards re-run when only the query or fragment changes.
      expect(route?.runGuardsAndResolvers, path).toBe('always');
    }
    // Other auth routes are untouched.
    const isGuarded = (r: Route) =>
      ['login', 'sso', 'sign-in-from-email-link'].includes(r.path ?? '');
    expect(guarded.filter((r) => !isGuarded(r))).toEqual(
      authRoutes.filter((r) => !isGuarded(r)),
    );
  });
});
