import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { createApiClients } from '../../harness/clients';
import { expect, test as base } from '../../harness/fixtures';
import { renderReport } from '../../harness/parity/compare';
import { runParity } from '../../harness/parity/run';
import type { Side } from '../../harness/parity/scenario';
import { parityTargets } from '../../harness/parity/targets';
import { requestFetch, type FetchLike } from '../../harness/request-fetch';
import { generatePassword, seededCredentials } from '../../harness/test-users';

interface Parity {
  readonly fetch: FetchLike;
  readonly defer: (cleanUp: () => Promise<void>) => void;
}

// Cleanup runs from the teardown, on its own timeout, so a test that used up
// its time still removes what it created.
const test = base.extend<{ parity: Parity }>({
  parity: [
    async ({ playwright }, use) => {
      const context = await playwright.request.newContext();
      const deferred: (() => Promise<void>)[] = [];
      await use({
        fetch: requestFetch(context),
        defer: (cleanUp) => deferred.push(cleanUp),
      });
      const outcomes = await Promise.allSettled(deferred.map((run) => run()));
      await context.dispose();
      const failures = outcomes.flatMap((o) =>
        o.status === 'rejected' ? [String(o.reason)] : [],
      );
      if (failures.length > 0) throw new Error(failures.join('\n'));
    },
    { timeout: 180_000 },
  ],
});

test('the Go services answer like the JVM service', async ({
  profile,
  runId,
  parity: { fetch, defer },
}, testInfo) => {
  const targets = parityTargets(profile, process.env);
  const side = (
    label: Side['label'],
    identityUrl: string,
    profileUrl: string,
  ): Side => ({
    label,
    clients: (token) => ({
      identity: createApiClients(fetch, identityUrl, token).identity,
      profile: createApiClients(fetch, profileUrl, token).profile,
    }),
  });
  const input = {
    runId: `${runId}-${testInfo.retry}`,
    admin: seededCredentials(process.env, 'admin'),
    password: generatePassword(),
    defer,
  };

  const rows = await runParity(
    side('jvm', targets.jvm, targets.jvm),
    side('go', targets.goIdentity, targets.goProfile),
    input,
  );
  const report = renderReport(rows);
  const dir = testInfo.project.outputDir;
  await mkdir(dir, { recursive: true });
  await writeFile(join(dir, '../parity.md'), report);
  await writeFile(join(dir, '../parity.json'), JSON.stringify(rows, null, 2));
  await testInfo.attach('parity.md', {
    body: report,
    contentType: 'text/markdown',
  });
  process.stdout.write(report);
  expect(
    rows
      .filter((r) => r.verdict === 'different' || r.verdict === 'failed')
      .map((r) => `${r.step}: ${r.verdict}`),
  ).toEqual([]);
});
