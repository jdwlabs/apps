import type { Page } from '@playwright/test';
import { removeAccounts } from '../../harness/cleanup';
import type { Credentials } from '../../harness/clients';
import { deleteTestUser, expect, test as base } from '../../harness/fixtures';
import { userIdFromToken } from '../../harness/token';
import { ephemeralEmail, generatePassword } from '../../harness/test-users';

interface UiFixtures {
  reserveSignUp: () => Credentials;
}

export const test = base.extend<UiFixtures>({
  // No browser page exists before the tag check passes.
  page: async ({ page, profile, guard }, use) => {
    void guard;
    if (!profile.uiBaseUrl) {
      throw new Error(`${profile.name} has no frontend to test`);
    }
    await use(page);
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

export async function signInThroughUi(
  page: Page,
  credentials: Credentials,
): Promise<void> {
  await page.goto('/auth/sign-in');
  await page
    .locator('[data-cy="email-address-field"] input')
    .fill(credentials.emailAddress);
  await page
    .locator('[data-cy="password-field"] input')
    .fill(credentials.password);
  await page.locator('button[data-cy="sign-in-button"]').click();
  await expect(
    page.locator('[data-cy="account-menu-button"]'),
  ).toHaveAccessibleName(/^Account menu for /);
}

export { expect };
