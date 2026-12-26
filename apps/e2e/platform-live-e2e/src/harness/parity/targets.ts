import type { Profile } from '../profiles';

export interface ParityTargets {
  readonly jvm: string;
  readonly goIdentity: string;
  readonly goProfile: string;
}

const PRD_HOST = /(^|[.-])prd([.-]|$)/i;

export function parityTargets(
  profile: Profile,
  env: Readonly<Record<string, string | undefined>>,
): ParityTargets {
  // Parity registers users on both backends, which prd never allows.
  if (!profile.allowsEphemeralUsers) {
    throw new Error(`Parity never runs on ${profile.name}`);
  }
  const url = (key: string): string => {
    const value = env[key];
    if (!value) throw new Error(`${key} is not set`);
    if (PRD_HOST.test(new URL(value).hostname)) {
      throw new Error(`${key} names a prd host; parity never runs on prd`);
    }
    return value.replace(/\/$/, '');
  };
  const targets = {
    jvm: url('E2E_PARITY_JVM_URL'),
    goIdentity: url('E2E_PARITY_GO_IDENTITY_URL'),
    goProfile: url('E2E_PARITY_GO_PROFILE_URL'),
  };
  const jvm = endpoint(targets.jvm);
  if ([targets.goIdentity, targets.goProfile].map(endpoint).includes(jvm)) {
    throw new Error(
      'E2E_PARITY_JVM_URL and a Go URL name the same backend; it would match itself',
    );
  }
  return targets;
}

function endpoint(value: string): string {
  const { href } = new URL(value);
  return href
    .replace(/\/\/(127\.0\.0\.1|\[::1\])(?=[:/])/, '//localhost')
    .replace(/\/+$/, '');
}

// A port-forward hides which environment is behind it; the token's issuer does
// not.
export function assertNotPrdToken(token: string): void {
  const payload = token.split('.')[1] ?? '';
  const { iss } = JSON.parse(
    Buffer.from(payload, 'base64url').toString('utf8') || '{}',
  ) as { iss?: unknown };
  if (typeof iss === 'string' && PRD_HOST.test(new URL(iss).hostname)) {
    throw new Error('The backend issues prd tokens; parity never runs on prd');
  }
}
