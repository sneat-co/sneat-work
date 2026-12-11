import { provideZonelessChangeDetection } from '@angular/core';

// The TestBed environment's providers (project.json test.providersFile): the
// specs run zoneless, as the app does (app.config.ts), so a component that
// relies on zone.js to re-render fails here instead of on sneat.work.
export default [provideZonelessChangeDetection()];
