import { login, type Credentials } from '../clients';
import { compare, type Row } from './compare';
import { runScenario, type ScenarioInput, type Side } from './scenario';
import { assertNotPrdToken } from './targets';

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
}

export async function runParity(
  jvm: Side,
  go: Side,
  input: ScenarioInput,
): Promise<Row[]> {
  await preflight(jvm, go, input.admin);
  return compare(await runScenario(jvm, input), await runScenario(go, input));
}
