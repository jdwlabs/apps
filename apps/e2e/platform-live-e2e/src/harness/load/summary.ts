import type { LoadConfig } from './config';
import type { PaceResult } from './pacer';

export interface OperationSummary {
  readonly operation: string;
  readonly requests: number;
  readonly errors: number;
  readonly p50Ms: number;
  readonly p95Ms: number;
  readonly maxMs: number;
}

export interface LoadSummary {
  readonly planned: number;
  readonly sent: number;
  readonly dropped: number;
  readonly errorRate: number;
  readonly operations: readonly OperationSummary[];
  readonly failures: readonly string[];
}

function percentile(sorted: readonly number[], p: number): number {
  return Math.round(sorted[Math.max(0, Math.ceil(sorted.length * p) - 1)] ?? 0);
}

export function summarise(result: PaceResult, config: LoadConfig): LoadSummary {
  const names = [...new Set(result.samples.map((s) => s.operation))].sort();
  const operations = names.map((operation) => {
    const own = result.samples.filter((s) => s.operation === operation);
    const latencies = own.map((s) => s.latencyMs).sort((a, b) => a - b);
    return {
      operation,
      requests: own.length,
      errors: own.filter((s) => !s.ok).length,
      p50Ms: percentile(latencies, 0.5),
      p95Ms: percentile(latencies, 0.95),
      maxMs: percentile(latencies, 1),
    };
  });
  const sent = result.samples.length;
  const errorRate =
    sent === 0 ? 1 : result.samples.filter((s) => !s.ok).length / sent;
  const failures: string[] = [];
  if (result.aborted) {
    failures.push(
      `aborted after ${sent} requests: errors stayed over ${config.abortErrorRate}`,
    );
  }
  if (errorRate > config.maxErrorRate) {
    failures.push(
      `error rate ${errorRate.toFixed(3)} is over ${config.maxErrorRate}`,
    );
  }
  // A run that could not keep the rate has not tested the rate.
  if (result.dropped > result.planned * 0.05) {
    failures.push(`${result.dropped} of ${result.planned} requests not sent`);
  }
  return {
    planned: result.planned,
    sent,
    dropped: result.dropped,
    errorRate,
    operations,
    failures,
  };
}
