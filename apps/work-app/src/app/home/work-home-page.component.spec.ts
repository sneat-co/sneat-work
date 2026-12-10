import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { getStandardSneatProviders } from '@sneat/app';
import { SneatUserService } from '@sneat/auth-core';
import { SpaceService } from '@sneat/space-services';
import { BehaviorSubject, of } from 'rxjs';
import { vi } from 'vitest';
import { workAppEnvironmentConfig } from '../../environments/environment';
import { WorkHomePageComponent } from './work-home-page.component';

// Renders the home page for an AUTHENTICATED user with family, company and team
// spaces, using the real provider set so a missing provider surfaces here as
// NG0201 rather than at runtime.
describe('WorkHomePageComponent', () => {
  const userState$ = new BehaviorSubject<unknown>({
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
    },
  });

  const watchSpace = vi.fn();
  const spaceServiceStub = {
    watchSpace,
    createSpace: () => of(),
    leaveSpace: () => of(undefined),
  };

  beforeEach(() => {
    watchSpace.mockReset();
    TestBed.configureTestingModule({
      imports: [WorkHomePageComponent],
      providers: [
        ...getStandardSneatProviders(workAppEnvironmentConfig),
        provideRouter([]),
        {
          provide: SneatUserService,
          useValue: { userState: userState$, currentUserID: 'u1' },
        },
      ],
    });
    TestBed.overrideComponent(WorkHomePageComponent, {
      set: {
        providers: [{ provide: SpaceService, useValue: spaceServiceStub }],
      },
    });
  });

  const render = (): HTMLElement => {
    const fixture = TestBed.createComponent(WorkHomePageComponent);
    fixture.detectChanges();
    return fixture.nativeElement as HTMLElement;
  };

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

  it('shows the product badge of a company registered by a niche product', () => {
    const host = render();
    const badges = [...host.querySelectorAll('ion-badge')].map((b) =>
      b.textContent?.trim(),
    );
    expect(badges).toEqual(['GameTable']);
  });

  it('reads nothing but the user record (no per-space reads)', () => {
    render();
    expect(watchSpace).not.toHaveBeenCalled();
  });
});
