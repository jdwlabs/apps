import { expect, signInThroughUi, test } from './fixtures';

test.describe('usersui', () => {
  test('creates and then edits a profile', async ({
    page,
    newEphemeralUser,
  }) => {
    const user = await newEphemeralUser();
    await signInThroughUi(page, user.credentials);

    const field = (name: string) =>
      page.locator(`[data-cy="${name}-field"] input`);
    const title = page.locator('h1[data-cy="title"]');
    const submit = page.locator('[data-cy="submit-button"]');
    const saved = new RegExp(`/users/user/${user.id}$`);

    await page.goto(`/users/profile/${user.id}`);
    await expect(title).toHaveText('Add Profile');
    await field('first-name').fill('Live');
    await field('last-name').fill('Probe');
    await field('birthdate').fill('2000-01-02');
    await field('birthdate').blur();
    await submit.click();
    await expect(page).toHaveURL(saved);

    await page.goto(`/users/profile/${user.id}`);
    await expect(title).toHaveText('Edit Profile');
    await expect(field('first-name')).toHaveValue('Live');
    await field('last-name').fill('Edited');
    await field('last-name').blur();
    await submit.click();
    await expect(page).toHaveURL(saved);

    await page.goto(`/users/profile/${user.id}`);
    await expect(field('last-name')).toHaveValue('Edited');
  });
});
