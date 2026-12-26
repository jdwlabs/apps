import { describe, expect, it } from 'vitest';
import { createApiClients } from '../clients';
import { preflight, runParity } from './run';
import type { Side } from './scenario';

const NON = 'http://localhost:8080';
const PRD = 'https://usersrole.prd.jdwlabs.com:443';

const token = (iss: string) =>
  `h.${Buffer.from(JSON.stringify({ iss })).toString('base64url')}.s`;

function side(
  label: Side['label'],
  {
    iss = NON,
    created = '2026-01-02T03:04:05.678Z',
    accepts = [NON],
    // The services of this side that serve springdoc, as the JVM does.
    docs = label === 'jvm' ? ['identity', 'profile'] : [],
    profiles = [{ id: 7, userId: 1, createdTime: '2026-01-03T00:00:00Z' }],
  }: {
    iss?: string;
    created?: string;
    accepts?: string[];
    profiles?: unknown[];
    docs?: string[];
  } = {},
  sent: string[] = [],
): Side {
  const fetch = async (request: Request): Promise<Response> => {
    const { pathname, hostname } = new URL(request.url);
    sent.push(`${label} ${request.method} ${pathname}`);
    if (pathname === '/auth/authenticate') {
      return Response.json({ jwtToken: token(iss) });
    }
    const bearer = request.headers.get('authorization') ?? '';
    if (!accepts.some((i) => bearer === `Bearer ${token(i)}`)) {
      return Response.json({}, { status: 401 });
    }
    if (pathname === '/openapi/api-docs') {
      const served = docs.includes(hostname.split('.')[0]);
      return new Response(null, { status: served ? 200 : 404 });
    }
    if (pathname === '/api/profiles') return Response.json(profiles);
    return Response.json({ id: 1, createdTime: created });
  };
  return {
    label,
    clients: (bearer) => ({
      identity: createApiClients(fetch, 'http://identity.local', bearer)
        .identity,
      profile: createApiClients(fetch, 'http://profile.local', bearer).profile,
    }),
  };
}

const input = {
  runId: 'r1',
  admin: { emailAddress: 'admin@example.com', password: 'x' },
  password: 'Secret1!x',
};

// Signing in is the only request a refused run may have made besides reads.
const writes = (sent: string[]) =>
  sent.filter((s) => !/ GET |\/auth\/authenticate$/.test(s));

describe('preflight', () => {
  it('passes when the JVM holds Go’s admin and accepts its token', async () => {
    const sent: string[] = [];
    await preflight(side('jvm', {}, sent), side('go', {}, sent), input.admin);
    expect(writes(sent)).toEqual([]);
    expect(sent.filter((s) => s.startsWith('jvm GET'))).toHaveLength(5);
  });

  it.each([
    ['Go issues prd tokens', {}, { iss: PRD }, /prd tokens/],
    ['the JVM issues prd tokens', { iss: PRD }, {}, /prd tokens/],
    [
      'the JVM is on another database',
      { created: '2025-05-05T00:00:00.000Z' },
      {},
      /do not share a database/,
    ],
    [
      'the JVM refuses a token issued by Go',
      {},
      { iss: 'http://identity:8080', accepts: ['http://identity:8080'] },
      /token issued by Go.*HTTP 401/,
    ],
    [
      'the Go profile service is on another database',
      {},
      { profiles: [] },
      /profile services do not share a database/,
    ],
    [
      'no profile exists to show which database Go writes to',
      { profiles: [] },
      { profiles: [] },
      /No profile exists/,
    ],
    [
      'both Go URLs reach the JVM',
      {},
      { docs: ['identity', 'profile'] },
      /Go identity URL does not reach the Go service/,
    ],
    [
      'the Go profile URL reaches the JVM',
      {},
      { docs: ['profile'] },
      /Go profile URL does not reach the Go service/,
    ],
    [
      'the JVM serves no document to tell it apart by',
      { docs: [] },
      {},
      /cannot identify Go/,
    ],
  ])('writes to neither side when %s', async (_name, jvm, go, message) => {
    const sent: string[] = [];
    await expect(
      runParity(side('jvm', jvm, sent), side('go', go, sent), input),
    ).rejects.toThrow(message);
    expect(writes(sent)).toEqual([]);
  });
});
