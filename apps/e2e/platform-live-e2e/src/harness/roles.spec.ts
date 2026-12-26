import { describe, expect, it } from 'vitest';
import { createApiClients } from './clients';
import { deleteRoleByName } from './roles';

function fakeApi(lookup: number, remove = 204) {
  const calls: string[] = [];
  const clients = createApiClients(async (request) => {
    calls.push(`${request.method} ${new URL(request.url).pathname}`);
    if (request.method === 'DELETE') {
      return new Response(null, { status: remove });
    }
    return Response.json(lookup === 200 ? { id: 7 } : {}, { status: lookup });
  }, 'http://fake.invalid');
  return { clients, calls };
}

describe('deleteRoleByName', () => {
  it('deletes the role it finds under the name', async () => {
    const { clients, calls } = fakeApi(200);
    expect(await deleteRoleByName(clients, 'e2e-x')).toEqual([]);
    expect(calls).toEqual(['GET /api/roles/name/e2e-x', 'DELETE /api/roles/7']);
  });

  it('accepts a role that is already gone', async () => {
    const { clients, calls } = fakeApi(404);
    expect(await deleteRoleByName(clients, 'e2e-x')).toEqual([]);
    expect(calls).toHaveLength(1);
  });

  it('reports a role it could not look up or delete', async () => {
    expect(await deleteRoleByName(fakeApi(500).clients, 'e2e-x')).toEqual([
      'role e2e-x lookup: HTTP 500',
    ]);
    expect(await deleteRoleByName(fakeApi(200, 500).clients, 'e2e-x')).toEqual([
      'role e2e-x: HTTP 500',
    ]);
  });
});
