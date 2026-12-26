import { PRD_SAFE } from '../../harness/tags';
import { expect, test } from './fixtures';

// Every title below lives in a remote, so seeing it proves service discovery,
// module federation and the remote's own origin (CORS included) all work.
const REMOTES = [
  { path: '/auth/sign-in', title: 'Sign In' },
  { path: '/users/users', title: 'Users' },
  { path: '/roles/roles', title: 'Roles' },
];

test.describe('container shell', () => {
  test(
    'offers the discovered micro-frontends',
    { tag: PRD_SAFE },
    async ({ page }) => {
      await page.goto('/');
      for (const name of ['Auth', 'Users', 'Roles']) {
        await expect(
          page.locator(`[data-cy="navigation-link"][aria-label="${name}"]`),
        ).toBeVisible();
      }
    },
  );

  for (const { path, title } of REMOTES) {
    test(
      `loads the remote behind ${path}`,
      { tag: PRD_SAFE },
      async ({ page }) => {
        await page.goto(path);
        await expect(page.locator('h1[data-cy="title"]')).toHaveText(title);
      },
    );
  }
});
