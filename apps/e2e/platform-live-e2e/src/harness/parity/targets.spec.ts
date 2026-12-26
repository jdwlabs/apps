import { describe, expect, it } from 'vitest';
import { profileByName } from '../profiles';
import { parityTargets } from './targets';

const env = {
  E2E_PARITY_JVM_URL: 'http://localhost:8081/',
  E2E_PARITY_GO_IDENTITY_URL: 'http://localhost:9101',
  E2E_PARITY_GO_PROFILE_URL: 'http://localhost:9102',
};

describe('parityTargets', () => {
  it('refuses every prd profile', () => {
    for (const name of ['prd-public', 'prd-incluster'] as const) {
      expect(() => parityTargets(profileByName(name), env)).toThrow(
        /never runs on prd-/,
      );
    }
  });

  it('refuses a prd host under a non profile', () => {
    for (const url of [
      'https://usersrole.prd.jdwlabs.com',
      'http://jdwlabs-usersrole-prd.jdwlabs-prd:8080',
    ]) {
      expect(() =>
        parityTargets(profileByName('non-public'), {
          ...env,
          E2E_PARITY_GO_PROFILE_URL: url,
        }),
      ).toThrow(/prd host/);
    }
  });

  it('refuses a JVM URL that is also a Go URL', () => {
    for (const [key, url] of [
      ['E2E_PARITY_GO_IDENTITY_URL', 'http://localhost:8081'],
      ['E2E_PARITY_GO_PROFILE_URL', 'http://127.0.0.1:8081/'],
    ]) {
      expect(() =>
        parityTargets(profileByName('non-public'), { ...env, [key]: url }),
      ).toThrow(/same backend/);
    }
  });

  it('requires all three backends', () => {
    expect(() => parityTargets(profileByName('non-public'), {})).toThrow(
      /E2E_PARITY_JVM_URL is not set/,
    );
    expect(parityTargets(profileByName('non-public'), env).jvm).toBe(
      'http://localhost:8081',
    );
  });
});
