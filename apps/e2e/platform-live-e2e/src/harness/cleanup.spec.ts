import { expect, it } from 'vitest';
import { removeAccounts } from './cleanup';
import { userIdFromToken } from './token';

const account = (name: string) => ({
  emailAddress: `${name}@example.com`,
  password: `Dummy-Pw-${name}`,
});

it('names an account with a bad token and goes on to the next', async () => {
  const payload = Buffer.from('secret-claims').toString('base64url');
  const removed: string[] = [];
  const leaks = await removeAccounts(
    [account('first'), account('second')],
    async ({ emailAddress }) => {
      removed.push(emailAddress);
      if (removed.length === 1) userIdFromToken(`h.${payload}.s`);
      return [];
    },
  );
  expect(removed).toEqual(['first@example.com', 'second@example.com']);
  expect(leaks).toEqual(['first@example.com: unreadable response or token']);
});

it('keeps passwords and tokens out of a failed request', async () => {
  const leaks = await removeAccounts([account('only')], async () => {
    throw new Error(
      'refused Dummy-Pw-only Bearer abc.def eyJhbGci.eyJzdWIi.sig\nbody',
    );
  });
  expect(leaks).toEqual([
    'only@example.com: refused <redacted> <redacted> <redacted>',
  ]);
});

it('passes through what the removal reports', async () => {
  const leaks = await removeAccounts([account('only')], async () => [
    'only@example.com user: HTTP 500',
  ]);
  expect(leaks).toEqual(['only@example.com user: HTTP 500']);
});
