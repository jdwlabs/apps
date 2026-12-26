import type { ApiClients } from './clients';
import { isGoneOrDeleted } from './test-users';

// Looked up by name, so a role is found even when nothing ever saw the id the
// create returned. Returns what could not be removed.
export async function deleteRoleByName(
  { identity }: Pick<ApiClients, 'identity'>,
  roleName: string,
): Promise<string[]> {
  const found = await identity.GET('/api/roles/name/{roleName}', {
    params: { path: { roleName } },
  });
  if (found.response.status === 404) return [];
  const roleId = found.data?.id;
  if (roleId === undefined) {
    return [`role ${roleName} lookup: HTTP ${found.response.status}`];
  }
  const { response } = await identity.DELETE('/api/roles/{roleId}', {
    params: { path: { roleId } },
  });
  return isGoneOrDeleted(response.status)
    ? []
    : [`role ${roleName}: HTTP ${response.status}`];
}
