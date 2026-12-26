export interface PacerDeps {
  now(): number;
  sleep(ms: number): Promise<void>;
}

export interface PaceOptions {
  readonly rps: number;
  readonly durationMs: number;
  readonly maxInFlight: number;
  readonly abortErrorRate: number;
}

export interface Sample {
  readonly operation: string;
  readonly ok: boolean;
  readonly latencyMs: number;
}

// Named before it is sent, so a request that rejects is still attributed.
export interface Read {
  readonly operation: string;
  // Resolves to whether the answer was a success.
  send(): Promise<boolean>;
}

export interface PaceResult {
  readonly planned: number;
  readonly dropped: number;
  readonly aborted: boolean;
  readonly samples: readonly Sample[];
}

// Errors are sustained when they are over the threshold across the last five
// seconds of answers, or the last 20 at low rates, so one blip does not stop a
// run.
function failing(samples: readonly Sample[], options: PaceOptions): boolean {
  const window = Math.max(20, Math.ceil(options.rps * 5));
  if (samples.length < window) return false;
  const errors = samples.slice(-window).filter((s) => !s.ok).length;
  return errors / window > options.abortErrorRate;
}

// Fixed-rate schedule: a slow server does not slow the arrivals down, it fills
// the in-flight cap, and what could not be sent is counted rather than queued.
export async function pace(
  options: PaceOptions,
  read: (i: number) => Read,
  deps: PacerDeps,
): Promise<PaceResult> {
  const planned = Math.floor((options.rps * options.durationMs) / 1000);
  const start = deps.now();
  const samples: Sample[] = [];
  const inFlight = new Set<Promise<void>>();
  let dropped = 0;
  let aborted = false;
  for (let i = 0; i < planned; i++) {
    const wait = start + (i * 1000) / options.rps - deps.now();
    if (wait > 0) await deps.sleep(wait);
    // Stops piling requests onto a backend that is already failing them.
    if (failing(samples, options)) {
      aborted = true;
      break;
    }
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
    const { operation, send } = read(i);
    const request = send()
      .catch(() => false)
      .then((ok) => {
        samples.push({ operation, ok, latencyMs: deps.now() - sentAt });
        inFlight.delete(request);
      });
    inFlight.add(request);
  }
  await Promise.all(inFlight);
  return { planned, dropped, aborted, samples };
}
