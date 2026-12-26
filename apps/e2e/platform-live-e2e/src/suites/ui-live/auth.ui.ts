import { PRD_SAFE } from '../../harness/tags';
import { seededCredentials } from '../../harness/test-users';
import { expect, fillSecret, signInThroughUi, test } from './fixtures';

test.describe('authui', () => {
  test(
    'signs a seeded user in and out again',
    { tag: PRD_SAFE },
    async ({ page }) => {
      const credentials = seededCredentials(process.env, 'user');
      await signInThroughUi(page, credentials);

      const menu = page.locator('[data-cy="account-menu-button"]');
      await menu.click();
      await expect(page.locator('[data-cy="identity-email"]')).toHaveText(
        credentials.emailAddress,
      );
      await page.locator('[data-cy="sign-out-button"]').click();

      await expect(page).toHaveURL(/\/auth\/sign-in$/);
      await expect(menu).toHaveAccessibleName('Sign in');
    },
  );

  test('rejects a wrong password', async ({ page, reserveSignUp }) => {
    const nobody = reserveSignUp();
    await page.goto('/auth/sign-in');
    await page
      .locator('[data-cy="email-address-field"] input')
      .fill(nobody.emailAddress);
    await fillSecret(
      page.locator('[data-cy="password-field"] input'),
      nobody.password,
    );
    const answered = page.waitForResponse((r) =>
      r.url().endsWith('/auth/authenticate'),
    );
    await page.locator('button[data-cy="sign-in-button"]').click();

    expect((await answered).status()).toBe(401);
    await expect(page).toHaveURL(/\/auth\/sign-in$/);
    await expect(
      page.locator('[data-cy="account-menu-button"]'),
    ).toHaveAccessibleName('Sign in');
  });

  test('registers an account that can then sign in', async ({
    page,
    reserveSignUp,
  }) => {
    const credentials = reserveSignUp();
    await page.goto('/auth/sign-up');
    await page
      .locator('[data-cy="email-address-field"] input')
      .fill(credentials.emailAddress);
    await fillSecret(
      page.locator('[data-cy="password-field"] input'),
      credentials.password,
    );
    await fillSecret(
      page.locator('[data-cy="confirm-password-field"] input'),
      credentials.password,
    );
    const registered = page.waitForResponse(
      (r) => r.url().endsWith('/auth/user') && r.request().method() === 'POST',
    );
    await page.locator('[data-cy="submit-button"]').click();
    expect((await registered).ok()).toBe(true);

    await signInThroughUi(page, credentials);
  });
});
