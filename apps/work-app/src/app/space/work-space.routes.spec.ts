import { TestBed } from '@angular/core/testing';
import { By } from '@angular/platform-browser';
import { Router } from '@angular/router';
import { AlertController } from '@ionic/angular/alert-controller';
import { ToastController } from '@ionic/angular/toast-controller';
import { SneatApiService, SneatFirestoreService } from '@sneat/api';
import { SneatAuthStateService, SneatUserService } from '@sneat/auth-core';
import { ScrumService } from '@sneat/ext-scrumspace-dailyscrum';
import { RitualPulseService } from '@sneat/extension-meetingus-ui';
import { SpaceService } from '@sneat/space-services';
import { BehaviorSubject, NEVER, of } from 'rxjs';
import { vi } from 'vitest';
import type { ComponentFixture } from '@angular/core/testing';
import { App } from '../app';
import { workAppProviders } from '../app.config';
import { workSpaceNavItems } from './work-space-nav-items';
import { workSpaceRoutes } from './work-space.routes';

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

function standupsMenuItem(fixture: ComponentFixture<App>) {
  const host = fixture.nativeElement as HTMLElement;
  return Array.from(host.querySelectorAll('work-space-menu ion-item')).find(
    (item) => item.textContent?.includes('Daily standups'),
  ) as (HTMLElement & { href?: string }) | undefined;
}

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
    // The published extension pages (listus, contactus, calendarius,
    // trackus) and the space selector in the menu import SpaceServiceModule,
    // so each gets its own instance from its standalone injector -- exactly
    // as in sneat-app. The shell adds no further provider for them.
    expect(spaceServiceOf(fixture, 'work-space-menu')).not.toBe(fromScrum);
    await router.navigateByUrl('/space/company/acme/lists');
    await settle(fixture);
    expect(spaceServiceOf(fixture, 'listus-lists-page')).not.toBe(fromScrum);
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
      '%s opens a mounted page at /space/company/acme/%s',
      async (_title, path) => {
        const { fixture, router } = await bootAt('/space/company/acme/lists');
        const item = menuItems(fixture).find((i) =>
          (i.getAttribute('href') ?? i.href)?.endsWith(`/${path}`),
        );
        expect(item?.getAttribute('href') ?? item?.href).toBe(
          `/space/company/acme/${path}`,
        );
        // Opening the page keeps its URL (no ** fallback to /main).
        await router.navigateByUrl(`/space/company/acme/${path}`);
        expect(router.url).toBe(`/space/company/acme/${path}`);
      },
    );
  });

  it("opens the listus lists page (the space's real lists) at lists", async () => {
    const { fixture } = await bootAt('/space/company/acme/lists');
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('listus-lists-page')).not.toBeNull();
  });

  describe('Daily standups menu entry', () => {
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

  it('provides SpaceService once, on the space shell, and loads the standups on demand', () => {
    const shell = workSpaceRoutes[0];
    expect(shell.providers).toContain(SpaceService);
    // No child route re-provides it (a second instance would double the
    // per-space Firestore watches).
    for (const child of shell.children ?? []) {
      expect(child.providers ?? []).not.toContain(SpaceService);
    }
    const scrumus = shell.children?.find((r) => r.loadChildren);
    expect(scrumus?.path).toBe('');
    expect(scrumus?.providers).toBeUndefined();
  });
});
