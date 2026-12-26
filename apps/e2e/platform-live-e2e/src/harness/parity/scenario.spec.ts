import { describe, expect, it } from 'vitest';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { parse } from 'yaml';
import { createApiClients } from '../clients';
import { compare, renderReport } from './compare';
import { runScenario, type Side } from './scenario';

const token = (iss: string) =>
  `h.${Buffer.from(JSON.stringify({ iss, user_id: 1 })).toString('base64url')}.s`;

type Tamper = (method: string, path: string, body: unknown) => unknown;

type Kind = 'users' | 'profiles' | 'roles';
type FakeRow = { id: number; [key: string]: unknown };

interface Listing {
  readonly path: Kind;
  readonly page: number;
  readonly size: number;
}

// Just enough of a backend for the scenario to walk every step.
function side(
  label: Side['label'],
  {
    tamper = (_m, _p, body) => body,
    iss = 'http://localhost:8080',
    offset = label === 'go' ? 500 : 100,
    others = 0,
    onList,
  }: {
    tamper?: Tamper;
    iss?: string;
    offset?: number;
    // Rows the scenario did not make, listed ahead of the ones it did.
    others?: number;
    onList?: (listing: Listing, rows: Record<Kind, FakeRow[]>) => void;
  } = {},
) {
  const sent: string[] = [];
  const updates: unknown[] = [];
  const filler = (): FakeRow[] =>
    Array.from({ length: others }, (_, i) => ({
      id: i - others,
      userId: i - others,
    }));
  const rows: Record<Kind, FakeRow[]> = {
    users: filler(),
    profiles: filler(),
    roles: filler(),
  };
  let id = offset;
  let profile = false;
  const fetch = async (request: Request): Promise<Response> => {
    const { pathname, searchParams } = new URL(request.url);
    const route = `${request.method} ${pathname}`;
    sent.push(route);
    if (request.method === 'PUT' && /^\/api\/users\/\d+$/.test(pathname)) {
      updates.push(await request.clone().json());
    }
    const refuse = (status: number) =>
      Response.json(tamper(request.method, pathname, { error: 'refused' }), {
        status,
      });
    if (/\/api\/profiles(\/\d+|\/by-user\/\d+)?$/.test(pathname)) {
      if (request.method === 'POST') profile = true;
      if (request.method === 'DELETE') profile = false;
      if (request.method === 'GET' && route !== 'GET /api/profiles') {
        if (!profile) return refuse(404);
      }
      if (request.method === 'PUT') {
        const sentBody = (await request.json()) as { firstName: string };
        if (!sentBody.firstName) return refuse(400);
      }
    }
    if (request.method === 'DELETE') {
      const [, kind, byUser, key] =
        /^\/api\/(users|profiles|roles)(\/by-user)?\/(\d+)$/.exec(pathname) ??
        [];
      if (kind) {
        rows[kind as Kind] = rows[kind as Kind].filter(
          (row) => row[byUser ? 'userId' : 'id'] !== Number(key),
        );
      }
      return new Response(null, { status: 204 });
    }
    if (request.method === 'GET' && pathname.endsWith('/icon')) {
      return new Response('same bytes', {
        headers: { 'content-type': 'image/png' },
      });
    }
    let body: unknown;
    if (pathname === '/auth/authenticate') {
      const sentBody = (await request.json()) as { password: string };
      if (sentBody.password === `${input.password}x`) return refuse(401);
      body = { jwtToken: token(iss) };
    } else if (/^GET \/api\/(users|roles|profiles)$/.test(route)) {
      const path = pathname.slice('/api/'.length) as Kind;
      const page = Number(searchParams.get('page') ?? 0);
      const size = Math.min(Number(searchParams.get('size') ?? 100), 500);
      onList?.({ path, page, size }, rows);
      // The JVM reads the whole role table, whatever it is asked for.
      body =
        label === 'jvm' && path === 'roles'
          ? rows[path]
          : rows[path].slice(page * size, (page + 1) * size);
    } else {
      id += 1;
      const created: FakeRow = {
        id,
        createdTime: String(id),
        addresses: [{ id }],
      };
      const kind: Kind | undefined =
        route === 'POST /auth/user'
          ? 'users'
          : request.method === 'POST'
            ? (/^\/api\/(users|profiles|roles)$/.exec(pathname)?.[1] as Kind)
            : undefined;
      if (kind === 'profiles') {
        created['userId'] = ((await request.json()) as FakeRow)['userId'];
      }
      if (kind) rows[kind].push(created);
      body = created;
    }
    return Response.json(tamper(request.method, pathname, body));
  };
  const value: Side = {
    label,
    clients: (bearer) =>
      createApiClients(fetch, 'http://backend.local', bearer),
  };
  return { side: value, sent, updates };
}

const input = {
  runId: 'r1',
  admin: { emailAddress: 'admin@example.com', password: 'x' },
  password: 'Secret1!x',
};

function contractOperationIds(): string[] {
  const root = join(__dirname, '../../../../../..');
  return ['identity-service', 'profile-service'].flatMap((name) => {
    const doc = parse(
      readFileSync(
        join(
          root,
          `apps/backend/usersrole/docs/contracts/${name}.openapi.yaml`,
        ),
        'utf8',
      ),
    );
    return Object.values(
      doc.paths as Record<string, Record<string, { operationId?: string }>>,
    ).flatMap((methods) =>
      Object.values(methods).flatMap((op) =>
        op?.operationId ? [op.operationId] : [],
      ),
    );
  });
}

describe('parity scenario', () => {
  it('issues every contract operation', async () => {
    const results = await runScenario(side('jvm').side, input);
    const issued = new Set(results.map((r) => r.operationId));
    expect([...issued].sort()).toEqual(contractOperationIds().sort());
    expect(issued.size).toBe(33);
  });

  it('matches two backends that differ only in ids, times and names', async () => {
    const rows = compare(
      await runScenario(side('jvm').side, input),
      await runScenario(side('go').side, input),
    );
    expect(rows.filter((r) => r.verdict !== 'same')).toEqual([]);
  });

  it('sends the current password when a user updates itself', async () => {
    const jvm = side('jvm');

    await runScenario(jvm.side, input);

    expect(jvm.updates).toEqual([
      expect.objectContaining({ currentPassword: input.password }),
    ]);
  });

  const LISTS = ['list profiles', 'list users', 'list roles'];

  it('finds its own rows past the first pages of every listing', async () => {
    const results = await runScenario(side('go', { others: 620 }).side, input);
    expect(
      LISTS.map(
        (step) =>
          (results.find((r) => r.step === step)?.body as unknown[]).length,
      ),
    ).toEqual([1, 2, 1]);
  });

  it('fails a listing that lacks the rows this run made', async () => {
    const hidden = (label: Side['label']) =>
      side(label, {
        tamper: (method, path, body) =>
          method === 'GET' && /^\/api\/(users|profiles|roles)$/.test(path)
            ? []
            : body,
      }).side;
    const rows = compare(
      await runScenario(hidden('jvm'), input),
      await runScenario(hidden('go'), input),
    );
    expect(
      rows.filter((r) => r.verdict === 'failed').map((r) => r.step),
    ).toEqual(LISTS);
    expect(renderReport(rows)).toContain('found 0 of the 2 rows');
    expect(renderReport(rows)).toContain('30/33 operations match');
  });

  it('reports a difference in a row on a later page', async () => {
    const drifted = side('go', {
      others: 150,
      tamper: (method, path, body) =>
        method === 'GET' && path === '/api/users'
          ? (body as FakeRow[]).map((row) =>
              row.id > 0 ? { ...row, status: 'INJECTED' } : row,
            )
          : body,
    });
    const rows = compare(
      await runScenario(side('jvm', { others: 150 }).side, input),
      await runScenario(drifted.side, input),
    );
    expect(
      rows.filter((r) => r.verdict === 'different').map((r) => r.step),
    ).toEqual(['list users']);
  });

  it('reads again when a row moved to a page already read', async () => {
    let shifted = false;
    const moving = side('go', {
      others: 499,
      onList: ({ path, page }, rows) => {
        if (path !== 'users' || page !== 1 || shifted) return;
        shifted = true;
        rows.users.shift();
      },
    });
    const results = await runScenario(moving.side, input);
    expect(shifted).toBe(true);
    const listed = results.find((r) => r.step === 'list users');
    expect(listed?.body).toHaveLength(2);
    expect(listed?.failure).toBeUndefined();
  });

  it('gives up on a listing that never ends', async () => {
    let next = 0;
    const endless = side('go', {
      tamper: (method, path, body) =>
        method === 'GET' && path === '/api/users'
          ? Array.from({ length: 500 }, () => ({ id: --next }))
          : body,
    });
    const results = await runScenario(endless.side, input);
    expect(results.find((r) => r.step === 'list users')?.failure).toContain(
      'did not end',
    );
    expect(endless.sent.filter((s) => s === 'GET /api/users')).toHaveLength(40);
  });

  it('goes red when both backends fail alike', async () => {
    const broken = (label: Side['label']) => {
      const { side: healthy } = side(label);
      return {
        label,
        clients: (bearer?: string) => {
          const clients = healthy.clients(bearer);
          clients.identity.use({
            onResponse: ({ request }) =>
              request.method === 'PUT'
                ? Response.json({ error: 'boom' }, { status: 500 })
                : undefined,
          });
          return clients;
        },
      };
    };
    const rows = compare(
      await runScenario(broken('jvm'), input),
      await runScenario(broken('go'), input),
    );
    expect(rows.filter((r) => r.verdict === 'different')).toEqual([]);
    expect(
      rows.filter((r) => r.verdict === 'failed').map((r) => r.step),
    ).toContain('update self');
    expect(renderReport(rows)).not.toContain('33/33');
  });

  it('goes red on an injected response difference', async () => {
    const drifted = side('go', {
      tamper: (method, path, body) =>
        method === 'PUT' && /\/api\/roles\/\d+$/.test(path)
          ? { ...(body as object), status: 'INJECTED' }
          : body,
    });
    const rows = compare(
      await runScenario(side('jvm').side, input),
      await runScenario(drifted.side, input),
    );
    expect(
      rows.filter((r) => r.verdict === 'different').map((r) => r.step),
    ).toEqual(['update the role']);
    expect(renderReport(rows)).toContain('32/33 operations match');
    expect(renderReport(rows)).toContain('INJECTED');
  });

  it('attempts every delete and reports each failure', async () => {
    const { side: healthy, sent } = side('jvm');
    let fail = 0;
    const broken: Side = {
      label: 'jvm',
      clients: (bearer) => {
        const clients = healthy.clients(bearer);
        // Stop mid-scenario with a role and two users still to remove.
        clients.identity.use({
          onRequest: ({ request }) => {
            if (request.url.endsWith('/users/grant')) {
              fail = 1;
              throw new Error('stopped');
            }
            if (fail && request.method === 'DELETE') {
              throw new Error(`refused ${fail++}`);
            }
            return undefined;
          },
        });
        return clients;
      },
    };
    const error: Error = await runScenario(broken, input).then(
      () => {
        throw new Error('resolved');
      },
      (e) => e,
    );
    expect(error.message).toMatch(/role \d+: refused 1/);
    expect(error.message.match(/user \d+: refused/g)).toHaveLength(2);
    // The profile client is healthy, so both of its deletes were still sent.
    expect(
      sent.filter((s) => s.startsWith('DELETE /api/profiles/by-user')),
    ).toHaveLength(2);
  });

  it('removes in cleanup the role and user whose delete was refused', async () => {
    const { side: healthy, sent } = side('jvm');
    const refusals = [/\/api\/roles\/\d+$/, /\/api\/users\/\d+$/];
    const flaky: Side = {
      label: 'jvm',
      clients: (bearer) => {
        const clients = healthy.clients(bearer);
        clients.identity.use({
          onRequest: ({ request }) => {
            const i = refusals.findIndex(
              (r) => request.method === 'DELETE' && r.test(request.url),
            );
            if (i < 0) return undefined;
            refusals.splice(i, 1);
            return new Response(null, { status: 500 });
          },
        });
        return clients;
      },
    };
    const results = await runScenario(flaky, input);
    expect(results.filter((r) => r.status === 500).map((r) => r.step)).toEqual([
      'delete the role',
      'delete self',
    ]);
    // The refused ones never reached the backend, so these are the retries.
    expect(sent.filter((s) => /^DELETE \/api\/roles/.test(s))).toHaveLength(1);
    expect(sent.filter((s) => /^DELETE \/api\/users/.test(s))).toHaveLength(2);
  });

  it('lets a teardown remove what a hung run created', async () => {
    const { side: healthy, sent } = side('jvm');
    let reached!: () => void;
    const hung = new Promise<void>((resolve) => {
      reached = resolve;
    });
    const stuck: Side = {
      label: 'jvm',
      clients: (bearer) => {
        const clients = healthy.clients(bearer);
        clients.identity.use({
          onRequest: ({ request }) => {
            if (!request.url.endsWith('/users/grant')) return undefined;
            reached();
            return new Promise<undefined>(() => undefined);
          },
        });
        return clients;
      },
    };
    const deferred: (() => Promise<void>)[] = [];
    void runScenario(stuck, {
      ...input,
      defer: (cleanUp) => deferred.push(cleanUp),
    });
    await hung;
    await Promise.all(deferred.map((cleanUp) => cleanUp()));
    expect(
      sent.filter((s) => /^DELETE \/api\/users\/\d+$/.test(s)),
    ).toHaveLength(2);
    expect(sent.some((s) => /^DELETE \/api\/roles\/\d+$/.test(s))).toBe(true);
  });

  it('creates nothing when the backend issues prd tokens', async () => {
    const prd = side('jvm', {
      iss: 'https://usersrole.prd.jdwlabs.com:443',
    });
    await expect(runScenario(prd.side, input)).rejects.toThrow(/prd tokens/);
    expect(prd.sent).toEqual(['POST /auth/authenticate']);
  });
});
