import { isDeepStrictEqual } from 'node:util';

export interface StepResult {
  readonly step: string;
  readonly operationId: string;
  readonly status: number;
  readonly contentType: string;
  readonly body: unknown;
  readonly failure?: string;
}

// Differences the cutover accepted, by step and the (JVM, Go) status pair.
// One accepted body difference never reaches a row: Go's profile listing omits
// the icon bytes, and the listing step runs after the icon has been deleted.
export const ACCEPTED: Readonly<
  Record<string, readonly (readonly [number, number])[]>
> = {
  'read a deleted profile by id': [[403, 404]],
};

// Steps that ask for something both backends must refuse. Every other step
// must succeed on both, or two equally broken backends would compare as equal.
export const REFUSED: ReadonlySet<string> = new Set([
  'sign in with a wrong password',
  'read a profile before creating one',
  'reject an invalid profile',
  'read a deleted profile by id',
]);

export type Verdict = 'same' | 'accepted' | 'different' | 'failed';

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
    const family = REFUSED.has(a.step) ? 4 : 2;
    const expected = [a, b].every((r) => Math.floor(r.status / 100) === family);
    const unproven = a.failure !== undefined || b.failure !== undefined;
    return {
      step: a.step,
      operationId: a.operationId,
      verdict: accepted
        ? 'accepted'
        : !same
          ? 'different'
          : expected && !unproven
            ? 'same'
            : 'failed',
      jvm: a,
      go: b,
    };
  });
}

export function renderReport(rows: readonly Row[]): string {
  const operations = new Set(rows.map((r) => r.operationId));
  const broken = rows.filter(
    (r) => r.verdict === 'different' || r.verdict === 'failed',
  );
  const different = new Set(broken.map((r) => r.operationId));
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
  for (const r of broken) {
    const show = ({ status, contentType, body, failure }: StepResult) =>
      JSON.stringify({ status, contentType, body, failure });
    lines.push('', `## ${r.step}`, `JVM: ${show(r.jvm)}`, `Go: ${show(r.go)}`);
  }
  return `${lines.join('\n')}\n`;
}
