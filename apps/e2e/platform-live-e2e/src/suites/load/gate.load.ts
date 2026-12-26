import { createApiClients, login } from '../../harness/clients';
import { expect, test } from '../../harness/fixtures';
import { loadConfig } from '../../harness/load/config';
import { pace, type Read } from '../../harness/load/pacer';
import { summarise } from '../../harness/load/summary';
import { requestFetch } from '../../harness/request-fetch';
import { seededCredentials } from '../../harness/test-users';

// Reads only, as the seeded user: load leaves nothing behind.
test('the gate reads hold up at the requested rate', async ({
  profile,
  anonymous,
  apiRequest,
}, testInfo) => {
  // Before the first request, so a refused run sends nothing.
  const config = loadConfig(profile, process.env);
  testInfo.setTimeout(config.durationMs + 60_000);
  const credentials = seededCredentials(process.env, 'user');
  const { emailAddress } = credentials;
  const asUser = createApiClients(
    requestFetch(apiRequest),
    profile.apiBaseUrl,
    await login(anonymous.identity, credentials),
  );
  const byEmail = { params: { path: { emailAddress } } };
  const self = await asUser.identity.GET(
    '/api/users/email/{emailAddress}',
    byEmail,
  );
  const userId = self.data?.id;
  if (userId === undefined) {
    throw new Error(`Reading the seeded user: HTTP ${self.response.status}`);
  }
  const path = { params: { path: { userId } } };
  const reads: readonly Read[] = [
    {
      operation: 'getUserById',
      send: async () =>
        (await asUser.identity.GET('/api/users/{userId}', path)).response.ok,
    },
    {
      operation: 'getUserByEmailAddress',
      send: async () =>
        (await asUser.identity.GET('/api/users/email/{emailAddress}', byEmail))
          .response.ok,
    },
    {
      operation: 'getProfileByUserId',
      send: async () =>
        (await asUser.profile.GET('/api/profiles/by-user/{userId}', path))
          .response.ok,
    },
  ];

  const summary = summarise(
    await pace(config, (i) => reads[i % reads.length], {
      now: () => performance.now(),
      sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
    }),
    config,
  );
  const body = JSON.stringify(summary, null, 2);
  await testInfo.attach('load.json', { body, contentType: 'application/json' });
  process.stdout.write(`${body}\n`);
  expect(summary.failures).toEqual([]);
});
