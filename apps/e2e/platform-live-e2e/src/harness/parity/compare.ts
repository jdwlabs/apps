import { isDeepStrictEqual } from 'node:util';

export interface StepResult {
  readonly step: string;
  readonly operationId: string;
  readonly status: number;
  readonly contentType: string;
  readonly body: unknown;
}

// Differences the cutover accepted, by step and the (JVM, Go) status pair.
export const ACCEPTED: Readonly<
  Record<string, readonly (readonly [number, number])[]>
> = {
  'read a deleted profile by id': [[403, 404]],
};

export type Verdict = 'same' | 'accepted' | 'different';

export interface Row {
  readonly step: string;
  readonly operationId: string;
  readonly verdict: Verdict;
  readonly jvm: StepResult;
  readonly go: StepResult;
}

export function compare(
  jvm: readonly StepResult[],
  go: readonly StepResult[],
): Row[] {
  const names = (results: readonly StepResult[]) => results.map((r) => r.step);
  if (!isDeepStrictEqual(names(jvm), names(go))) {
    throw new Error('The two sides did not run the same steps');
  }
  return jvm.map((a, i) => {
    const b = go[i];
    const same =
      a.status === b.status &&
      a.contentType === b.contentType &&
      isDeepStrictEqual(a.body, b.body);
    const accepted = ACCEPTED[a.step]?.some(
      ([x, y]) => x === a.status && y === b.status,
    );
    return {
      step: a.step,
      operationId: a.operationId,
      verdict: same ? 'same' : accepted ? 'accepted' : 'different',
      jvm: a,
      go: b,
    };
  });
}

export function renderReport(rows: readonly Row[]): string {
  const operations = new Set(rows.map((r) => r.operationId));
  const different = new Set(
    rows.filter((r) => r.verdict === 'different').map((r) => r.operationId),
  );
  const lines = [
    `# Parity: ${operations.size - different.size}/${operations.size} operations match`,
    '',
    '| Step | Operation | JVM | Go | Verdict |',
    '| --- | --- | --- | --- | --- |',
    ...rows.map(
      (r) =>
        `| ${r.step} | ${r.operationId} | ${r.jvm.status} | ${r.go.status} | ${r.verdict} |`,
    ),
  ];
  for (const r of rows.filter((row) => row.verdict === 'different')) {
    const show = ({ status, contentType, body }: StepResult) =>
      JSON.stringify({ status, contentType, body });
    lines.push('', `## ${r.step}`, `JVM: ${show(r.jvm)}`, `Go: ${show(r.go)}`);
  }
  return `${lines.join('\n')}\n`;
}
