import { Component } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { provideRouter, Router } from '@angular/router';
import { RouterTestingHarness } from '@angular/router/testing';
import { SneatAuthStateService } from '@sneat/auth-core';
import { BehaviorSubject } from 'rxjs';
import { workAppRoutes } from '../app.routes';
import { PersonalPlanPageComponent } from './personal-plan-page.component';

@Component({ template: '' })
class LoginStubComponent {}

describe('Personal plans and billing', () => {
  const authStatus = new BehaviorSubject('unauthenticated');

  beforeEach(() => {
    authStatus.next('unauthenticated');
    TestBed.configureTestingModule({
      providers: [
        provideRouter(
          workAppRoutes([{ path: 'login', component: LoginStubComponent }]),
        ),
        { provide: SneatAuthStateService, useValue: { authStatus } },
      ],
    });
  });

  it('returns to the comparison after login, with a way back to work', async () => {
    const harness = await RouterTestingHarness.create('/my/plan');
    const router = TestBed.inject(Router);
    expect(router.url).toBe('/login?returnTo=%2Fmy%2Fplan');
    const returnTo = router.parseUrl(router.url).queryParams['returnTo'];
    authStatus.next('authenticated');
    await harness.navigateByUrl(returnTo, PersonalPlanPageComponent);
    const page = harness.routeNativeElement;
    expect(
      page?.querySelector('ion-back-button')?.getAttribute('defaultHref'),
    ).toBe('/main');
    expect(page?.querySelector('ion-button')?.getAttribute('routerLink')).toBe(
      '/main',
    );
    const free = page?.querySelector('ion-card')?.textContent;
    expect(free).toContain('planned Free limits are not in effect');
    expect(free).toContain('only when Personal Pro is available');
    expect(free).toContain('first 9 Free members to join will be able to post');
    expect(free).toContain(
      "If you're number 10 or later, you'll still be able to join and read",
    );
    expect(free).toContain(
      "You'll need Pro to post or edit until a Free place opens up",
    );
    expect(page?.textContent).toContain('€11 a month or €99 a year');
    expect(page?.textContent).toContain('save 25%');
    expect(page?.textContent).toContain('Prices include VAT');
  });

  it('offers no checkout or entitlement even with a success-looking return URL', async () => {
    authStatus.next('authenticated');
    const harness = await RouterTestingHarness.create();
    await harness.navigateByUrl(
      '/my/plan?success=true&plan=pro',
      PersonalPlanPageComponent,
    );
    const page = harness.routeNativeElement;
    expect(page?.textContent).toContain(
      'Upgrades and billing changes are not available yet.',
    );
    expect(page?.textContent).not.toMatch(
      /current plan|payment successful|pro until|business/i,
    );
    expect(page?.querySelectorAll('ion-button, button, form')).toHaveLength(1);
    expect(page?.querySelector('ion-button')?.textContent?.trim()).toBe(
      'Open my spaces',
    );
    expect(page?.querySelectorAll('a')).toHaveLength(1);
    expect(page?.querySelector('a')?.href).toMatch(
      /^mailto:support@sneat\.co\?/,
    );
  });
});
