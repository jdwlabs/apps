import { chromium, defineConfig } from '@playwright/test';
import { existsSync } from 'node:fs';
import base from '../../../playwright.config';

const uiLive = base.projects?.find((project) => project.name === 'ui-live');

// The real ui-live settings, pointed at scenarios that are meant to fail.
export default defineConfig({
  ...base,
  testDir: '.',
  retries: 0,
  timeout: 8_000,
  projects: [
    {
      ...uiLive,
      testMatch: '*.leak.ts',
      grep: /./,
      use: {
        ...uiLive?.use,
        // A step that times out on its own reports its call log, which a bare
        // test timeout may not.
        actionTimeout: 2_000,
        // CI runners ship Chrome but no Playwright browser for unit tests.
        ...(existsSync(chromium.executablePath()) ? {} : { channel: 'chrome' }),
      },
    },
  ],
});
