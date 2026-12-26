import type { Locator, Page } from '@playwright/test';
import { removeAccounts } from '../../harness/cleanup';
import type { Credentials } from '../../harness/clients';
import { deleteTestUser, expect, test as base } from '../../harness/fixtures';
import { deleteRoleByName } from '../../harness/roles';
import { userIdFromToken } from '../../harness/token';
import { ephemeralEmail, generatePassword } from '../../harness/test-users';

interface UiFixtures {
  redactSnapshots: void;
  reserveSignUp: () => Credentials;
  roleName: string;
}

export const test = base.extend<UiFixtures>({
  // A failed assertion carries its own snapshot of the page, input values
  // included, which PLAYWRIGHT_NO_COPY_PROMPT does not suppress. Its own timeout
  // keeps it running after a cleanup fixture has used up the teardown budget.
  redactSnapshots: [
    // eslint-disable-next-line no-empty-pattern
    async ({}, use, testInfo) => {
      await use();
      for (const error of testInfo.errors) delete error.errorContext;
    },
    { auto: true, timeout: 5_000 },
  ],

  // No browser page exists before the tag check passes.
  page: async ({ page, profile, guard }, use) => {
    void guard;
    if (!profile.uiBaseUrl) {
      throw new Error(`${profile.name} has no frontend to test`);
    }
    await use(page);
  },

  // Teardown runs even when the test times out, with time of its own.
  roleName: async ({ asAdmin, runId }, use, testInfo) => {
    // The attempt number keeps a retry from colliding with a role the failed
    // attempt could not remove.
    const name = `e2e-${runId}-ui-${testInfo.retry}`;
    await use(name);
    const leaks = await deleteRoleByName(asAdmin, name);
    if (leaks.length > 0) {
      throw new Error(
        `Role cleanup left resources behind:\n  ${leaks.join('\n  ')}`,
      );
    }
  },

  // For accounts the browser registers itself: the address is reserved up front
  // so that teardown can remove the user even when the test fails half way.
  reserveSignUp: async (
    { apiRequest, profile, anonymous, runId },
    use,
    testInfo,
  ) => {
    if (!profile.allowsEphemeralUsers) {
      throw new Error(`Ephemeral users are never created on ${profile.name}`);
    }
    const reserved: Credentials[] = [];
    await use(() => {
      const credentials = {
        emailAddress: ephemeralEmail(
          `${runId}-ui`,
          testInfo.workerIndex,
          reserved.length + 1,
        ),
        password: generatePassword(),
      };
      reserved.push(credentials);
      return credentials;
    });
    const leaks = await removeAccounts(reserved, async (credentials) => {
      const { data, response } = await anonymous.identity.POST(
        '/auth/authenticate',
        { body: credentials },
      );
      if (data) {
        return deleteTestUser(
          { apiRequest, profile, anonymous },
          userIdFromToken(data.jwtToken),
          credentials,
        );
      }
      // 401 is the sign-up never having happened.
      return response.status === 401
        ? []
        : [`${credentials.emailAddress} login: HTTP ${response.status}`];
    });
    if (leaks.length > 0) {
      throw new Error(
        `Sign-up cleanup left resources behind:\n  ${leaks.join('\n  ')}`,
      );
    }
  },
});

// Playwright prints the argument of fill() in the call log of a failed or timed
// out step, which reaches stdout and every report. Arguments of evaluate() are
// not logged.
export async function fillSecret(field: Locator, secret: string) {
  await expect(field).toBeEditable();
  await field.evaluate((element, value) => {
    const input = element as HTMLInputElement;
    input.focus();
    input.value = value;
    input.dispatchEvent(new Event('input', { bubbles: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
  }, secret);
}

export async function signInThroughUi(
  page: Page,
  credentials: Credentials,
): Promise<void> {
  await page.goto('/auth/sign-in');
  await page
    .locator('[data-cy="email-address-field"] input')
    .fill(credentials.emailAddress);
  await fillSecret(
    page.locator('[data-cy="password-field"] input'),
    credentials.password,
  );
  await page.locator('button[data-cy="sign-in-button"]').click();
  await expect(
    page.locator('[data-cy="account-menu-button"]'),
  ).toHaveAccessibleName(/^Account menu for /);
}

export { expect };
