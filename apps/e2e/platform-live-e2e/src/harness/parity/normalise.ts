import { createHash } from 'node:crypto';

// The declared differences that are not differences: everything here is
// expected to vary between two backends writing their own rows.
const ID_KEY = /^(id|.*Id|.*_id)$/;
const TIME_KEY = /(Time|^timestamp)$/;

export type Substitutions = ReadonlyMap<string, string>;

function claimNames(token: string): string[] {
  try {
    const payload = token.split('.')[1] ?? '';
    const claims = JSON.parse(
      Buffer.from(payload, 'base64url').toString('utf8'),
    ) as Record<string, unknown>;
    // An absent claim and a null one read the same to every verifier.
    return Object.keys(claims)
      .filter((name) => claims[name] !== null)
      .sort();
  } catch {
    return ['unreadable'];
  }
}

function substitute(value: string, substitutions: Substitutions): string {
  // Ids in prose and paths are matched by position, not by value: two tables'
  // sequences readily hand out the same number, which would then be ambiguous.
  let result = value
    .replace(/\/\d+(?=\/|$)/g, '/<id>')
    .replace(/\b(ids?:? )\d+\b/gi, '$1<id>');
  // Longest first, so an address is replaced before a name inside it.
  const entries = [...substitutions].sort((a, b) => b[0].length - a[0].length);
  for (const [from, to] of entries) {
    const escaped = from.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
    result = result.replace(
      new RegExp(`(?<![A-Za-z0-9])${escaped}(?![A-Za-z0-9])`, 'g'),
      to,
    );
  }
  return result;
}

// The identity contract's one deliberate change of shape: a user carries
// `profileId` where the JVM embedded the whole `profile`. Whether there is one
// must still agree.
function foldUserProfile(value: object): object {
  if (!('emailAddress' in value)) return value;
  if (!('profile' in value) && !('profileId' in value)) return value;
  const { profile, profileId, ...rest } = value as {
    profile?: unknown;
    profileId?: unknown;
  };
  return { ...rest, hasProfile: (profile ?? profileId ?? null) !== null };
}

export function normalise(
  value: unknown,
  substitutions: Substitutions = new Map(),
  key = '',
): unknown {
  if (value instanceof ArrayBuffer) {
    return `sha256:${createHash('sha256').update(Buffer.from(value)).digest('hex')}`;
  }
  if (Array.isArray(value)) {
    // Compared as sets: neither backend promises an order.
    return value
      .map((item) => normalise(item, substitutions, key))
      .sort((a, b) => JSON.stringify(a).localeCompare(JSON.stringify(b)));
  }
  if (typeof value === 'object' && value !== null) {
    return Object.fromEntries(
      Object.entries(foldUserProfile(value))
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([k, v]) => [k, normalise(v, substitutions, k)]),
    );
  }
  if (value === null || value === undefined) return value;
  if (ID_KEY.test(key)) return '<id>';
  if (TIME_KEY.test(key)) return '<time>';
  if (typeof value !== 'string') return value;
  if (key === 'jwtToken') return { claims: claimNames(value) };
  if (key === 'birthdate') return value.slice(0, 10);
  return substitute(value, substitutions);
}
