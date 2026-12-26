import { spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { expect, test } from 'vitest';
import { findLeaks, unprovenScenarios } from './leak/scan';

const cli = join(
  dirname(createRequire(__filename).resolve('@playwright/test/package.json')),
  'cli.js',
);

test('a failed sign-in leaves the password out of all output', () => {
  // Never a literal: on CI the report embeds the diff of the pull request, so
  // a password written in this file would count as a leak.
  const password = `Dummy-Pw-${randomUUID()}`;
  const reportDir = mkdtempSync(join(tmpdir(), 'secret-leak-'));
  try {
    const run = spawnSync(
      process.execPath,
      [cli, 'test', '--config', join(__dirname, 'leak', 'leak.config.ts')],
      {
        encoding: 'utf8',
        timeout: 90_000,
        env: {
          ...process.env,
          E2E_PROFILE: 'local',
          E2E_REPORT_DIR: reportDir,
          LEAK_PASSWORD: password,
        },
      },
    );
    const output = run.stdout + run.stderr;
    expect(findLeaks(reportDir, output, password)).toEqual([]);
    const report = JSON.parse(
      readFileSync(join(reportDir, 'results.json'), 'utf8'),
    ) as Parameters<typeof unprovenScenarios>[0];
    expect(unprovenScenarios(report), output).toEqual([]);
  } finally {
    rmSync(reportDir, { recursive: true, force: true });
  }
}, 120_000);
