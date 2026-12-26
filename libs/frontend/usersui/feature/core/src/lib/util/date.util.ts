import { Injectable } from '@angular/core';
import { NativeDateAdapter } from '@angular/material/core';

export function parseDateOnly(value: unknown): Date | null {
  if (typeof value !== 'string') return null;
  const match = /^(\d{4})[-/](\d{1,2})[-/](\d{1,2})$/.exec(value);
  if (!match) return null;

  const [, yearText, monthText, dayText] = match;
  const year = Number(yearText);
  const month = Number(monthText);
  const day = Number(dayText);
  const date = new Date(0);
  date.setFullYear(year, month - 1, day);
  date.setHours(0, 0, 0, 0);

  return date.getFullYear() === year &&
    date.getMonth() === month - 1 &&
    date.getDate() === day
    ? date
    : null;
}

export function formatDateOnly(value: Date | null): string {
  if (!value || Number.isNaN(value.getTime())) return '';
  const year = value.getFullYear().toString().padStart(4, '0');
  const month = (value.getMonth() + 1).toString().padStart(2, '0');
  const day = value.getDate().toString().padStart(2, '0');
  return `${year}-${month}-${day}`;
}

@Injectable()
export class DateOnlyNativeDateAdapter extends NativeDateAdapter {
  override parse(value: unknown): Date | null {
    if (typeof value === 'string') {
      if (!value.trim()) return null;
      // The datepicker reads null as "empty", so bad text must be an invalid date.
      return parseDateOnly(value) ?? this.invalid();
    }
    return super.parse(value);
  }

  override format(date: Date, displayFormat: unknown): string {
    if (displayFormat === dateFormats.display.dateInput) {
      return formatDateOnly(date);
    }
    return super.format(date, displayFormat as object);
  }
}

export function dateFilterComparator(
  filterLocalDateAtMidnight: Date,
  cellValue: string,
) {
  const cellDate = new Date(cellValue);
  if (filterLocalDateAtMidnight.getTime() === cellDate.getTime()) return 0;
  if (cellDate < filterLocalDateAtMidnight) return -1;
  if (cellDate > filterLocalDateAtMidnight) return 1;
  return 0;
}

export function dateSortComparator(stringDate1: string, stringDate2: string) {
  const date1 = new Date(stringDate1);
  const date2 = new Date(stringDate2);
  if (date1 === null && date2 === null) return 0;
  if (date1 === null) return -1;
  if (date2 === null) return 1;
  return date1.getTime() - date2.getTime();
}

export const dateFormats = {
  parse: {
    dateInput: ['YYYY-MM-DD'],
  },
  display: {
    dateInput: 'YYYY-MM-DD',
    monthYearLabel: { month: 'short', year: 'numeric' },
    dateA11yLabel: { year: 'numeric', month: 'long', day: 'numeric' },
    monthYearA11yLabel: { year: 'numeric', month: 'long' },
  },
};
