import { spawnSync } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { expect, test } from 'vitest';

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
    const files = readdirSync(reportDir, {
      recursive: true,
      withFileTypes: true,
    })
      .filter((entry) => entry.isFile())
      .map((entry) => join(entry.parentPath, entry.name));
    const report = JSON.parse(
      readFileSync(join(reportDir, 'results.json'), 'utf8'),
    ) as { stats: { unexpected: number } };

    // Every scenario has to fail, or nothing was put to the test.
    expect(report.stats.unexpected, run.stdout + run.stderr).toBe(4);
    expect(files.filter((file) => file.endsWith('.zip'))).toEqual([]);
    expect(run.stdout + run.stderr).not.toContain(password);
    expect(
      files.filter((file) => readFileSync(file).includes(password)),
    ).toEqual([]);
  } finally {
    rmSync(reportDir, { recursive: true, force: true });
  }
}, 120_000);
