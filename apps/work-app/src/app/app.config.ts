import { EnvironmentProviders, Provider } from '@angular/core';
import { provideRouter } from '@angular/router';
import {
  getStandardSneatProviders,
  provideAppInfo,
  provideRolesByType,
} from '@sneat/app';
import { AUTH_PANEL_UI_CONFIG } from '@sneat/auth-ui';
import type { SneatApp } from '@sneat/core';
import { provideWork } from '@sneat/extension-work';
import { RANDOM_ID_OPTIONS, RandomIdService } from '@sneat/random';
import { workAppEnvironmentConfig } from '../environments/environment';
import { workAppRoutes } from './app.routes';

/**
 * The providers Sneat Work boots with (main.ts). A function, not inline in
 * main.ts, so a spec can mount the real App with the real composition.
 */
export function workAppProviders(): (Provider | EnvironmentProviders)[] {
  return [
    ...getStandardSneatProviders(workAppEnvironmentConfig),
    // The app is the composition root for the Work runtime.
    ...provideWork(),
    // `as SneatApp`: the Work appId isn't in @sneat/core's
    // SneatApp union yet. Remove the cast once @sneat/core allows any string
    // (or once the app id is registered).
    provideAppInfo({ appId: 'work' as SneatApp, appTitle: 'Sneat Work' }),
    // Company SSO is off by default in @sneat/auth-ui; Sneat Work opts in.
    // Read once @sneat/auth-ui includes sneat-libs#208.
    { provide: AUTH_PANEL_UI_CONFIG, useValue: { showCompanySso: true } },
    // App routes, auth-ui's (its login returns to /main, not its family-space
    // fallback), then the unknown-path fallback to /main.
    provideRouter(workAppRoutes()),
    provideRolesByType(undefined),
    // Daily standups: @sneat/ext-scrumspace-dailyscrum's ScrumService is
    // providedIn 'root' and injects RandomIdService, so it must be provided
    // here, at the root (same options as sneat-app's main.ts). No reads.
    RandomIdService,
    { provide: RANDOM_ID_OPTIONS, useValue: { len: 9 } },
  ];
}
