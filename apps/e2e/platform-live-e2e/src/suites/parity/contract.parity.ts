import { mkdir, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { createApiClients } from '../../harness/clients';
import { expect, test } from '../../harness/fixtures';
import { compare, renderReport } from '../../harness/parity/compare';
import { runScenario, type Side } from '../../harness/parity/scenario';
import { parityTargets } from '../../harness/parity/targets';
import { requestFetch } from '../../harness/request-fetch';
import { generatePassword, seededCredentials } from '../../harness/test-users';

test('the Go services answer like the JVM service', async ({
  profile,
  runId,
  playwright,
}, testInfo) => {
  const targets = parityTargets(profile, process.env);
  const context = await playwright.request.newContext();
  const fetch = requestFetch(context);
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
  };

  try {
    const rows = compare(
      await runScenario(side('jvm', targets.jvm, targets.jvm), input),
      await runScenario(
        side('go', targets.goIdentity, targets.goProfile),
        input,
      ),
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
  } finally {
    await context.dispose();
  }
});
