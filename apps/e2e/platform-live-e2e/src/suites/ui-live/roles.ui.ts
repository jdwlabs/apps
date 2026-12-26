import { seededCredentials } from '../../harness/test-users';
import { expect, signInThroughUi, test } from './fixtures';

test.describe('rolesui', () => {
  test('creates, edits and deletes a role', async ({
    page,
    asAdmin,
    runId,
  }, testInfo) => {
    // The attempt number keeps a retry from colliding with a role the failed
    // attempt could not remove.
    const name = `e2e-${runId}-ui-${testInfo.retry}`;
    const field = (field: string) =>
      page.locator(`[data-cy="${field}-field"] input`);
    const submit = page.locator('[data-cy="submit-button"]');
    let roleId: number | undefined;

    try {
      await signInThroughUi(page, seededCredentials(process.env, 'admin'));

      await page.goto('/roles/role');
      await field('name').fill(name);
      await field('description').fill('live ui role');
      const created = page.waitForResponse(
        (r) =>
          r.url().endsWith('/api/roles') && r.request().method() === 'POST',
      );
      await submit.click();
      roleId = ((await (await created).json()) as { id: number }).id;

      await expect(page.locator('[data-cy="name-input"]')).toHaveValue(name);
      await page.locator('[data-cy="edit-role-button"]').click();
      await expect(field('name')).toHaveValue(name);
      await field('description').fill('live ui role, edited');
      const edited = page.waitForResponse(
        (r) =>
          r.url().endsWith(`/api/roles/${roleId}`) &&
          r.request().method() === 'PUT',
      );
      await submit.click();
      expect((await edited).ok()).toBe(true);

      await page.goto(`/roles/role/${roleId}`);
      await expect(page.locator('[data-cy="description-input"]')).toHaveValue(
        'live ui role, edited',
      );
      await page.locator('[data-cy="delete-role-button"]').click();
      const deleted = page.waitForResponse(
        (r) =>
          r.url().endsWith(`/api/roles/${roleId}`) &&
          r.request().method() === 'DELETE',
      );
      await page.locator('[data-cy="action-button"]').click();
      expect((await deleted).ok()).toBe(true);
      roleId = undefined;
    } finally {
      if (roleId !== undefined) {
        const { response } = await asAdmin.identity.DELETE(
          '/api/roles/{roleId}',
          { params: { path: { roleId } } },
        );
        expect([204, 404]).toContain(response.status);
      }
    }
  });
});
