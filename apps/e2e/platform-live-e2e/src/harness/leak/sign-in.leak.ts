import type { Page } from '@playwright/test';
import { signInThroughUi, test } from '../../suites/ui-live/fixtures';
import { PASSWORD_TYPED } from './scan';

// Records that the password reached the page, without recording the password.
test.afterEach(async ({ page }, testInfo) => {
  const value = await page
    .locator('[data-cy="password-field"] input')
    .inputValue({ timeout: 1_000 })
    .catch(() => '');
  if (value && value === process.env['LEAK_PASSWORD']) {
    testInfo.annotations.push({ type: PASSWORD_TYPED });
  }
});

async function signInForm(
  page: Page,
  passwordAttributes: string,
  buttonAttributes = '',
) {
  await page.route('**/*', (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<form onsubmit="return false">
        <div data-cy="email-address-field"><input aria-label="email"></div>
        <div data-cy="password-field">
          <input type="password" aria-label="password" ${passwordAttributes}>
        </div>
        <button data-cy="sign-in-button" ${buttonAttributes}>Sign in</button>
      </form>`,
    }),
  );
}

function credentials() {
  return {
    emailAddress: 'probe@example.com',
    password: process.env['LEAK_PASSWORD'] ?? '',
  };
}

test('password field never takes input', async ({ page }) => {
  await signInForm(page, 'readonly');
  await signInThroughUi(page, credentials());
});

// Unlike a failed assertion, a failed action gets the snapshot Playwright takes
// of the whole page.
test('sign-in button stays disabled', async ({ page }) => {
  await signInForm(page, '', 'disabled');
  await signInThroughUi(page, credentials());
});

test('sign-in never completes', async ({ page }) => {
  await signInForm(page, '');
  await signInThroughUi(page, credentials());
});

const withHungCleanup = test.extend<{ hungCleanup: void }>({
  // eslint-disable-next-line no-empty-pattern
  hungCleanup: async ({}, use) => {
    await use();
    await new Promise(() => undefined);
  },
});

// A cleanup fixture is torn down before the redaction and can outlast it.
withHungCleanup(
  'sign-in fails and cleanup hangs',
  async ({ page, hungCleanup }) => {
    void hungCleanup;
    await signInForm(page, '');
    await signInThroughUi(page, credentials());
  },
);
