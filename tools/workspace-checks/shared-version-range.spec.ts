import { describe, expect, it } from 'vitest';
// The helper's project has no test target, and this suite runs on every change.
// eslint-disable-next-line @nx/enforce-module-boundaries
import { requiredRange, sharedModules } from '../module-federation/shared';

describe('requiredRange', () => {
  it.each([
    ['22.3.4', '~22.3.0'],
    ['22.3.0', '~22.3.0'],
    ['0.3.0', '~0.3.0'],
  ])('accepts any patch of the pinned minor: %s', (pin, range) => {
    expect(requiredRange(pin)).toBe(range);
  });

  it.each(['^36.0.0', '~7.8.1', '22.3.0-rc.0', '>=1.2.3'])(
    'leaves %s as written',
    (pin) => {
      expect(requiredRange(pin)).toBe(pin);
    },
  );

  it('keeps an exactly pinned package a strict singleton', () => {
    const entry = sharedModules(['@angular/core'])['@angular/core'];

    expect(entry).toMatchObject({ singleton: true, strictVersion: true });
    expect(entry?.requiredVersion).toMatch(/^~\d+\.\d+\.0$/);
  });
});
