// Main entry point for Sneat Work.
import { bootstrapApplication } from '@angular/platform-browser';
import { App } from './app/app';
import { workAppProviders } from './app/app.config';
import { registerIonicons } from './register-ionicons';

bootstrapApplication(App, { providers: workAppProviders() }).catch((err) =>
  console.error(err),
);

registerIonicons();
