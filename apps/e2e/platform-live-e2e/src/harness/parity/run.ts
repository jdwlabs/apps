import { login, type Credentials } from '../clients';
import { compare, type Row } from './compare';
import { runScenario, type ScenarioInput, type Side } from './scenario';
import { assertNotPrdToken } from './targets';

// Two port-forwards that both reach the JVM would match themselves. The JVM
// serves its springdoc document to anyone; neither Go service routes it.
async function apiDocsStatus(
  side: Side,
  token: string,
  service: 'identity' | 'profile',
): Promise<number> {
  const get = side.clients(token)[service].GET as unknown as (
    path: string,
    init: { parseAs: 'text' },
  ) => Promise<{ response: Response }>;
  const { response } = await get('/openapi/api-docs', { parseAs: 'text' });
  return response.status;
}

async function assertGoService(
  jvm: Side,
  jvmToken: string,
  go: Side,
  goToken: string,
): Promise<void> {
  for (const service of ['identity', 'profile'] as const) {
    const onJvm = await apiDocsStatus(jvm, jvmToken, service);
    if (onJvm !== 200) {
      throw new Error(
        `The JVM did not serve /openapi/api-docs (HTTP ${onJvm}), so its absence cannot identify Go`,
      );
    }
    const onGo = await apiDocsStatus(go, goToken, service);
    if (onGo !== 404) {
      throw new Error(
        `The Go ${service} URL does not reach the Go service: /openapi/api-docs answered HTTP ${onGo}`,
      );
    }
  }
}

async function adminRecord(
  side: Side,
  token: string,
  emailAddress: string,
  what: string,
): Promise<{ id: number; created: number }> {
  const { data, response } = await side
    .clients(token)
    .identity.GET('/api/users/email/{emailAddress}', {
      params: { path: { emailAddress } },
    });
  const created = Date.parse(data?.createdTime ?? '');
  if (data?.id === undefined || Number.isNaN(created)) {
    throw new Error(
      `${what} did not return the admin's record: HTTP ${response.status}`,
    );
  }
  return { id: data.id, created };
}

// The profile service holds no users, so only its listing shows which database
// it writes to. Both backends order it by profile id.
async function profileRows(
  side: Side,
  token: string,
  what: string,
): Promise<string[]> {
  const { data, response } = await side
    .clients(token)
    .profile.GET('/api/profiles');
  if (!response.ok || !Array.isArray(data)) {
    throw new Error(`${what} did not list profiles: HTTP ${response.status}`);
  }
  return data.map((p) => `${p.id} ${p.userId} ${p.createdTime}`);
}

// Reads only. A port-forwarded JVM names itself localhost in its issuer, so
// what places it is that it holds the same admin row as the Go service, whose
// issuer does name its environment. The seed stamps that row with the time each
// database was initialised.
export async function preflight(
  jvm: Side,
  go: Side,
  admin: Credentials,
): Promise<void> {
  const jvmToken = await login(jvm.clients().identity, admin);
  assertNotPrdToken(jvmToken);
  const goToken = await login(go.clients().identity, admin);
  assertNotPrdToken(goToken);
  await assertGoService(jvm, jvmToken, go, goToken);

  const { emailAddress } = admin;
  const onJvm = await adminRecord(jvm, jvmToken, emailAddress, 'The JVM');
  const onGo = await adminRecord(go, goToken, emailAddress, 'Go');
  // Cutover depends on tokens the Go service issued staying valid on the JVM.
  await adminRecord(
    jvm,
    goToken,
    emailAddress,
    'The JVM, given a token issued by Go,',
  );
  if (onJvm.id !== onGo.id || onJvm.created !== onGo.created) {
    throw new Error(
      'The JVM and Go services do not share a database; parity writes to neither',
    );
  }

  const jvmProfiles = await profileRows(jvm, jvmToken, 'The JVM');
  const goProfiles = await profileRows(go, goToken, 'The Go profile service');
  if (jvmProfiles.length === 0 && goProfiles.length === 0) {
    throw new Error(
      'No profile exists, so nothing shows the Go profile service shares the JVM database; create one through the JVM first',
    );
  }
  if (JSON.stringify(jvmProfiles) !== JSON.stringify(goProfiles)) {
    throw new Error(
      'The JVM and Go profile services do not share a database; parity writes to neither',
    );
  }
}

export async function runParity(
  jvm: Side,
  go: Side,
  input: ScenarioInput,
): Promise<Row[]> {
  await preflight(jvm, go, input.admin);
  return compare(await runScenario(jvm, input), await runScenario(go, input));
}
