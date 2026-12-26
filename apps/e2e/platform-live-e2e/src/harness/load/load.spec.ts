import { describe, expect, it } from 'vitest';
import { profileByName } from '../profiles';
import { loadConfig } from './config';
import { pace } from './pacer';
import { summarise } from './summary';

const env = { E2E_LOAD_RPS: '10', E2E_LOAD_DURATION_SECONDS: '2' };
const non = profileByName('non-public');

function clock() {
  let now = 0;
  return {
    now: () => now,
    sleep: async (ms: number) => {
      now += ms;
    },
  };
}

describe('loadConfig', () => {
  it('refuses every prd profile, however it is configured', () => {
    for (const name of ['prd-public', 'prd-incluster'] as const) {
      expect(() => loadConfig(profileByName(name), env)).toThrow(
        /Load never runs on prd-/,
      );
    }
  });

  it('has no default rate or duration and caps both', () => {
    expect(() => loadConfig(non, {})).toThrow(/E2E_LOAD_RPS is not set/);
    expect(() => loadConfig(non, { E2E_LOAD_RPS: '1' })).toThrow(/DURATION/);
    for (const bad of [
      { ...env, E2E_LOAD_RPS: '51' },
      { ...env, E2E_LOAD_RPS: 'fast' },
      { ...env, E2E_LOAD_DURATION_SECONDS: '3601' },
    ]) {
      expect(() => loadConfig(non, bad)).toThrow(/must be between/);
    }
  });
});

describe('pace', () => {
  it('sends at the requested rate for the requested time', async () => {
    const time = clock();
    const sentAt: number[] = [];
    const result = await pace(
      { rps: 10, durationMs: 2000, maxInFlight: 4, abortErrorRate: 0.5 },
      () => ({
        operation: 'read',
        send: async () => {
          sentAt.push(time.now());
          return true;
        },
      }),
      time,
    );
    expect(result).toMatchObject({ planned: 20, dropped: 0 });
    expect(sentAt).toHaveLength(20);
    expect(sentAt.slice(0, 3)).toEqual([0, 100, 200]);
  });

  it('counts what the in-flight cap kept it from sending', async () => {
    let release!: () => void;
    const stuck = new Promise<void>((resolve) => {
      release = resolve;
    });
    const time = clock();
    const running = pace(
      { rps: 10, durationMs: 1000, maxInFlight: 2, abortErrorRate: 0.5 },
      () => ({
        operation: 'read',
        send: async () => {
          await stuck;
          return true;
        },
      }),
      { now: time.now, sleep: async (ms) => time.sleep(ms) },
    );
    await new Promise((resolve) => setTimeout(resolve, 0));
    release();
    const result = await running;
    expect(result.samples.length + result.dropped).toBe(10);
    expect(result.dropped).toBeGreaterThan(0);
  });
});

describe('pace abort', () => {
  const run = (ok: (i: number) => boolean, abortErrorRate = 0.5) =>
    pace(
      { rps: 10, durationMs: 60_000, maxInFlight: 4, abortErrorRate },
      (i) => ({ operation: 'read', send: async () => ok(i) }),
      clock(),
    );

  it('stops once errors are sustained', async () => {
    const result = await run(() => false);
    expect(result.aborted).toBe(true);
    expect(result.samples.length).toBeLessThan(60);
    expect(summarise(result, loadConfig(non, env)).failures).toContainEqual(
      expect.stringContaining('aborted'),
    );
  });

  it('rides out a burst and honours the configured threshold', async () => {
    const burst = await run((i) => i < 100 || i >= 120);
    expect(burst).toMatchObject({ aborted: false, planned: 600 });
    expect((await run((i) => i % 5 !== 0, 0.1)).aborted).toBe(true);
    expect(
      loadConfig(non, { ...env, E2E_LOAD_ABORT_ERROR_RATE: '0.2' })
        .abortErrorRate,
    ).toBe(0.2);
  });
});

describe('pace failures', () => {
  it('records which read was rejected', async () => {
    const result = await pace(
      { rps: 10, durationMs: 200, maxInFlight: 4, abortErrorRate: 0.5 },
      (i) => ({
        operation: i === 0 ? 'getUserById' : 'getProfileByUserId',
        send: async () => {
          if (i === 1) throw new Error('socket hang up');
          return true;
        },
      }),
      clock(),
    );
    expect(result.samples).toEqual([
      expect.objectContaining({ operation: 'getUserById', ok: true }),
      expect.objectContaining({ operation: 'getProfileByUserId', ok: false }),
    ]);
  });
});

describe('summarise', () => {
  const config = loadConfig(non, env);
  const sample = (ok: boolean) => ({ operation: 'read', ok, latencyMs: 5 });

  it('passes a clean run and fails on errors, drops or silence', () => {
    const run = (samples: ReturnType<typeof sample>[], dropped = 0) =>
      summarise({ planned: 20, dropped, aborted: false, samples }, config)
        .failures;
    expect(run(Array(20).fill(sample(true)))).toEqual([]);
    expect(run([...Array(19).fill(sample(true)), sample(false)])).toEqual([
      expect.stringContaining('error rate'),
    ]);
    expect(run(Array(10).fill(sample(true)), 10)).toEqual([
      expect.stringContaining('not sent'),
    ]);
    expect(run([])).toHaveLength(1);
  });
});
