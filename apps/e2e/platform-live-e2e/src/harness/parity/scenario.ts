import { login, type ApiClients, type Credentials } from '../clients';
import type { StepResult } from './compare';
import { normalise } from './normalise';
import { assertNotPrdToken } from './targets';

export interface Side {
  // Also part of every name the side creates, so the two never collide.
  readonly label: 'jvm' | 'go';
  readonly clients: (token?: string) => ApiClients;
}

export interface ScenarioInput {
  readonly runId: string;
  readonly admin: Credentials;
  readonly password: string;
  // Hands the caller each side's cleanup to run again from a teardown, because
  // a timed-out test never reaches the one here.
  readonly defer?: (cleanUp: () => Promise<void>) => void;
}

interface Answer {
  data?: unknown;
  error?: unknown;
  response: Response;
  // Why the answer proves nothing, however well the two sides match.
  failure?: string;
}

// 1x1 transparent PNG.
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==',
  'base64',
);

function iconForm(): FormData {
  const form = new FormData();
  form.append('icon', new Blob([PNG], { type: 'image/png' }), 'icon.png');
  return form;
}

const profileBody = {
  firstName: 'Parity',
  lastName: 'Check',
  birthdate: '1990-01-02',
};

const address = {
  addressLine1: '1 Test St',
  city: 'Testville',
  stateProvince: 'TS',
  postalCode: '00000',
  country: 'US',
};

type Items = Record<string, unknown>[];

interface PageQuery {
  readonly page: number;
  readonly size: number;
}

// The most either backend serves in one page.
const PAGE_SIZE = 500;
const MAX_PAGES = 40;
// A row deleted while the pages are read moves a later one onto a page already
// read, so a short count is read again.
const LIST_ATTEMPTS = 3;

// Listings hold rows this side did not make, so only its own are compared, and
// all of them must be there: two sides that both miss them would look alike.
async function listOwn(
  fetchPage: (query: PageQuery) => Promise<Answer>,
  isOwn: (item: Items[number]) => boolean,
  expected: number,
): Promise<Answer> {
  const found = new Map<unknown, Items[number]>();
  let response: Response | undefined;
  let ended = true;
  for (
    let attempt = 0;
    attempt < LIST_ATTEMPTS && ended && found.size !== expected;
    attempt++
  ) {
    const seen = new Set<unknown>();
    ended = false;
    for (let page = 0; page < MAX_PAGES && !ended; page++) {
      const answer = await fetchPage({ page, size: PAGE_SIZE });
      response = answer.response;
      if (!response.ok || !Array.isArray(answer.data)) {
        return { ...answer, failure: 'the listing was not served' };
      }
      const items = answer.data as Items;
      const before = seen.size;
      for (const item of items) {
        seen.add(item['id']);
        if (isOwn(item)) found.set(item['id'], item);
      }
      // The JVM role listing ignores paging and answers every page alike.
      ended = items.length !== PAGE_SIZE || seen.size === before;
    }
  }
  const own = [...found.values()].sort(
    (a, b) => (a['id'] as number) - (b['id'] as number),
  );
  return {
    data: own,
    response: response as Response,
    failure: !ended
      ? `the listing did not end within ${MAX_PAGES} pages`
      : own.length !== expected
        ? `found ${own.length} of the ${expected} rows this run made`
        : undefined,
  };
}

function idOf(data: unknown, what: string): number {
  const id = (data as { id?: unknown } | undefined)?.id;
  if (typeof id !== 'number') throw new Error(`${what} returned no id`);
  return id;
}

// Runs every contract operation once or more against one backend and returns
// what it answered, normalised. Everything it creates it removes again.
export async function runScenario(
  side: Side,
  input: ScenarioInput,
): Promise<StepResult[]> {
  const results: StepResult[] = [];
  const substitutions = new Map<string, string>();
  const record = async (
    step: string,
    operationId: string,
    call: Promise<Answer>,
  ): Promise<unknown> => {
    const { data, error, response, failure } = await call;
    const body = data ?? error;
    results.push({
      step,
      operationId,
      status: response.status,
      contentType: (response.headers.get('content-type') ?? '').split(';')[0],
      body: normalise(response.ok ? body : (body ?? null), substitutions),
      ...(failure && { failure }),
    });
    return data;
  };

  // A refused delete leaves its row for the cleanup to remove.
  const deleted = () => results.at(-1)?.status === 204;

  const anonymous = side.clients();
  // The admin first: on the wrong environment it cannot log in, and nothing
  // has been created yet.
  const adminToken = await login(anonymous.identity, input.admin);
  assertNotPrdToken(adminToken);
  const admin = side.clients(adminToken);

  // The sweeper keys on the parity- prefix.
  const name = `parity-${input.runId}-${side.label}`;
  const email = `${name}@example.com`;
  const otherEmail = `${name}-member@example.com`;
  const credentials = { emailAddress: email, password: input.password };
  substitutions.set(otherEmail, '<member-email>');
  substitutions.set(email, '<email>');
  substitutions.set(name, '<name>');

  const users: number[] = [];
  let roleId: number | undefined;
  let cleaning: Promise<void> | undefined;
  const cleanUpOnce = () => (cleaning ??= cleanUp(admin, users, roleId));
  input.defer?.(cleanUpOnce);
  try {
    const userId = idOf(
      await record(
        'register',
        'registerUser',
        anonymous.identity.POST('/auth/user', { body: credentials }),
      ),
      'registerUser',
    );
    users.push(userId);

    await record(
      'sign in with a wrong password',
      'authenticate',
      anonymous.identity.POST('/auth/authenticate', {
        body: { emailAddress: email, password: `${input.password}x` },
      }),
    );
    const signedIn = (await record(
      'sign in',
      'authenticate',
      anonymous.identity.POST('/auth/authenticate', { body: credentials }),
    )) as { jwtToken?: string } | undefined;
    if (!signedIn?.jwtToken) throw new Error(`${side.label} sign in failed`);
    const user = side.clients(signedIn.jwtToken);
    const self = { params: { path: { userId } } };

    await record(
      'read self by id',
      'getUserById',
      user.identity.GET('/api/users/{userId}', self),
    );
    await record(
      'read self by email',
      'getUserByEmailAddress',
      user.identity.GET('/api/users/email/{emailAddress}', {
        params: { path: { emailAddress: email } },
      }),
    );
    await record(
      'update self',
      'updateUser',
      user.identity.PUT('/api/users/{userId}', {
        ...self,
        body: { ...credentials, currentPassword: input.password },
      }),
    );

    await record(
      'read a profile before creating one',
      'getProfileByUserId',
      user.profile.GET('/api/profiles/by-user/{userId}', self),
    );
    const profileId = idOf(
      await record(
        'create a profile',
        'createProfile',
        user.profile.POST('/api/profiles', {
          body: { ...profileBody, userId },
        }),
      ),
      'createProfile',
    );
    const byId = { params: { path: { profileId } } };

    await record(
      'read the profile by id',
      'getProfileById',
      user.profile.GET('/api/profiles/{profileId}', byId),
    );
    await record(
      'read the profile by user',
      'getProfileByUserId',
      user.profile.GET('/api/profiles/by-user/{userId}', self),
    );
    await record(
      'update the profile by id',
      'updateProfileById',
      user.profile.PUT('/api/profiles/{profileId}', {
        ...byId,
        body: { ...profileBody, middleName: 'M' },
      }),
    );
    await record(
      'update the profile by user',
      'updateProfileByUserId',
      user.profile.PUT('/api/profiles/by-user/{userId}', {
        ...self,
        body: { ...profileBody, lastName: 'Changed' },
      }),
    );
    await record(
      'reject an invalid profile',
      'updateProfileByUserId',
      user.profile.PUT('/api/profiles/by-user/{userId}', {
        ...self,
        body: { ...profileBody, firstName: '' },
      }),
    );

    const added = (await record(
      'add an address',
      'addAddress',
      user.profile.POST('/api/profiles/{profileId}/address', {
        ...byId,
        body: address,
      }),
    )) as { addresses?: { id?: number }[] } | undefined;
    const addressId = added?.addresses?.[0]?.id ?? 0;
    const addressPath = { params: { path: { profileId, addressId } } };
    await record(
      'update the address',
      'updateAddress',
      user.profile.PUT('/api/profiles/{profileId}/address/{addressId}', {
        ...addressPath,
        body: { ...address, city: 'Elsewhere' },
      }),
    );
    await record(
      'delete the address',
      'deleteAddress',
      user.profile.DELETE(
        '/api/profiles/{profileId}/address/{addressId}',
        addressPath,
      ),
    );

    // The contract types the binary field as a string; the serializer replaces
    // the placeholder with the real multipart form.
    const upload = {
      ...byId,
      body: { icon: '' },
      bodySerializer: () => iconForm(),
    };
    await record(
      'add an icon',
      'addIcon',
      user.profile.POST('/api/profiles/{profileId}/icon', upload),
    );
    await record(
      'read the icon',
      'getProfileIcon',
      user.profile.GET('/api/profiles/{profileId}/icon', {
        ...byId,
        parseAs: 'arrayBuffer',
      }),
    );
    await record(
      'replace the icon',
      'updateIcon',
      user.profile.PUT('/api/profiles/{profileId}/icon', upload),
    );
    await record(
      'delete the icon',
      'deleteIcon',
      user.profile.DELETE('/api/profiles/{profileId}/icon', byId),
    );

    await record(
      'list profiles',
      'getProfiles',
      listOwn(
        (query) => admin.profile.GET('/api/profiles', { params: { query } }),
        (item) => users.includes(item['userId'] as number),
        1,
      ),
    );
    const memberId = idOf(
      await record(
        'admin creates a user',
        'createUser',
        admin.identity.POST('/api/users', {
          body: { emailAddress: otherEmail, password: input.password },
        }),
      ),
      'createUser',
    );
    users.push(memberId);
    await record(
      'list users',
      'getAllUsers',
      listOwn(
        (query) => admin.identity.GET('/api/users', { params: { query } }),
        (item) => users.includes(item['id'] as number),
        users.length,
      ),
    );

    const role = { name, description: 'parity role' };
    roleId = idOf(
      await record(
        'create a role',
        'createRole',
        admin.identity.POST('/api/roles', { body: role }),
      ),
      'createRole',
    );
    const createdRoleId = roleId;
    const rolePath = { params: { path: { roleId: createdRoleId } } };

    await record(
      'list roles',
      'getAllRoles',
      listOwn(
        (query) => admin.identity.GET('/api/roles', { params: { query } }),
        (item) => item['id'] === createdRoleId,
        1,
      ),
    );
    await record(
      'read the role by id',
      'getRoleById',
      admin.identity.GET('/api/roles/{roleId}', rolePath),
    );
    await record(
      'read the role by name',
      'getRoleByName',
      admin.identity.GET('/api/roles/name/{roleName}', {
        params: { path: { roleName: name } },
      }),
    );
    await record(
      'update the role',
      'updateRole',
      admin.identity.PUT('/api/roles/{roleId}', {
        ...rolePath,
        body: { ...role, description: 'parity role, updated' },
      }),
    );
    await record(
      'grant a user to the role',
      'grantUsersToRole',
      admin.identity.PUT('/api/roles/{roleId}/users/grant', {
        ...rolePath,
        body: [memberId],
      }),
    );
    await record(
      'revoke the user from the role',
      'revokeUsersFromRole',
      admin.identity.PUT('/api/roles/{roleId}/users/revoke', {
        ...rolePath,
        body: [memberId],
      }),
    );
    const memberPath = { params: { path: { userId: memberId } } };
    await record(
      'grant the role to a user',
      'grantRolesToUser',
      admin.identity.PUT('/api/users/{userId}/roles/grant', {
        ...memberPath,
        body: [createdRoleId],
      }),
    );
    await record(
      'revoke the role from the user',
      'revokeRolesFromUser',
      admin.identity.PUT('/api/users/{userId}/roles/revoke', {
        ...memberPath,
        body: [createdRoleId],
      }),
    );
    await record(
      'delete the role',
      'deleteRole',
      admin.identity.DELETE('/api/roles/{roleId}', rolePath),
    );
    if (deleted()) roleId = undefined;

    await record(
      'delete the profile by id',
      'deleteProfileById',
      user.profile.DELETE('/api/profiles/{profileId}', byId),
    );
    await record(
      'read a deleted profile by id',
      'getProfileById',
      user.profile.GET('/api/profiles/{profileId}', byId),
    );
    const recreated = await record(
      'create the profile again',
      'createProfile',
      user.profile.POST('/api/profiles', {
        body: { ...profileBody, userId },
      }),
    );
    idOf(recreated, 'createProfile');
    await record(
      'delete the profile by user',
      'deleteProfileByUserId',
      user.profile.DELETE('/api/profiles/by-user/{userId}', self),
    );
    await record(
      'delete self',
      'deleteUser',
      user.identity.DELETE('/api/users/{userId}', self),
    );
    if (deleted()) users.splice(users.indexOf(userId), 1);
  } finally {
    await cleanUpOnce();
  }
  return results;
}

async function cleanUp(
  admin: ApiClients,
  users: readonly number[],
  roleId: number | undefined,
): Promise<void> {
  const leaks: string[] = [];
  // One failed delete must not leave the rows after it behind.
  const remove = async (
    what: string,
    send: () => Promise<{ response: Response }>,
  ) => {
    try {
      const { status } = (await send()).response;
      if (status !== 204 && status !== 404) {
        leaks.push(`${what}: HTTP ${status}`);
      }
    } catch (error) {
      leaks.push(
        `${what}: ${error instanceof Error ? error.message : String(error)}`,
      );
    }
  };
  if (roleId !== undefined) {
    await remove(`role ${roleId}`, () =>
      admin.identity.DELETE('/api/roles/{roleId}', {
        params: { path: { roleId } },
      }),
    );
  }
  for (const userId of users) {
    const path = { params: { path: { userId } } };
    await remove(`profile of user ${userId}`, () =>
      admin.profile.DELETE('/api/profiles/by-user/{userId}', path),
    );
    await remove(`user ${userId}`, () =>
      admin.identity.DELETE('/api/users/{userId}', path),
    );
  }
  if (leaks.length > 0) {
    throw new Error(
      `Parity cleanup left rows behind:\n  ${leaks.join('\n  ')}`,
    );
  }
}
