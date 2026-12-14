import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { AlertController } from '@ionic/angular/alert-controller';
import { NavController } from '@ionic/angular/nav-controller';
import { ToastController } from '@ionic/angular/toast-controller';
import { SneatApiService, SneatFirestoreService } from '@sneat/api';
import { getStandardSneatProviders } from '@sneat/app';
import { SneatAuthStateService, SneatUserService } from '@sneat/auth-core';
import { SpaceService } from '@sneat/space-services';
import { BehaviorSubject, NEVER, of, throwError } from 'rxjs';
import { MockInstance, vi } from 'vitest';
import { workAppEnvironmentConfig } from '../../environments/environment';
import { App } from '../app';
import { workAppProviders } from '../app.config';
import { WorkHomePageComponent } from './work-home-page.component';

@Component({ template: '' })
class BlankPageComponent {}

const authenticated = (record: unknown, userRecordStatus = 'ready') => ({
  status: 'authenticated',
  user: {
    uid: 'u1',
    isAnonymous: false,
    emailVerified: true,
    providerData: [],
  },
  record,
  userRecordStatus,
});

const userRecord = {
  title: 'Test User',
  spaces: {
    fam: { title: 'Family', type: 'family', roles: ['creator'] },
    acme: { title: 'Acme', type: 'company', roles: ['creator'] },
    cafe: {
      title: 'Board Game Cafe',
      type: 'company',
      roles: ['creator'],
      modules: ['gametable'],
    },
    devs: {
      title: 'Developers',
      type: 'team',
      roles: ['creator'],
      parentSpaceID: 'acme',
    },
  },
};

const flush = () => new Promise((resolve) => setTimeout(resolve));

// Renders the home page for an AUTHENTICATED user with family, company and team
// spaces, using the REAL provider set (no component-provider overrides), so a
// missing provider surfaces here as NG0201 and a per-space read is observed.
// Only the user record (SneatUserService), the HTTP API (SneatApiService), the
// Firestore watch entry point and the Ionic overlay controllers are stubbed.
/**
 * Every Firestore read entry point of @sneat/api's SneatFirestoreService
 * (0.27.54; it has no getByID or watchCollection). Each is stubbed to never
 * emit, so nothing reaches the network and any call is recorded.
 */
const FIRESTORE_READS = [
  'watchByID',
  'watchByDocRef',
  'getByDocRef',
  'watchSnapshotsByFilter',
  'watchByFilter',
] as const;

const spyOnFirestoreReads = () =>
  Object.fromEntries(
    FIRESTORE_READS.map((method) => [
      method,
      vi
        .spyOn(SneatFirestoreService.prototype, method)
        .mockReturnValue(NEVER as never),
    ]),
  ) as unknown as Record<(typeof FIRESTORE_READS)[number], MockInstance>;

const firestoreReadCalls = (spies: Record<string, MockInstance>) =>
  Object.entries(spies)
    .filter(([, spy]) => spy.mock.calls.length)
    .map(([method, spy]) => `${method} x${spy.mock.calls.length}`);

describe('WorkHomePageComponent', () => {
  let userState$: BehaviorSubject<unknown>;
  let firestoreReads: ReturnType<typeof spyOnFirestoreReads>;
  let watchByID: MockInstance;
  const apiPost = vi.fn();
  const retryUserRecord = vi.fn();
  const toastCreate = vi.fn();
  const alertCreate = vi.fn();

  beforeEach(() => {
    userState$ = new BehaviorSubject<unknown>(authenticated(userRecord));
    apiPost.mockReset();
    retryUserRecord.mockReset();
    toastCreate
      .mockReset()
      .mockImplementation(async () => ({ present: async () => undefined }));
    alertCreate
      .mockReset()
      .mockImplementation(async () => ({ present: async () => undefined }));
    // The library's per-space Firestore entry point is SpaceService →
    // subscribeForSpaceChanges → SneatFirestoreService.watchByID; the other
    // read methods are spied too, so a one-shot get or a query is caught.
    firestoreReads = spyOnFirestoreReads();
    watchByID = firestoreReads.watchByID;
    TestBed.configureTestingModule({
      imports: [WorkHomePageComponent],
      providers: [
        ...getStandardSneatProviders(workAppEnvironmentConfig),
        provideRouter([
          { path: 'main', component: BlankPageComponent },
          { path: 'my/plan', component: BlankPageComponent },
          { path: 'space/:spaceType/:spaceID', component: BlankPageComponent },
        ]),
        {
          provide: SneatUserService,
          useValue: {
            userState: userState$,
            currentUserID: 'u1',
            retryUserRecordInitialization: retryUserRecord,
          },
        },
        { provide: SneatApiService, useValue: { post: apiPost } },
        { provide: ToastController, useValue: { create: toastCreate } },
        { provide: AlertController, useValue: { create: alertCreate } },
      ],
    });
  });

  afterEach(() => {
    vi.restoreAllMocks();
  });

  const createFixture = () => {
    const fixture = TestBed.createComponent(WorkHomePageComponent);
    fixture.detectChanges();
    return fixture;
  };
  const render = (): HTMLElement =>
    createFixture().nativeElement as HTMLElement;

  const companyItems = (host: HTMLElement) =>
    [
      ...host.querySelectorAll('ion-card')[0].querySelectorAll('ion-item'),
    ].filter((item) => item.hasAttribute('tappable'));

  it('opens plans without waiting for spaces or requesting billing data', async () => {
    userState$.next(authenticated(undefined, 'loading'));
    const plans = render().querySelector<HTMLElement>('ion-header ion-button');
    expect(plans?.textContent?.trim()).toBe('Plans');
    plans?.click();
    await flush();
    expect(TestBed.inject(Router).url).toBe('/my/plan');
    expect(firestoreReadCalls(firestoreReads)).toEqual([]);
    expect(apiPost).not.toHaveBeenCalled();
  });

  it('groups work spaces under "My companies" and "My teams"', () => {
    const host = render();
    const cards = host.querySelectorAll('ion-card');
    expect(cards[0].querySelector('ion-item-divider')?.textContent).toContain(
      'My companies',
    );
    expect(cards[1].querySelector('ion-item-divider')?.textContent).toContain(
      'My teams',
    );
    expect(cards[0].textContent).toContain('Acme');
    expect(cards[0].textContent).toContain('Board Game Cafe');
    expect(cards[1].textContent).toContain('Developers');
    expect(cards[1].textContent).toContain('Team of Acme');
  });

  it('hides non-work spaces and points to Sneat App for them', () => {
    const host = render();
    expect(host.textContent).not.toContain('Family');
    expect(host.textContent).toContain('Sneat App');
    expect(host.textContent).not.toContain('Sneat.app');
  });

  it('is titled "Sneat Work"', () => {
    const host = render();
    expect(host.querySelector('ion-title')?.textContent?.trim()).toBe(
      'Sneat Work',
    );
  });

  it('has a light header toolbar, like every Sneat content page', () => {
    // sneat-specs frontend-ux hard rule 2: content-page headers are light.
    const host = render();
    expect(
      host.querySelector('ion-header ion-toolbar')?.getAttribute('color'),
    ).toBe('light');
  });

  it('shows the product badge of a company registered by a niche product', () => {
    const host = render();
    const badges = [...host.querySelectorAll('ion-badge')].map((b) =>
      b.textContent?.trim(),
    );
    expect(badges).toEqual(['GameTable']);
  });

  describe('one Firestore read (the user record)', () => {
    it('opens no per-space watch and instantiates no SpaceService', async () => {
      const fixture = createFixture();
      // A user-record update must not start per-space reads either.
      userState$.next(authenticated({ ...userRecord }));
      fixture.detectChanges();
      await flush();
      expect(firestoreReadCalls(firestoreReads)).toEqual([]);
      expect(fixture.debugElement.injector.get(SpaceService, null)).toBeNull();
    });

    it('positive control: the library SpaceService would watch every space', () => {
      // Proves the spy above observes the leak it guards against: constructing
      // @sneat/space-services' SpaceService with the same user record opens a
      // watch on spaces/<id> for every space the user has.
      TestBed.runInInjectionContext(() => new SpaceService());
      const watched = watchByID.mock.calls.map(([collection, id]) => [
        (collection as { path?: string }).path,
        id,
      ]);
      expect(watched).toEqual(
        expect.arrayContaining([
          ['spaces', 'acme'],
          ['spaces', 'cafe'],
          ['spaces', 'devs'],
          ['spaces', 'fam'],
        ]),
      );
    });
  });

  describe('user record failed to load', () => {
    const expectErrorWithRetry = (host: HTMLElement) => {
      expect(host.querySelector('ion-skeleton-text')).toBeNull();
      expect(host.textContent).toContain('Could not load your spaces');
      expect(host.textContent).not.toContain('No companies yet');
      const retry = host.querySelector<HTMLElement>(
        'ion-button[data-testid="retry-user-record"]',
      );
      expect(retry).not.toBeNull();
      retry?.click();
      expect(retryUserRecord).toHaveBeenCalledTimes(1);
    };

    const expectSkeleton = (host: HTMLElement) => {
      expect(host.querySelector('ion-skeleton-text')).not.toBeNull();
      expect(host.textContent).not.toContain('Could not load your spaces');
      expect(host.textContent).not.toContain('No companies yet');
    };

    it('shows an error with a retry instead of a skeleton forever', () => {
      userState$.next(authenticated(undefined, 'failed'));
      expectErrorWithRetry(render());
    });

    it('shows the skeleton while the record is still loading', () => {
      userState$.next(authenticated(undefined, 'loading'));
      expectSkeleton(render());
    });

    // auth-core's SneatUserService emits a placeholder record ({ title }) for
    // a new user while it creates the real one, and keeps it when that fails.
    const placeholder = { title: 'Test User' };

    it('shows the error and Retry when record creation failed (placeholder record)', () => {
      userState$.next(authenticated(placeholder, 'failed'));
      expectErrorWithRetry(render());
    });

    it('shows the skeleton, not empty groups, while the record is being created', () => {
      userState$.next(authenticated(placeholder, 'loading'));
      expectSkeleton(render());
    });
  });

  describe('space rows', () => {
    it('link to the space page with routerLink only (no click handler)', async () => {
      const fixture = createFixture();
      const router = TestBed.inject(Router);
      const navigateByUrl = vi.spyOn(router, 'navigateByUrl');
      const acme = companyItems(fixture.nativeElement).find((item) =>
        item.textContent?.includes('Acme'),
      );
      expect(acme).toBeDefined();
      acme?.click();
      await flush();
      expect(navigateByUrl).toHaveBeenCalledTimes(1);
      const [url, extras] = navigateByUrl.mock.calls[0];
      expect(router.serializeUrl(url as never)).toBe('/space/company/acme');
      expect(extras).toEqual(
        expect.objectContaining({
          state: {
            space: {
              id: 'acme',
              type: 'company',
              brief: { title: 'Acme', type: 'company' },
            },
          },
        }),
      );
    });

    it('leaves a modifier-click to the browser (new tab), not the router', async () => {
      const fixture = createFixture();
      const navigateByUrl = vi.spyOn(TestBed.inject(Router), 'navigateByUrl');
      const acme = companyItems(fixture.nativeElement)[0];
      acme.dispatchEvent(
        new MouseEvent('click', { bubbles: true, ctrlKey: true, button: 0 }),
      );
      await flush();
      expect(navigateByUrl).not.toHaveBeenCalled();
    });
  });

  describe('add company', () => {
    const createButton = (host: HTMLElement) =>
      [...host.querySelectorAll('ion-button')].find((b) =>
        b.textContent?.includes('Create'),
      ) as HTMLElement & { disabled?: boolean };

    /** Types into the real ion-input, as Ionic's value accessor reads it. */
    const typeName = (host: HTMLElement, value: string | null) => {
      const input = host.querySelector('ion-input') as HTMLElement & {
        value?: string | null;
      };
      input.value = value;
      input.dispatchEvent(new CustomEvent('ionInput'));
    };

    /** Opens the form, types the name (null first, as a cleared input
     * reports it) and clicks Create. */
    const startAdd = async (title: string) => {
      const fixture = createFixture();
      const host = fixture.nativeElement as HTMLElement;
      const addButton = [...host.querySelectorAll('ion-button')].find((b) =>
        b.textContent?.includes('Add'),
      ) as HTMLElement;
      addButton.click();
      fixture.detectChanges();
      // NgModel writes its initial value asynchronously.
      await flush();
      typeName(host, null);
      fixture.detectChanges();
      expect(createButton(host).disabled).toBe(true);
      typeName(host, title);
      fixture.detectChanges();
      expect(createButton(host).disabled).toBe(false);
      createButton(host).click();
      fixture.detectChanges();
      await flush();
      return fixture;
    };

    it('creates the company via the API and opens its page', async () => {
      const navCtrl = TestBed.inject(NavController);
      const navRoot = vi.spyOn(navCtrl, 'navigateRoot').mockResolvedValue(true);
      apiPost.mockReturnValue(
        of({ space: { id: 'new1', dbo: { type: 'company', title: 'NewCo' } } }),
      );
      await startAdd('  NewCo ');
      expect(apiPost).toHaveBeenCalledTimes(1);
      expect(apiPost).toHaveBeenCalledWith(
        'spaces/create_space',
        expect.objectContaining({ type: 'company', title: 'NewCo' }),
      );
      expect(
        (apiPost.mock.calls[0][1] as { requestID?: string }).requestID,
      ).toBeTruthy();
      expect(navRoot).toHaveBeenCalledWith(
        'space/company/new1',
        expect.objectContaining({
          state: {
            space: expect.objectContaining({
              id: 'new1',
              type: 'company',
              brief: { title: 'NewCo', type: 'company' },
            }),
          },
        }),
      );
      expect(toastCreate).not.toHaveBeenCalled();
      expect(firestoreReadCalls(firestoreReads)).toEqual([]);
    });

    it('keeps Create disabled for a blank name', async () => {
      const fixture = createFixture();
      const host = fixture.nativeElement as HTMLElement;
      (
        [...host.querySelectorAll('ion-button')].find((b) =>
          b.textContent?.includes('Add'),
        ) as HTMLElement
      ).click();
      fixture.detectChanges();
      await flush();
      typeName(host, '   ');
      fixture.detectChanges();
      expect(createButton(host).disabled).toBe(true);
    });

    const expectFailedCreate = (fixture: { nativeElement: unknown }) => {
      expect(toastCreate).toHaveBeenCalledWith(
        expect.objectContaining({
          message: 'Failed to create the company',
          color: 'danger',
        }),
      );
      // The form stays open with the typed name, ready to retry.
      const host = fixture.nativeElement as HTMLElement;
      expect(host.querySelector('ion-input')).not.toBeNull();
    };

    it('shows an error toast when creating fails', async () => {
      vi.spyOn(console, 'error').mockImplementation(() => undefined);
      apiPost.mockReturnValue(throwError(() => new Error('boom')));
      expectFailedCreate(await startAdd('NewCo'));
    });

    it.each([
      ['no space', {}],
      ['no space.id', { space: {} }],
      ['a blank space.id', { space: { id: '  ' } }],
    ])(
      'shows an error toast and opens nothing when the response has %s',
      async (_, response) => {
        vi.spyOn(console, 'error').mockImplementation(() => undefined);
        const navRoot = vi
          .spyOn(TestBed.inject(NavController), 'navigateRoot')
          .mockResolvedValue(true);
        apiPost.mockReturnValue(of(response));
        expectFailedCreate(await startAdd('NewCo'));
        expect(navRoot).not.toHaveBeenCalled();
      },
    );
  });

  describe('leave space', () => {
    const clickLeave = async () => {
      const fixture = createFixture();
      const navigateByUrl = vi.spyOn(TestBed.inject(Router), 'navigateByUrl');
      const acme = companyItems(fixture.nativeElement).find((item) =>
        item.textContent?.includes('Acme'),
      ) as HTMLElement;
      (acme.querySelector('ion-button[title="Leave"]') as HTMLElement).click();
      await flush();
      return { navigateByUrl };
    };

    it('asks for confirmation with an Ionic alert and does not open the space', async () => {
      const { navigateByUrl } = await clickLeave();
      expect(navigateByUrl).not.toHaveBeenCalled();
      expect(alertCreate).toHaveBeenCalledTimes(1);
      expect(alertCreate.mock.calls[0][0].message).toContain('Acme');
      expect(apiPost).not.toHaveBeenCalled();
    });

    it('leaves via the API once confirmed', async () => {
      apiPost.mockReturnValue(of(undefined));
      await clickLeave();
      const buttons = alertCreate.mock.calls[0][0].buttons as {
        text: string;
        role?: string;
        handler?: () => void;
      }[];
      buttons.find((b) => b.role !== 'cancel')?.handler?.();
      expect(apiPost).toHaveBeenCalledWith('space/leave_space', {
        spaceID: 'acme',
      });
    });

    it('does nothing when cancelled', async () => {
      await clickLeave();
      const buttons = alertCreate.mock.calls[0][0].buttons as {
        role?: string;
        handler?: () => void;
      }[];
      buttons.find((b) => b.role === 'cancel')?.handler?.();
      expect(apiPost).not.toHaveBeenCalled();
    });

    it('shows an error toast when leaving fails', async () => {
      vi.spyOn(console, 'error').mockImplementation(() => undefined);
      apiPost.mockReturnValue(throwError(() => new Error('nope')));
      await clickLeave();
      const buttons = alertCreate.mock.calls[0][0].buttons as {
        role?: string;
        handler?: () => void;
      }[];
      buttons.find((b) => b.role !== 'cancel')?.handler?.();
      await flush();
      expect(toastCreate).toHaveBeenCalledWith(
        expect.objectContaining({ message: 'Failed to leave Acme' }),
      );
    });
  });
});

// The whole booted app, not just the page: the real App (<work-root>, which
// extends BaseAppComponent and starts the authenticated lifecycle), the real
// provider composition of main.ts (workAppProviders: getStandardSneatProviders,
// the real routes with sneatAuthGuard), navigated to /main. Only the auth and
// user state, the HTTP API and the overlay controllers are stubbed. A per-space
// read added anywhere in that chain fails here.
describe('the booted app at /main', () => {
  afterEach(() => {
    vi.restoreAllMocks();
  });

  it('renders the home with no Firestore read beyond the user record', async () => {
    const reads = spyOnFirestoreReads();
    const authState = authenticated(userRecord);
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
            // The authenticated lifecycle completes a redirect sign-in on
            // start; with no Firebase Auth here getRedirectResult rejects,
            // which it hands to these.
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
            userChanged: of('u1'),
            currentUserID: 'u1',
            retryUserRecordInitialization: vi.fn(),
          },
        },
        { provide: SneatApiService, useValue: { post: vi.fn() } },
        { provide: ToastController, useValue: { create: vi.fn() } },
        { provide: AlertController, useValue: { create: vi.fn() } },
      ],
    });
    const fixture = TestBed.createComponent(App);
    fixture.detectChanges();
    const router = TestBed.inject(Router);
    await router.navigateByUrl('/main');
    for (let i = 0; i < 3; i++) {
      fixture.detectChanges();
      await flush();
    }
    const host = fixture.nativeElement as HTMLElement;
    // Positive control: the guard let us in and the home really rendered.
    expect(router.url).toBe('/main');
    expect(host.querySelector('work-home-page')).not.toBeNull();
    expect(host.textContent).toContain('My companies');
    expect(host.textContent).toContain('Board Game Cafe');
    expect(firestoreReadCalls(reads)).toEqual([]);
  });
});
