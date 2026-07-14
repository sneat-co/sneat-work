// Main entry point for Sneat Work.
import { bootstrapApplication } from '@angular/platform-browser';
import { provideRouter } from '@angular/router';
import {
  getStandardSneatProviders,
  provideAppInfo,
  provideRolesByType,
} from '@sneat/app';
import type { SneatApp } from '@sneat/core';
import { authRoutes } from '@sneat/auth-ui';
import { provideWork } from '@sneat/extension-work';
import { App } from './app/app';
import { appRoutes } from './app/app.routes';
import { workAppEnvironmentConfig } from './environments/environment';
import { registerIonicons } from './register-ionicons';

bootstrapApplication(App, {
  providers: [
    ...getStandardSneatProviders(workAppEnvironmentConfig),
    // The app is the composition root for the Work runtime.
    ...provideWork(),
    // `as SneatApp`: the Work appId isn't in @sneat/core's
    // SneatApp union yet. Remove the cast once @sneat/core allows any string
    // (or once the app id is registered).
    provideAppInfo({ appId: 'work' as SneatApp, appTitle: 'Sneat Work' }),
    provideRouter([...appRoutes, ...authRoutes]),
    provideRolesByType(undefined),
  ],
}).catch((err) => console.error(err));

registerIonicons();
