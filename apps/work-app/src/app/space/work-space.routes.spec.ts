import { reflectComponentType } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { By } from '@angular/platform-browser';
import { PRIMARY_OUTLET, Router } from '@angular/router';
import { AlertController } from '@ionic/angular/alert-controller';
import { ToastController } from '@ionic/angular/toast-controller';
import { SneatApiService, SneatFirestoreService } from '@sneat/api';
import { SneatAuthStateService, SneatUserService } from '@sneat/auth-core';
import {
  SCRUMUS_SPACE_TYPES,
  ScrumService,
} from '@sneat/ext-scrumspace-dailyscrum';
import {
  RETROSPECTUS_SPACE_TYPES,
  RetrospectiveService,
  retrospectusRoutes,
} from '@sneat/ext-scrumspace-retrospectives';
import { RitualPulseService } from '@sneat/extension-meetingus-ui';
import { SpaceService } from '@sneat/space-services';
import { BehaviorSubject, NEVER, of } from 'rxjs';
import { vi } from 'vitest';
import type { ComponentFixture } from '@angular/core/testing';
import { App } from '../app';
import { workAppProviders } from '../app.config';
import {
  RETRO_PATHS,
  RETRO_SPACE_TYPES,
  STANDUP_SPACE_TYPES,
  workSpaceNavItems,
} from './work-space-nav-items';
import { matchRetroPages, workSpaceRoutes } from './work-space.routes';
import { CONTACTS_ROLE_TABS } from '@sneat/extension-contactus-ui';
import { workSpaceContactsRoleTabs } from './work-contacts-role-tabs';

// The daily standup pages come from @sneat/ext-scrumspace-dailyscrum. They
// provide their own ClassName and TimerFactory, and inject SpaceService (from
// the space shell route) and RandomIdService (root). Boot the real app with the
// real provider composition (main.ts' workAppProviders, the real routes and
// guards) and open the pages: a provider missing anywhere in that chain fails
// here. Only auth/user state, the HTTP API, Firestore reads and overlays are
// stubbed.

const space = (title: string, type: string, userContactID: string) => ({
  title,
  type,
  roles: ['creator'],
  userContactID,
});

const authState = {
  status: 'authenticated',
  user: {
    uid: 'u1',
    isAnonymous: false,
    emailVerified: true,
    providerData: [],
  },
  record: {
    title: 'Test User',
    spaces: {
      acme: space('Acme', 'company', 'm1'),
      rocket: space('Rocket', 'team', 'm2'),
      fam: space('Fam', 'family', 'm3'),
      me: space('Me', 'personal', 'm4'),
      chess: space('Chess', 'club', 'm5'),
    },
  },
  userRecordStatus: 'ready',
};

const flush = () => new Promise((resolve) => setTimeout(resolve));

async function settle(fixture: ComponentFixture<App>) {
  for (let i = 0; i < 3; i++) {
    fixture.detectChanges();
    await flush();
  }
}

async function bootAt(url: string) {
  TestBed.configureTestingModule({
    imports: [App],
    providers: [
      ...workAppProviders(),
      {
        provide: SneatAuthStateService,
        useValue: {
          authStatus: of('authenticated'),
          authState: of(authState),
          authUser: of(authState.user),
          fbAuth: undefined,
          rememberPendingCredentialLink: () => true,
          onRedirectSignInResult: vi.fn(),
          onRedirectSignInError: vi.fn(),
        },
      },
      {
        provide: SneatUserService,
        useValue: {
          userState: new BehaviorSubject<unknown>(authState),
          userChanged: new BehaviorSubject<string | undefined>('u1'),
          currentUserID: 'u1',
          retryUserRecordInitialization: vi.fn(),
        },
      },
      {
        provide: SneatApiService,
        useValue: { post: vi.fn(() => NEVER), get: vi.fn(() => NEVER) },
      },
      {
        // ErrorLogger shows a toast for each logged error.
        provide: ToastController,
        useValue: {
          create: vi.fn().mockResolvedValue({ present: vi.fn() }),
        },
      },
      { provide: AlertController, useValue: { create: vi.fn() } },
    ],
  });
  const fixture = TestBed.createComponent(App);
  fixture.detectChanges();
  const router = TestBed.inject(Router);
  const navigated = await router.navigateByUrl(url);
  await settle(fixture);
  return { fixture, router, navigated };
}

function spaceServiceOf(fixture: ComponentFixture<App>, selector: string) {
  const el = fixture.debugElement.query(By.css(selector));
  expect(el).not.toBeNull();
  return el.injector.get(SpaceService);
}

// The selector of the component the primary outlet's deepest route renders.
function routedPageSelector(router: Router) {
  let route = router.routerState.snapshot.root;
  for (;;) {
    const primary = route.children.find((c) => c.outlet === PRIMARY_OUTLET);
    if (!primary) break;
    route = primary;
  }
  return route.component
    ? reflectComponentType(route.component)?.selector
    : undefined;
}

function menuItemLabelled(fixture: ComponentFixture<App>, label: string) {
  const host = fixture.nativeElement as HTMLElement;
  return Array.from(host.querySelectorAll('work-space-menu ion-item')).find(
    (item) => item.textContent?.includes(label),
  ) as (HTMLElement & { href?: string }) | undefined;
}

const standupsMenuItem = (fixture: ComponentFixture<App>) =>
  menuItemLabelled(fixture, 'Daily standups');

describe('daily standup routes in the booted app', () => {
  beforeEach(() => {
    // Firestore reads never reach the network; the calls are recorded.
    for (const method of [
      'watchByID',
      'watchByDocRef',
      'getByDocRef',
      'watchSnapshotsByFilter',
      'watchByFilter',
    ] as const) {
      vi.spyOn(SneatFirestoreService.prototype, method).mockReturnValue(
        NEVER as never,
      );
    }
    vi.spyOn(ScrumService.prototype, 'watchScrum').mockReturnValue(NEVER);
    vi.spyOn(ScrumService.prototype, 'getScrums').mockReturnValue(NEVER);
    vi.spyOn(RetrospectiveService.prototype, 'watchRetro').mockReturnValue(
      NEVER,
    );
    vi.spyOn(
      RetrospectiveService.prototype,
      'watchUserRetroItems',
    ).mockReturnValue(NEVER);
    vi.spyOn(RetrospectiveService.prototype, 'getRetros').mockReturnValue(
      NEVER,
    );
    vi.spyOn(RitualPulseService.prototype, 'getConfig').mockReturnValue(NEVER);
    vi.spyOn(console, 'error');
  });

  afterEach(() => vi.restoreAllMocks());

  it("opens today's standup at /space/company/<id>/scrum", async () => {
    const { fixture, router, navigated } = await bootAt(
      '/space/company/acme/scrum',
    );
    expect(navigated).toBe(true);
    expect(router.url).toBe('/space/company/acme/scrum');
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('sneat-scrum-page')).not.toBeNull();
    // :spaceType/:spaceID reach the page through the lazy standup routes.
    expect(ScrumService.prototype.watchScrum).toHaveBeenCalledWith(
      'acme',
      expect.any(String),
    );
    expect(RitualPulseService.prototype.getConfig).toHaveBeenCalledWith('acme');
    expect(console.error).not.toHaveBeenCalled();
  });

  it('opens the standups history at /space/company/<id>/scrums', async () => {
    const { fixture, router, navigated } = await bootAt(
      '/space/company/acme/scrums',
    );
    expect(navigated).toBe(true);
    expect(router.url).toBe('/space/company/acme/scrums');
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('sneat-scrums-history')).not.toBeNull();
    expect(ScrumService.prototype.getScrums).toHaveBeenCalledWith('acme');
    expect(console.error).not.toHaveBeenCalled();
  });

  it('redirects a non-work space away from the standup page', async () => {
    const { fixture, router } = await bootAt('/space/family/fam/scrum');
    expect(router.url).toBe('/space/family/fam/lists');
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('sneat-scrum-page')).toBeNull();
    expect(ScrumService.prototype.watchScrum).not.toHaveBeenCalled();
  });

  it("gives both standup pages the space shell's one SpaceService", async () => {
    const { fixture, router } = await bootAt('/space/company/acme/scrum');
    const fromScrum = spaceServiceOf(fixture, 'sneat-scrum-page');
    await router.navigateByUrl('/space/company/acme/scrums');
    await settle(fixture);
    expect(spaceServiceOf(fixture, 'sneat-scrums-history')).toBe(fromScrum);
    // Not asserted: the menu and the published extension pages (listus,
    // contactus, calendarius, trackus) each get their own SpaceService,
    // because sneat-space-selector and the pages import SpaceServiceModule
    // (@sneat/space-components / the extensions) -- as in sneat-app. The
    // shell adds no further provider (see the providers test below).
  });

  describe('space menu', () => {
    const menuItems = (fixture: ComponentFixture<App>) =>
      Array.from(
        (fixture.nativeElement as HTMLElement).querySelectorAll(
          'work-space-menu sneat-space-extension-links ion-item',
        ),
      ) as (HTMLElement & { href?: string; lines?: string })[];

    it('lists the modules alphabetically by label in a company space', async () => {
      const { fixture } = await bootAt('/space/company/acme/lists');
      expect(menuItems(fixture).map((i) => i.textContent?.trim())).toEqual([
        'Calendar',
        'Contacts',
        'Daily standups',
        'Lists',
        'Members',
        'Retrospectives',
        'Trackers',
      ]);
    });

    it('draws no bottom line under the last item only', async () => {
      const { fixture } = await bootAt('/space/team/rocket/lists');
      const items = menuItems(fixture);
      const lines = items.map((i) => i.getAttribute('lines') ?? i.lines);
      expect(lines[lines.length - 1]).toBe('none');
      expect(lines.slice(0, -1)).not.toContain('none');
    });

    it('keeps the space selector above the items', async () => {
      const { fixture } = await bootAt('/space/company/acme/lists');
      const menu = (fixture.nativeElement as HTMLElement).querySelector(
        'work-space-menu',
      );
      const selector = menu?.querySelector('sneat-space-selector');
      const links = menu?.querySelector('sneat-space-extension-links');
      expect(selector).not.toBeNull();
      expect(
        selector &&
          links &&
          selector.compareDocumentPosition(links) &
            Node.DOCUMENT_POSITION_FOLLOWING,
      ).toBeTruthy();
    });

    it.each(workSpaceNavItems.map((i) => [i.title, i.path] as const))(
      '%s: a cold deep link to /space/company/acme/%s renders its page, and the menu item labelled so links there',
      async (title, path) => {
        const url = `/space/company/acme/${path}`;
        const { fixture, router, navigated } = await bootAt(url);
        expect(navigated).toBe(true);
        // Kept on its own URL (no redirect, no ** fallback to /main); a page
        // may add query params (the calendar adds ?tab=day).
        expect(router.url.split('?')[0]).toBe(url);
        // The page the route resolved to is actually rendered: its DI chain
        // resolved and its template ran under zoneless change detection.
        const selector = routedPageSelector(router);
        expect(selector).toBeTruthy();
        expect(selector).not.toBe('work-space-menu');
        const host = fixture.nativeElement as HTMLElement;
        expect(host.querySelector(selector as string)).not.toBeNull();
        // Matched by label, so a label pointing at another page fails.
        const item = menuItems(fixture).find(
          (i) => i.textContent?.trim() === title,
        );
        expect(item?.getAttribute('href') ?? item?.href).toBe(url);
        expect(console.error).not.toHaveBeenCalled();
      },
    );
  });

  it("gives the contacts pages a business's role tabs, not logistics ones", async () => {
    const { fixture, router } = await bootAt('/space/company/acme/contacts');
    const selector = routedPageSelector(router) as string;
    const page = fixture.debugElement.query(By.css(selector));
    expect(page).not.toBeNull();
    expect(page.injector.get(CONTACTS_ROLE_TABS)).toBe(
      workSpaceContactsRoleTabs,
    );
    expect(workSpaceContactsRoleTabs.company?.map((t) => t.title)).toEqual([
      'All',
      'Clients',
      'Suppliers',
    ]);
    expect(workSpaceContactsRoleTabs.team).toBeUndefined();
  });

  describe('Daily standups menu entry', () => {
    it("offers the standups for exactly the package's space types", () => {
      expect([...STANDUP_SPACE_TYPES].sort()).toEqual(
        [...SCRUMUS_SPACE_TYPES].sort(),
      );
    });

    it.each([
      ['company', 'acme'],
      ['team', 'rocket'],
    ])('is shown in a %s space and opens its standup', async (type, id) => {
      const { fixture } = await bootAt(`/space/${type}/${id}/lists`);
      const item = standupsMenuItem(fixture);
      expect(item).toBeDefined();
      const href = item?.getAttribute('href') ?? item?.href;
      expect(href).toBe(`/space/${type}/${id}/scrum`);
    });

    it.each([
      ['family', 'fam'],
      ['personal', 'me'],
      ['club', 'chess'],
    ])('is hidden in a %s space', async (type, id) => {
      const { fixture } = await bootAt(`/space/${type}/${id}/lists`);
      const host = fixture.nativeElement as HTMLElement;
      // The menu rendered (its Lists entry is there), without the standups.
      expect(host.querySelector('work-space-menu')).not.toBeNull();
      expect(host.querySelector('work-space-menu')?.textContent).toContain(
        'Lists',
      );
      expect(standupsMenuItem(fixture)).toBeUndefined();
    });
  });

  describe('retrospectives', () => {
    it.each([
      // No ?id=: the user's personal "upcoming" draft, kept on the page; no
      // space meeting doc is watched yet.
      ['/space/company/acme/retros', 'acme', undefined],
      // ?id=: that space meeting, live-read from Firestore.
      [
        '/space/team/rocket/retrospective?id=2026-12-13',
        'rocket',
        '2026-12-13',
      ],
    ])(
      'opens the retrospective page at %s',
      async (url, spaceID, meetingID) => {
        const { fixture, router, navigated } = await bootAt(url);
        expect(navigated).toBe(true);
        expect(router.url).toBe(url);
        const host = fixture.nativeElement as HTMLElement;
        // Rendered: the page's own ClassName resolved, and
        // :spaceType/:spaceID reached the page through the lazy routes.
        expect(host.querySelector('sneat-retrospective')).not.toBeNull();
        expect(host.querySelector('sneat-scrum-page')).toBeNull();
        expect(RitualPulseService.prototype.getConfig).toHaveBeenCalledWith(
          spaceID,
        );
        if (meetingID) {
          expect(
            RetrospectiveService.prototype.watchRetro,
          ).toHaveBeenCalledWith(spaceID, meetingID);
        } else {
          expect(
            RetrospectiveService.prototype.watchRetro,
          ).not.toHaveBeenCalled();
        }
        expect(console.error).not.toHaveBeenCalled();
      },
    );

    it('opens the retrospectives history page', async () => {
      const { fixture, router } = await bootAt(
        '/space/company/acme/retrospectives',
      );
      expect(router.url).toBe('/space/company/acme/retrospectives');
      const host = fixture.nativeElement as HTMLElement;
      expect(host.querySelector('sneat-retros-history')).not.toBeNull();
      expect(host.querySelector('sneat-retrospective')).toBeNull();
      expect(RetrospectiveService.prototype.getRetros).toHaveBeenCalledWith(
        'acme',
      );
      expect(console.error).not.toHaveBeenCalled();
    });

    it('redirects a non-work space away from the retrospective page', async () => {
      const { fixture, router } = await bootAt('/space/family/fam/retros');
      // The package guard bounces to the space, which opens its lists.
      expect(router.url).toBe('/space/family/fam/lists');
      const host = fixture.nativeElement as HTMLElement;
      expect(host.querySelector('sneat-retrospective')).toBeNull();
      expect(RitualPulseService.prototype.getConfig).not.toHaveBeenCalled();
      expect(console.error).not.toHaveBeenCalled();
    });

    it.each([
      ['retros', true],
      ['retrospective', true],
      ['scrum', false],
      ['scrums', false],
      ['lists', false],
      ['', false],
    ])(
      'matches the retrospectives branch on "%s": %s (no package load for other pages)',
      (path, expected) => {
        type Args = Parameters<typeof matchRetroPages>;
        const segments = (path ? [{ path }] : []) as unknown as Args[1];
        expect(
          matchRetroPages({}, segments, undefined as unknown as Args[2]),
        ).toBe(expected);
      },
    );

    it("offers the retrospectives for exactly the package's space types and paths", () => {
      expect([...RETRO_SPACE_TYPES].sort()).toEqual(
        [...RETROSPECTUS_SPACE_TYPES].sort(),
      );
      expect([...RETRO_PATHS].sort()).toEqual(
        retrospectusRoutes.map((r) => r.path).sort(),
      );
    });

    it.each([
      ['company', 'acme'],
      ['team', 'rocket'],
    ])(
      'menu entry is shown in a %s space and opens its retros',
      async (type, id) => {
        const { fixture } = await bootAt(`/space/${type}/${id}/lists`);
        const item = menuItemLabelled(fixture, 'Retrospectives');
        expect(item?.getAttribute('href') ?? item?.href).toBe(
          `/space/${type}/${id}/retros`,
        );
      },
    );

    it.each([
      ['family', 'fam'],
      ['personal', 'me'],
      ['club', 'chess'],
    ])('menu entry is hidden in a %s space', async (type, id) => {
      const { fixture } = await bootAt(`/space/${type}/${id}/lists`);
      expect(
        (fixture.nativeElement as HTMLElement).querySelector('work-space-menu')
          ?.textContent,
      ).toContain('Lists');
      expect(menuItemLabelled(fixture, 'Retrospectives')).toBeUndefined();
    });
  });

  it('provides SpaceService once, on the space shell, and loads the standups on demand', () => {
    const shell = workSpaceRoutes[0];
    expect(shell.providers).toContain(SpaceService);
    // No child route re-provides it (a second instance would double the
    // per-space Firestore watches).
    for (const child of shell.children ?? []) {
      expect(child.providers ?? []).not.toContain(SpaceService);
    }
    const lazy = (shell.children ?? []).filter((r) => r.loadChildren);
    expect(lazy.map((r) => r.path)).toEqual(['', '']);
    // retrospectives first, matched on their own paths only; then standups.
    const [retros, scrumus] = lazy;
    expect(retros.canMatch).toEqual([matchRetroPages]);
    expect(scrumus.canMatch).toBeUndefined();
    // Both packages' pages provide their own ClassName.
    expect(retros.providers).toBeUndefined();
    expect(scrumus.providers).toBeUndefined();
  });
});
