export interface PacerDeps {
  now(): number;
  sleep(ms: number): Promise<void>;
}

export interface PaceOptions {
  readonly rps: number;
  readonly durationMs: number;
  readonly maxInFlight: number;
}

export interface Sample {
  readonly operation: string;
  readonly ok: boolean;
  readonly latencyMs: number;
}

export interface PaceResult {
  readonly planned: number;
  readonly dropped: number;
  readonly samples: readonly Sample[];
}

// Fixed-rate schedule: a slow server does not slow the arrivals down, it fills
// the in-flight cap, and what could not be sent is counted rather than queued.
export async function pace(
  options: PaceOptions,
  send: (i: number) => Promise<{ operation: string; ok: boolean }>,
  deps: PacerDeps,
): Promise<PaceResult> {
  const planned = Math.floor((options.rps * options.durationMs) / 1000);
  const start = deps.now();
  const samples: Sample[] = [];
  const inFlight = new Set<Promise<void>>();
  let dropped = 0;
  for (let i = 0; i < planned; i++) {
    const wait = start + (i * 1000) / options.rps - deps.now();
    if (wait > 0) await deps.sleep(wait);
    // A generator that fell behind stops at the deadline instead of bursting.
    if (deps.now() - start >= options.durationMs) {
      dropped += planned - i;
      break;
    }
    if (inFlight.size >= options.maxInFlight) {
      dropped += 1;
      continue;
    }
    const sentAt = deps.now();
    const request = send(i)
      .catch(() => ({ operation: 'request', ok: false }))
      .then((outcome) => {
        samples.push({ ...outcome, latencyMs: deps.now() - sentAt });
        inFlight.delete(request);
      });
    inFlight.add(request);
  }
  await Promise.all(inFlight);
  return { planned, dropped, samples };
}
