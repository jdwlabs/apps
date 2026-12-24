import { createRemoteFederation, remoteEntryUrl } from './remote-federation';

describe('remote registration', () => {
  const runtime = { loadRemote: vi.fn(), registerRemotes: vi.fn() };
  let federation: ReturnType<typeof createRemoteFederation>;

  beforeEach(() => {
    runtime.loadRemote.mockReset().mockResolvedValue({ remoteRoutes: [] });
    runtime.registerRemotes.mockReset();
    federation = createRemoteFederation(runtime);
  });

  it('registers nothing until a remote is opened, and then only that one', async () => {
    const { setRemoteDefinitions, loadRemoteModule } = federation;
    setRemoteDefinitions({
      'lazy-a': 'http://localhost:4201',
      'lazy-b': 'http://localhost:4202',
    });
    expect(runtime.registerRemotes).not.toHaveBeenCalled();

    await loadRemoteModule('lazy-a', './Routes');

    expect(runtime.registerRemotes).toHaveBeenCalledTimes(1);
    expect(runtime.registerRemotes).toHaveBeenCalledWith(
      [
        {
          name: 'lazy_a',
          entry: 'http://localhost:4201/remoteEntry.mjs',
          type: 'module',
        },
      ],
      { force: true },
    );
    expect(runtime.loadRemote).toHaveBeenCalledWith('lazy_a/Routes');
  });

  it('registers again only when the definition changes', async () => {
    const { setRemoteDefinitions, loadRemoteModule } = federation;
    setRemoteDefinitions({ moved: 'http://localhost:4201' });
    await loadRemoteModule('moved', './Routes');
    await loadRemoteModule('moved', './Other');
    expect(runtime.registerRemotes).toHaveBeenCalledTimes(1);

    setRemoteDefinitions({ moved: 'http://localhost:4209' });
    await loadRemoteModule('moved', './Routes');
    expect(runtime.registerRemotes).toHaveBeenCalledTimes(2);
  });

  it('confines a malformed definition to the remote it belongs to', async () => {
    const { setRemoteDefinitions, loadRemoteModule } = federation;
    expect(() =>
      setRemoteDefinitions({
        broken: 'http://',
        healthy: 'http://localhost:4203',
      }),
    ).not.toThrow();

    await expect(loadRemoteModule('broken', './Routes')).rejects.toThrow();
    await expect(loadRemoteModule('healthy', './Routes')).resolves.toEqual({
      remoteRoutes: [],
    });
  });

  it('rejects a remote that was never defined', async () => {
    await expect(
      federation.loadRemoteModule('unknown', './Routes'),
    ).rejects.toThrow('Remote unknown has no definition');
    expect(runtime.registerRemotes).not.toHaveBeenCalled();
  });
});

describe('remoteEntryUrl', () => {
  it.each([
    // Bare origins and trailing slashes.
    ['http://localhost:4201', 'http://localhost:4201/remoteEntry.mjs'],
    ['http://localhost:4201/', 'http://localhost:4201/remoteEntry.mjs'],
    ['http://localhost:4201//', 'http://localhost:4201/remoteEntry.mjs'],
    ['  http://localhost:4201  ', 'http://localhost:4201/remoteEntry.mjs'],
    [
      'https://cdn.example.com/auth',
      'https://cdn.example.com/auth/remoteEntry.mjs',
    ],
    [
      'https://cdn.example.com/auth/',
      'https://cdn.example.com/auth/remoteEntry.mjs',
    ],
    // Entry files and manifests are used as given.
    [
      'http://localhost:4201/remoteEntry.mjs',
      'http://localhost:4201/remoteEntry.mjs',
    ],
    [
      'http://localhost:4201/remoteEntry.js',
      'http://localhost:4201/remoteEntry.js',
    ],
    [
      'http://localhost:4201/mf-manifest.json',
      'http://localhost:4201/mf-manifest.json',
    ],
    // Query strings and fragments stay after the entry file.
    [
      'http://localhost:4201/remoteEntry.js?v=2',
      'http://localhost:4201/remoteEntry.js?v=2',
    ],
    ['http://localhost:4201?v=2', 'http://localhost:4201/remoteEntry.mjs?v=2'],
    [
      'https://cdn.example.com/auth/?v=2#top',
      'https://cdn.example.com/auth/remoteEntry.mjs?v=2#top',
    ],
    [
      'https://cdn.example.com/auth?token=a/b.js',
      'https://cdn.example.com/auth/remoteEntry.mjs?token=a/b.js',
    ],
  ])('maps %s to %s', (input, expected) => {
    expect(remoteEntryUrl(input)).toBe(expected);
  });

  it.each([
    ['/authui', 'https://app.example.com/authui/remoteEntry.mjs'],
    ['/authui/', 'https://app.example.com/authui/remoteEntry.mjs'],
    ['authui', 'https://app.example.com/authui/remoteEntry.mjs'],
    ['/authui?v=2', 'https://app.example.com/authui/remoteEntry.mjs?v=2'],
    [
      '/authui/remoteEntry.mjs',
      'https://app.example.com/authui/remoteEntry.mjs',
    ],
    ['/', 'https://app.example.com/remoteEntry.mjs'],
  ])('resolves relative %s against the origin', (input, expected) => {
    expect(remoteEntryUrl(input, 'https://app.example.com')).toBe(expected);
  });

  it('ignores the base path, resolving against the origin only', () => {
    expect(remoteEntryUrl('authui', 'https://app.example.com/shell/')).toBe(
      'https://app.example.com/authui/remoteEntry.mjs',
    );
  });

  it('defaults the base to the page origin', () => {
    expect(remoteEntryUrl('/authui')).toBe(
      `${globalThis.location.origin}/authui/remoteEntry.mjs`,
    );
  });
});
