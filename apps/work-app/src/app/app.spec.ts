import { TestBed } from '@angular/core/testing';
import { By } from '@angular/platform-browser';
import { provideRouter, RouterLink } from '@angular/router';
import { getStandardSneatProviders } from '@sneat/app';
import { workAppEnvironmentConfig } from '../environments/environment';
import { App } from './app';

describe('App', () => {
  beforeEach(() =>
    TestBed.configureTestingModule({
      imports: [App],
      // App extends BaseAppComponent, which injects auth/analytics/etc., so the
      // real app provider set is required for it to be created.
      providers: [
        ...getStandardSneatProviders(workAppEnvironmentConfig),
        provideRouter([]),
      ],
    }),
  );

  it('creates the root component', () => {
    const fixture = TestBed.createComponent(App);
    expect(fixture.componentInstance).toBeTruthy();
  });

  it('renders the Ionic app shell', () => {
    const fixture = TestBed.createComponent(App);
    fixture.detectChanges();
    const host = fixture.nativeElement as HTMLElement;
    expect(host.querySelector('ion-app')).toBeTruthy();
  });

  it('brands the menu "Sneat Work" and links it to the signed-in home', () => {
    const fixture = TestBed.createComponent(App);
    fixture.detectChanges();
    const title = fixture.debugElement.query(By.css('ion-menu ion-title'));
    expect(title.nativeElement.textContent.trim()).toBe('Sneat Work');
    expect(title.injector.get(RouterLink).urlTree?.toString()).toBe('/main');
  });
});
