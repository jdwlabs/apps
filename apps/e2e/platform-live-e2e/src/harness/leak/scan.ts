import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';

// An absent or empty report holds no password either, so it must not pass.
const REPORTS = ['results.json', 'junit.xml'];

// How the password reads inside a longer base64 body, such as an attachment in
// results.json: one form per byte alignment, without the characters shared with
// the neighbouring bytes.
function encodedForms(password: string): string[] {
  const length = Buffer.byteLength(password);
  return [0, 1, 2].map((offset) =>
    Buffer.from('\0'.repeat(offset) + password)
      .toString('base64')
      .slice([0, 2, 3][offset], Math.floor(((offset + length) * 4) / 3)),
  );
}

export function findLeaks(
  reportDir: string,
  output: string,
  password: string,
): string[] {
  if (!password) throw new Error('No password to search for');
  if (!output.trim()) throw new Error('No console output to search');
  for (const name of REPORTS) {
    if (!statSync(join(reportDir, name)).size) {
      throw new Error(`${name} is empty`);
    }
  }
  const needles = [password, ...encodedForms(password)];
  const holds = (text: Buffer) => needles.some((n) => text.includes(n));
  const files = readdirSync(reportDir, {
    recursive: true,
    withFileTypes: true,
  })
    .filter((entry) => entry.isFile())
    .map((entry) => join(entry.parentPath, entry.name));
  // A zip is a trace: compressed, so a byte search proves nothing about it.
  const leaks = files.filter(
    (file) => file.endsWith('.zip') || holds(readFileSync(file)),
  );
  return holds(Buffer.from(output)) ? ['console output', ...leaks] : leaks;
}

// Where each scenario must stop. A browser that does not launch or a page that
// does not load also fails all of them, with the password never in play.
const SCENARIOS = [
  {
    title: 'password field never takes input',
    stopsAt: ['toBeEditable'],
    typed: false,
  },
  {
    title: 'sign-in button stays disabled',
    stopsAt: ['locator.click: Timeout'],
    typed: true,
  },
  {
    title: 'sign-in never completes',
    stopsAt: ['toHaveAccessibleName'],
    typed: true,
  },
  {
    title: 'sign-in fails and cleanup hangs',
    stopsAt: ['toHaveAccessibleName', 'Tearing down "hungCleanup"'],
    typed: true,
  },
];

export const PASSWORD_TYPED = 'password-typed';

interface Suite {
  readonly suites?: readonly Suite[];
  readonly specs?: readonly {
    readonly title: string;
    readonly tests: readonly {
      readonly annotations: readonly { readonly type: string }[];
      readonly results: readonly {
        readonly errors: readonly { readonly message?: string }[];
      }[];
    }[];
  }[];
}

export function unprovenScenarios(report: Suite): string[] {
  const specs = (suite: Suite): NonNullable<Suite['specs']> => [
    ...(suite.specs ?? []),
    ...(suite.suites ?? []).flatMap(specs),
  ];
  const ran = specs(report);
  return SCENARIOS.filter(({ title, stopsAt, typed }) => {
    const run = ran.find((spec) => spec.title === title)?.tests[0];
    const errors = run?.results[0]?.errors ?? [];
    const stopped = stopsAt.every((step) =>
      errors.some((error) => error.message?.includes(step)),
    );
    const held = run?.annotations.some((note) => note.type === PASSWORD_TYPED);
    return !stopped || (typed && !held);
  }).map((scenario) => scenario.title);
}
