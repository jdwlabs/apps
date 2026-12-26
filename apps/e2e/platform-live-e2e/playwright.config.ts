import { defineConfig, devices } from '@playwright/test';
import { resolveProfile } from './src/harness/profiles';
import { gateFilter, uiFilter } from './src/harness/tags';
import { newRunId } from './src/harness/test-users';

// One id for the whole run: workers inherit the environment, so they share it.
process.env['E2E_RUN_ID'] ??= newRunId();

// Overridable so the image can write to a directory it owns.
const reportDir =
  process.env['E2E_REPORT_DIR'] ?? '../../../dist/platform-live-e2e';

// The snapshot Playwright adds to error-context.md on failure includes the value
// of every input, passwords among them.
process.env['PLAYWRIGHT_NO_COPY_PROMPT'] = '1';

const profile = resolveProfile(process.env);
const { grep, grepInvert } = gateFilter(profile);

export default defineConfig({
  testDir: './src/suites',
  testMatch: '**/*.gate.ts',
  fullyParallel: true,
  forbidOnly: true,
  retries: 1,
  workers: 4,
  timeout: 60_000,
  reporter: [
    ['list'],
    ['junit', { outputFile: `${reportDir}/junit.xml` }],
    ['json', { outputFile: `${reportDir}/results.json` }],
  ],
  outputDir: `${reportDir}/test-results`,
  use: { trace: 'retain-on-failure' },
  projects: [
    { name: 'api-gate', testMatch: 'api-gate/**/*.gate.ts', grep, grepInvert },
    {
      name: 'ui-live',
      testMatch: 'ui-live/**/*.ui.ts',
      ...uiFilter(profile),
      use: {
        ...devices['Desktop Chrome'],
        baseURL: profile.uiBaseUrl,
        screenshot: 'only-on-failure',
        // A trace records request bodies and call arguments, so it would hold
        // the passwords and tokens.
        trace: 'off',
      },
    },
    // On demand. Both refuse prd and need their own variables set, so a run of
    // every project sends nothing from them by accident.
    {
      name: 'parity',
      testMatch: 'parity/**/*.parity.ts',
      retries: 0,
      timeout: 180_000,
      // A trace would hold the tokens of both backends.
      use: { trace: 'off' },
    },
    {
      name: 'load',
      testMatch: 'load/**/*.load.ts',
      retries: 0,
      use: { trace: 'off' },
    },
  ],
});
