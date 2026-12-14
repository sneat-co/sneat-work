import { TestBed } from '@angular/core/testing';
import { By } from '@angular/platform-browser';
import { provideRouter, RouterLink } from '@angular/router';
import { getStandardSneatProviders } from '@sneat/app';
import { workAppEnvironmentConfig } from '../../environments/environment';
import { MyProfilePageComponent } from './my-profile-page.component';

// Renders the profile page with the app's real provider set so the embedded
// sneat-user-auth-accounts / sneat-user-country DI chains resolve (catches a
// missing provider that would only surface at runtime as NG0201).
describe('MyProfilePageComponent', () => {
  beforeEach(() =>
    TestBed.configureTestingModule({
      imports: [MyProfilePageComponent],
      providers: [
        ...getStandardSneatProviders(workAppEnvironmentConfig),
        provideRouter([]),
      ],
    }),
  );

  it('renders the profile (all DI resolves, no NG0201)', () => {
    const fixture = TestBed.createComponent(MyProfilePageComponent);
    fixture.detectChanges();
    expect(fixture.componentInstance).toBeTruthy();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('sneat-user-auth-accounts')).toBeTruthy();
  });

  it('links to personal plans and billing', () => {
    const fixture = TestBed.createComponent(MyProfilePageComponent);
    fixture.detectChanges();
    const plans = fixture.debugElement.query(
      By.css('ion-content > ion-button'),
    );
    expect(plans.nativeElement.textContent.trim()).toBe('Plans & billing');
    expect(plans.injector.get(RouterLink).urlTree?.toString()).toBe('/my/plan');
  });

  it('is branded "Sneat Work" and goes back to the signed-in home', () => {
    const fixture = TestBed.createComponent(MyProfilePageComponent);
    fixture.detectChanges();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('ion-title')?.textContent?.trim()).toBe(
      'My profile @ Sneat Work',
    );
    expect(
      host.querySelector('ion-back-button')?.getAttribute('defaultHref'),
    ).toBe('/main');
  });
});
