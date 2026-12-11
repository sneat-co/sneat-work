import { TestBed } from '@angular/core/testing';
import { Router } from '@angular/router';
import { AlertController } from '@ionic/angular/alert-controller';
import { ToastController } from '@ionic/angular/toast-controller';
import { SneatApiService, SneatFirestoreService } from '@sneat/api';
import { SneatAuthStateService, SneatUserService } from '@sneat/auth-core';
import { ScrumService } from '@sneat/ext-scrumspace-dailyscrum';
import {
  RitualPulseService,
  TimerFactory,
} from '@sneat/extension-meetingus-ui';
import { SpaceService } from '@sneat/space-services';
import { BehaviorSubject, NEVER, of } from 'rxjs';
import { vi } from 'vitest';
import { App } from '../app';
import { workAppProviders } from '../app.config';
import { workSpaceRoutes } from './work-space.routes';

// The daily standup pages come from @sneat/ext-scrumspace-dailyscrum and
// inject what sneat-app's space shell provides (SpaceService, TimerFactory,
// ClassName, RandomIdService). Boot the real app with the real provider
// composition (main.ts' workAppProviders, the real routes and guards) and open
// both pages: a provider missing anywhere in that chain fails here with NG0201.
// Only auth/user state, the HTTP API, Firestore reads and overlays are stubbed.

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
      acme: {
        title: 'Acme',
        type: 'company',
        roles: ['creator'],
        userContactID: 'm1',
      },
    },
  },
  userRecordStatus: 'ready',
};

const flush = () => new Promise((resolve) => setTimeout(resolve));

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
  for (let i = 0; i < 3; i++) {
    fixture.detectChanges();
    await flush();
  }
  return { fixture, router, navigated };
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
    expect(console.error).not.toHaveBeenCalledWith(
      expect.stringContaining('NG0201'),
      expect.anything(),
    );
  });

  it('opens the standups history at /space/company/<id>/scrums', async () => {
    const { fixture, router, navigated } = await bootAt(
      '/space/company/acme/scrums',
    );
    expect(navigated).toBe(true);
    expect(router.url).toBe('/space/company/acme/scrums');
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('sneat-scrums-history')).not.toBeNull();
  });

  it('provides the standup host services on the standup routes only', () => {
    const shell = workSpaceRoutes[0];
    const scrumusWrapper = shell.children?.find((r) =>
      r.children?.some((c) => c.path === 'scrum'),
    );
    expect(scrumusWrapper?.path).toBe('');
    expect(scrumusWrapper?.providers).toEqual(
      expect.arrayContaining([SpaceService]),
    );
    // dailyscrum 0.3.1's scrum page provides its own TimerFactory.
    expect(scrumusWrapper?.providers).not.toContain(TimerFactory);
    // Not on the shell: Work's own pages (lists, …) are not given a
    // SpaceService that watches every space of the user.
    expect(shell.providers).not.toContain(SpaceService);
  });
});
