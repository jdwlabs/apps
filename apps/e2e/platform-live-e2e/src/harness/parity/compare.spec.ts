import { describe, expect, it } from 'vitest';
import { compare, type StepResult } from './compare';

const result = (step: string, status: number): StepResult => ({
  step,
  operationId: 'getProfileById',
  status,
  contentType: 'text/plain',
  body: `${status}`,
});

describe('compare', () => {
  it('accepts only the recorded status pair on the recorded step', () => {
    const step = 'read a deleted profile by id';
    const verdict = (name: string, jvm: number, go: number) =>
      compare([result(name, jvm)], [result(name, go)])[0].verdict;
    expect(verdict(step, 403, 404)).toBe('accepted');
    expect(verdict(step, 404, 403)).toBe('different');
    expect(verdict(step, 403, 500)).toBe('different');
    expect(verdict('read the profile by id', 403, 404)).toBe('different');
  });

  it('reports a content type difference', () => {
    const a = result('s', 404);
    expect(
      compare([a], [{ ...a, contentType: 'application/json' }])[0].verdict,
    ).toBe('different');
  });

  it('refuses sides that ran different steps', () => {
    expect(() => compare([result('a', 200)], [])).toThrow(/same steps/);
  });
});
