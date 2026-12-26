export type ProfileName =
  'non-public' | 'prd-public' | 'non-incluster' | 'prd-incluster' | 'local';

export interface Profile {
  readonly name: ProfileName;
  readonly environment: 'non' | 'prd' | 'local';
  readonly apiBaseUrl: string;
  // The container shell. Browser suites run from outside the cluster only, so
  // in-cluster profiles have none.
  readonly uiBaseUrl: string | undefined;
  readonly hostHeader: string | undefined;
  readonly ignoreHttpsErrors: boolean;
  readonly prdSafeOnly: boolean;
  readonly allowsEphemeralUsers: boolean;
}

// Pods cannot reach the public hostnames because the router does not hairpin,
// so in-cluster runs dial the gateway Service and name the public host
// themselves. The gateway's certificate is for the public host, not the
// Service name, hence ignoreHttpsErrors on those profiles only.
const GATEWAY = 'https://platform-gateway-nginx.nginx-gateway.svc:443';

function define(
  name: ProfileName,
  environment: 'non' | 'prd',
  inCluster: boolean,
): Profile {
  const publicHost = `usersrole.${environment}.jdwlabs.com`;
  return {
    name,
    environment,
    apiBaseUrl: inCluster ? GATEWAY : `https://${publicHost}`,
    uiBaseUrl: inCluster
      ? undefined
      : `https://container.${environment}.jdwlabs.com`,
    hostHeader: inCluster ? publicHost : undefined,
    ignoreHttpsErrors: inCluster,
    prdSafeOnly: environment === 'prd',
    allowsEphemeralUsers: environment !== 'prd',
  };
}

const PROFILES: Record<ProfileName, Profile> = {
  'non-public': define('non-public', 'non', false),
  'prd-public': define('prd-public', 'prd', false),
  'non-incluster': define('non-incluster', 'non', true),
  'prd-incluster': define('prd-incluster', 'prd', true),
  // The compose stack in scripts/docker, for proving a suite before it meets a
  // shared environment.
  local: {
    name: 'local',
    environment: 'local',
    apiBaseUrl: 'http://localhost:8080',
    uiBaseUrl: 'http://localhost:4200',
    hostHeader: undefined,
    ignoreHttpsErrors: false,
    prdSafeOnly: false,
    allowsEphemeralUsers: true,
  },
};

export const PROFILE_NAMES = Object.keys(PROFILES) as readonly ProfileName[];

export function profileByName(name: ProfileName): Profile {
  return PROFILES[name];
}

export function resolveProfile(
  env: Readonly<Record<string, string | undefined>>,
): Profile {
  const requested = env['E2E_PROFILE'];
  const valid = PROFILE_NAMES.join(', ');
  if (!requested) {
    throw new Error(`E2E_PROFILE is required; one of: ${valid}`);
  }
  if (!Object.hasOwn(PROFILES, requested)) {
    throw new Error(`Unknown E2E_PROFILE "${requested}"; one of: ${valid}`);
  }
  return PROFILES[requested as ProfileName];
}
