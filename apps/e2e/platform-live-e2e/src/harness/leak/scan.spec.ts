import { mkdtempSync, mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, expect, test } from 'vitest';
import { findLeaks, unprovenScenarios } from './scan';

const password = 'Dummy-Pw-planted';
let dir: string;

beforeEach(() => {
  dir = mkdtempSync(join(tmpdir(), 'leak-scan-'));
});
afterEach(() => rmSync(dir, { recursive: true, force: true }));

function writeReports() {
  writeFileSync(join(dir, 'results.json'), '{}');
  writeFileSync(join(dir, 'junit.xml'), '<testsuites/>');
}

test('clean output has no leaks', () => {
  writeReports();
  expect(findLeaks(dir, 'ran', password)).toEqual([]);
});

test('finds a password planted in a nested file and in the console', () => {
  writeReports();
  mkdirSync(join(dir, 'test-results'));
  const planted = join(dir, 'test-results', 'error-context.md');
  writeFileSync(planted, `value: ${password}`);
  expect(findLeaks(dir, `fill("${password}")`, password)).toEqual([
    'console output',
    planted,
  ]);
});

test('finds a base64 password at every alignment', () => {
  writeReports();
  const file = join(dir, 'results.json');
  for (const before of ['', 'a', 'ab', 'abc']) {
    for (const after of ['', 'z', 'yz']) {
      const body = Buffer.from(before + password + after).toString('base64');
      writeFileSync(file, `{"body":"${body}"}`);
      expect(findLeaks(dir, 'ran', password)).toEqual([file]);
      expect(findLeaks(dir, body, password)).toContain('console output');
    }
  }
});

test('reports a trace it cannot search', () => {
  writeReports();
  writeFileSync(join(dir, 'trace.zip'), 'zipped');
  expect(findLeaks(dir, 'ran', password)).toEqual([join(dir, 'trace.zip')]);
});

test('refuses to pass when there is nothing to scan', () => {
  expect(() => findLeaks(dir, 'ran', password)).toThrow('results.json');
  writeFileSync(join(dir, 'results.json'), '{}');
  expect(() => findLeaks(dir, 'ran', password)).toThrow('junit.xml');
  writeFileSync(join(dir, 'junit.xml'), '');
  expect(() => findLeaks(dir, 'ran', password)).toThrow('junit.xml is empty');
  writeReports();
  expect(() => findLeaks(dir, ' ', password)).toThrow('console output');
  expect(() => findLeaks(dir, 'ran', '')).toThrow('No password');
});

test('scenarios that never reached the password are unproven', () => {
  const launchFailure = {
    title: 'sign-in never completes',
    tests: [
      {
        annotations: [],
        results: [{ errors: [{ message: 'browserType.launch: failed' }] }],
      },
    ],
  };
  expect(unprovenScenarios({ suites: [{ specs: [launchFailure] }] })).toEqual([
    'password field never takes input',
    'sign-in button stays disabled',
    'sign-in never completes',
    'sign-in fails and cleanup hangs',
  ]);
  expect(unprovenScenarios({})).toHaveLength(4);
});
