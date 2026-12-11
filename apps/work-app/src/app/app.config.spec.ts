import {
  createEnvironmentInjector,
  EnvironmentInjector,
  NgZone,
  ɵNoopNgZone as NoopNgZone,
} from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { workAppProviders } from './app.config';

describe('workAppProviders', () => {
  it('boots Sneat Work zoneless', () => {
    // TestBed's own environment is already zoneless (test-providers.ts), so
    // ask an injector built from workAppProviders() alone, without falling
    // back to its parent: it must provide the no-op zone itself.
    const parent = TestBed.inject(EnvironmentInjector);
    const app = createEnvironmentInjector(workAppProviders(), parent);
    try {
      const zone = app.get(NgZone, null, { self: true });
      expect(zone).toBeInstanceOf(NoopNgZone);
      expect(zone).not.toBe(parent.get(NgZone));
    } finally {
      app.destroy();
    }
    // No zone.js anywhere in the test run (or the app's bundle).
    expect((globalThis as { Zone?: unknown }).Zone).toBeUndefined();
  });
});
