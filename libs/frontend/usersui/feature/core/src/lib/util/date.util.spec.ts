import { afterEach, describe, expect, it, vi } from 'vitest';
import { Injector } from '@angular/core';
import { MAT_DATE_LOCALE } from '@angular/material/core';
import {
  dateFilterComparator,
  dateSortComparator,
  DateOnlyNativeDateAdapter,
  dateFormats,
  formatDateOnly,
  parseDateOnly,
} from './date.util';

describe('date-only values', () => {
  afterEach(() => vi.unstubAllEnvs());

  // Behind UTC, reading a UTC date locally loses a day; ahead of UTC, writing
  // a local date as UTC does.
  it.each([
    ['America/Chicago', 360],
    ['Europe/Paris', -60],
  ])('keeps the calendar day in %s', (zone, offset) => {
    vi.stubEnv('TZ', zone);
    expect(new Date(2024, 2, 9).getTimezoneOffset()).toBe(offset);
    expect(formatDateOnly(new Date(2024, 2, 10))).toBe('2024-03-10');
    expect(formatDateOnly(parseDateOnly('2024-03-10'))).toBe('2024-03-10');
  });

  it('parses the displayed typed format as a local calendar date', () => {
    expect(formatDateOnly(parseDateOnly('2024-03-10'))).toBe('2024-03-10');
  });

  it('accepts the slash format the form hint shows', () => {
    expect(formatDateOnly(parseDateOnly('2024/03/10'))).toBe('2024-03-10');
    expect(formatDateOnly(parseDateOnly('2024/3/9'))).toBe('2024-03-09');
  });

  it('keeps the date input display format unchanged', () => {
    const adapter = Injector.create({
      providers: [
        { provide: MAT_DATE_LOCALE, useValue: 'en-US' },
        DateOnlyNativeDateAdapter,
      ],
    }).get(DateOnlyNativeDateAdapter);
    expect(
      adapter.format(new Date(2024, 2, 10), dateFormats.display.dateInput),
    ).toBe('2024-03-10');
  });

  it('rejects invalid typed dates', () => {
    expect(parseDateOnly('2024-02-30')).toBeNull();
    expect(parseDateOnly('not-a-date')).toBeNull();
  });
});

describe('dateFilterComparator', () => {
  it('should return 0 when cellValue equals filterLocalDateAtMidnight', () => {
    const result = dateFilterComparator(
      new Date('2024-09-30T00:00:00.000Z'),
      '2024-09-30T00:00:00.000Z',
    );
    expect(result).toBe(0);
  });

  it('should return -1 when cellValue is before filterLocalDateAtMidnight', () => {
    const result = dateFilterComparator(
      new Date('2024-09-30T00:00:00.000z'),
      '2024-09-29T00:00:00.000Z',
    );
    expect(result).toBe(-1);
  });

  it('should return 1 when cellValue is after filterLocalDateAtMidnight', () => {
    const result = dateFilterComparator(
      new Date('2024-09-30T00:00:00.000Z'),
      '2024-10-01T00:00:00.000Z',
    );
    expect(result).toBe(1);
  });
});

describe('dateSortComparator', () => {
  it('should return a negative number when the first date is earlier than the second', () => {
    const result = dateSortComparator(
      '2024-09-29T00:00:00.000Z',
      '2024-09-30T00:00:00.000Z',
    );
    expect(result).toBeLessThan(0);
  });

  it('should return a positive number when the first date is later than the second', () => {
    const result = dateSortComparator(
      '2024-10-01T00:00:00.000Z',
      '2024-09-30T00:00:00.000Z',
    );
    expect(result).toBeGreaterThan(0);
  });

  it('should return 0 when both dates are the same', () => {
    const result = dateSortComparator(
      '2024-09-30T00:00:00.000Z',
      '2024-09-30T00:00:00.000Z',
    );
    expect(result).toBe(0);
  });
});
