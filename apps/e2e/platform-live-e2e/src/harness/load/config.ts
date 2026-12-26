import type { Profile } from '../profiles';

export const MAX_RPS = 50;
export const MAX_DURATION_SECONDS = 3600;

export interface LoadConfig {
  readonly rps: number;
  readonly durationMs: number;
  readonly maxInFlight: number;
  readonly maxErrorRate: number;
  readonly abortErrorRate: number;
}

function number(
  env: Readonly<Record<string, string | undefined>>,
  key: string,
  { min, max }: { min: number; max: number },
  fallback?: number,
): number {
  const raw = env[key];
  if (raw === undefined || raw === '') {
    if (fallback !== undefined) return fallback;
    throw new Error(`${key} is not set`);
  }
  const value = Number(raw);
  if (!Number.isFinite(value) || value < min || value > max) {
    throw new Error(`${key} must be between ${min} and ${max}, got "${raw}"`);
  }
  return value;
}

// Rate and duration have no defaults: a load run is never started by accident.
export function loadConfig(
  profile: Profile,
  env: Readonly<Record<string, string | undefined>>,
): LoadConfig {
  if (profile.environment === 'prd') {
    throw new Error(`Load never runs on ${profile.name}`);
  }
  return {
    rps: number(env, 'E2E_LOAD_RPS', { min: 0.1, max: MAX_RPS }),
    durationMs:
      number(env, 'E2E_LOAD_DURATION_SECONDS', {
        min: 1,
        max: MAX_DURATION_SECONDS,
      }) * 1000,
    maxInFlight: 32,
    maxErrorRate: number(
      env,
      'E2E_LOAD_MAX_ERROR_RATE',
      { min: 0, max: 1 },
      0.01,
    ),
    abortErrorRate: number(
      env,
      'E2E_LOAD_ABORT_ERROR_RATE',
      { min: 0, max: 1 },
      0.5,
    ),
  };
}
