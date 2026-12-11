import { NgZone, ɵNoopNgZone as NoopNgZone } from '@angular/core';
import { TestBed } from '@angular/core/testing';
import { workAppProviders } from './app.config';

describe('workAppProviders', () => {
  it('boots Sneat Work zoneless', () => {
    TestBed.configureTestingModule({ providers: workAppProviders() });
    // Zoneless change detection replaces NgZone with a no-op zone; with
    // zone.js the app would get a real NgZone.
    expect(TestBed.inject(NgZone)).toBeInstanceOf(NoopNgZone);
    expect((globalThis as { Zone?: unknown }).Zone).toBeUndefined();
  });
});
