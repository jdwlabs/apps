import {
  loadRemote,
  registerRemotes,
} from '@module-federation/enhanced/runtime';

/**
 * Service discovery hands out either a remote's base URL or the full entry
 * URL. The runtime needs the entry file, so a base URL is completed here, with
 * any query string or fragment kept after the file name. Relative definitions
 * resolve against the page origin, as `@nx/angular/mf` did.
 */
export function remoteEntryUrl(
  url: string,
  origin: string = globalThis.location?.origin ?? 'http://localhost',
): string {
  const entry = new URL(url.trim(), new URL(origin).origin);
  if (!/\.(mjs|js|json)$/.test(entry.pathname)) {
    entry.pathname = `${entry.pathname.replace(/\/+$/, '')}/remoteEntry.mjs`;
  }
  return entry.href;
}

/** Container names are normalised to a valid identifier when the host builds. */
function containerName(remoteName: string): string {
  return remoteName
    .replace(/^[^a-zA-Z_$]/, '_')
    .replace(/[^a-zA-Z0-9_$]/g, '_');
}

/**
 * Takes the runtime as an argument so a test can hand it a fake: the unit-test
 * builder bundles each spec, which leaves vi.mock no module boundary to replace.
 */
export function createRemoteFederation(
  runtime: {
    loadRemote: typeof loadRemote;
    registerRemotes: typeof registerRemotes;
  } = { loadRemote, registerRemotes },
) {
  const definitions = new Map<string, string>();
  const registeredEntries = new Map<string, string>();

  function register(name: string): void {
    const url = definitions.get(name);
    if (url === undefined) {
      throw new Error(`Remote ${name} has no definition`);
    }
    const entry = remoteEntryUrl(url);
    if (registeredEntries.get(name) === entry) {
      return;
    }
    runtime.registerRemotes(
      [
        {
          name,
          entry,
          // A manifest carries its own type; a bare entry file is an ES module.
          ...(new URL(entry).pathname.endsWith('.json')
            ? {}
            : { type: 'module' as const }),
        },
      ],
      { force: true },
    );
    registeredEntries.set(name, entry);
  }

  return {
    /**
     * Only records where each remote lives. A registered remote takes part in
     * shared-version resolution at once, and one built against another Angular
     * version makes that throw. Registering before bootstrap would let a single
     * mismatched remote blank the whole shell, so it waits until the remote is
     * opened and the failure can only reach that remote's own route.
     */
    setRemoteDefinitions(remotes: Record<string, string>): void {
      for (const [name, url] of Object.entries(remotes)) {
        definitions.set(containerName(name), url);
      }
    },

    async loadRemoteModule<T = Record<string, unknown>>(
      remoteName: string,
      moduleName: string,
    ): Promise<T> {
      const name = containerName(remoteName);
      register(name);
      const id = `${name}/${moduleName.replace(/^\.\//, '')}`;
      const loaded = await runtime.loadRemote<T>(id);
      if (!loaded) {
        throw new Error(`Remote module ${id} could not be loaded`);
      }
      return loaded;
    },
  };
}

export const { setRemoteDefinitions, loadRemoteModule } =
  createRemoteFederation();
