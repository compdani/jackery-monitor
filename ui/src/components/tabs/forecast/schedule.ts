// Pure date / load-window helpers for the Forecast tab's load calendar.
import { WEEKDAY_LABELS, type LearnedHourRow, type LearnedSample, type LoadWindow } from './types';

export function newWindowId() {
  return Math.random().toString(16).slice(2, 10);
}

export function localDateStr(d: Date): string {
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

export function parseLocalDate(s: string): Date {
  const [y, m, d] = s.split('-').map(Number);
  return new Date(y, (m || 1) - 1, d || 1);
}

/** JS getDay(): Sun=0 … Sat=6 → Mon=0 … Sun=6 */
export function mondayIndex(d: Date): number {
  return (d.getDay() + 6) % 7;
}

export function weekStrip(focus: string): { date: string; label: string; dow: string }[] {
  const base = parseLocalDate(focus);
  const monOff = mondayIndex(base);
  // Construct dates without mutating (avoids SvelteDate autofixer nudge).
  const monday = new Date(base.getFullYear(), base.getMonth(), base.getDate() - monOff);
  const out: { date: string; label: string; dow: string }[] = [];
  for (let i = 0; i < 7; i++) {
    const d = new Date(monday.getFullYear(), monday.getMonth(), monday.getDate() + i);
    out.push({
      date: localDateStr(d),
      label: String(d.getDate()),
      dow: WEEKDAY_LABELS[i],
    });
  }
  return out;
}

export function eventsForDate(windows: LoadWindow[], date: string): { w: LoadWindow; i: number }[] {
  const wd = mondayIndex(parseLocalDate(date));
  const rows: { w: LoadWindow; i: number }[] = [];
  windows.forEach((w, i) => {
    if (w.kind === 'once' && w.date === date) rows.push({ w, i });
    else if (w.kind === 'weekly' && (w.weekdays || []).includes(wd)) rows.push({ w, i });
  });
  return rows.sort((a, b) => (a.w.start || '').localeCompare(b.w.start || ''));
}

export function legacyDaysToWeekdays(days: string | undefined): number[] {
  if (days === 'weekend') return [5, 6];
  if (days === 'weekday') return [0, 1, 2, 3, 4];
  return [0, 1, 2, 3, 4, 5, 6];
}

export function normalizeWindows(
  windows: (Partial<LoadWindow> & { days?: string })[] | undefined,
): LoadWindow[] {
  if (!Array.isArray(windows)) return [];
  const seenIds: string[] = [];
  return windows.map((w) => {
    let kind: 'once' | 'weekly' = w.kind === 'once' ? 'once' : 'weekly';
    let date = w.date ?? null;
    let weekdays = w.weekdays ?? null;
    if (!w.kind && w.days) {
      kind = 'weekly';
      weekdays = legacyDaysToWeekdays(w.days);
      date = null;
    }
    if (kind === 'weekly' && (!weekdays || !weekdays.length)) {
      weekdays = [0, 1, 2, 3, 4, 5, 6];
    }
    if (kind === 'once' && !date) {
      date = localDateStr(new Date());
    }
    let id = w.id;
    if (!id || seenIds.includes(id)) {
      id = newWindowId();
    }
    seenIds.push(id);
    return {
      id,
      label: w.label ?? '',
      start: w.start || '18:00',
      end: w.end || '22:00',
      watts: w.watts ?? 0,
      kind,
      date,
      weekdays,
    };
  });
}

export function eventBadge(w: LoadWindow): string {
  if (w.kind === 'once') return w.date || 'once';
  const days = (w.weekdays || []).map((i) => WEEKDAY_LABELS[i] || '?').join(' ');
  return days || 'weekly';
}

export function buildLearnedRows(samples: LearnedSample[] | undefined): LearnedHourRow[] {
  const byHour: Record<number, LearnedHourRow> = {};
  for (const r of samples || []) {
    const h = Number(r.hour);
    if (!Number.isFinite(h)) continue;
    if (!byHour[h]) byHour[h] = { hour: h, weekday: '—', weekend: '—' };
    const watts = Math.round(Number(r.watts));
    if (r.weekend) byHour[h].weekend = watts;
    else byHour[h].weekday = watts;
  }
  return Object.keys(byHour)
    .map(Number)
    .sort((a, b) => a - b)
    .map((h) => byHour[h]);
}

export function padHour(h: number) {
  return String(h).padStart(2, '0') + ':00';
}
