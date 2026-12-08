// Pure derivations over a /api/forecast payload (day tiles, today's budget, KPI subtitles).
import type { DayTile, ForecastPayload } from './types';

export function buildDayTiles(forecast: ForecastPayload | null): DayTile[] {
  const fc = forecast?.forecast || [];
  if (!fc.length || forecast?.ready === false) return [];
  const days: {
    key: string;
    date: Date;
    solarWh: number;
    minSoc: number;
    maxSoc: number;
    startSoc: number;
    endSoc: number;
    depleted: boolean;
  }[] = [];
  let currentKey: string | null = null;
  let current: (typeof days)[0] | null = null;
  // Day 0 starts at current SOC; later days inherit the prior day's end.
  let prevEnd = Number(forecast?.starting_soc_pct ?? forecast?.start_soc ?? 0);
  for (const h of fc) {
    if (h.ts == null) continue;
    const intervalTs = h.duration_h != null ? h.ts - 3600 : h.ts;
    const dur = h.duration_h != null ? Math.max(0, Math.min(1, Number(h.duration_h))) : 1;
    const d = new Date(intervalTs * 1000);
    const key = d.toDateString();
    if (key !== currentKey) {
      if (current) {
        days.push(current);
        prevEnd = current.endSoc;
      }
      currentKey = key;
      current = {
        key,
        date: d,
        solarWh: 0,
        minSoc: Infinity,
        maxSoc: -Infinity,
        startSoc: prevEnd,
        endSoc: prevEnd,
        depleted: false,
      };
    }
    if (!current) continue;
    current.solarWh += Number(h.solar_w ?? 0) * dur;
    const s = Number(h.predicted_soc ?? h.soc_pct);
    if (Number.isFinite(s)) {
      if (s < current.minSoc) current.minSoc = s;
      if (s > current.maxSoc) current.maxSoc = s;
      current.endSoc = s;
      if (s <= 0.5) current.depleted = true;
    }
  }
  if (current) days.push(current);
  if (days.length > 0) {
    const todayActualWh = Number(forecast?.today_actual_solar_wh ?? 0);
    if (todayActualWh > 0) days[0].solarWh += todayActualWh;
  }
  const now = new Date();
  const todayMs = Date.UTC(now.getFullYear(), now.getMonth(), now.getDate());
  return days.slice(0, 7).map((d) => {
    const dayMs = Date.UTC(d.date.getFullYear(), d.date.getMonth(), d.date.getDate());
    const diffDays = Math.round((dayMs - todayMs) / 86400000);
    let label = d.date.toLocaleDateString([], {
      weekday: 'short',
      month: 'numeric',
      day: 'numeric',
    });
    if (diffDays === 0) label = 'Today';
    else if (diffDays === 1) label = 'Tomorrow';
    const minSoc = d.minSoc === Infinity ? NaN : d.minSoc;
    const maxSoc = d.maxSoc === -Infinity ? NaN : d.maxSoc;
    let cls = '';
    if (d.depleted) cls = 'tile-bad';
    else if (Number.isFinite(minSoc) && minSoc < 20) cls = 'tile-warn';
    else if (Number.isFinite(minSoc)) cls = 'tile-good';
    // Surface intraday trough when it dips well below the day-end SOC.
    const showLow =
      Number.isFinite(minSoc) && Number.isFinite(d.endSoc) && minSoc < d.endSoc - 5;
    return {
      key: d.key,
      label,
      startSoc: d.startSoc,
      endSoc: d.endSoc,
      minSoc,
      maxSoc,
      solarKwh: d.solarWh / 1000,
      depleted: d.depleted,
      showLow,
      cls,
    };
  });
}

export function buildBudget(forecast: ForecastPayload | null) {
  const j = forecast;
  const fc = j?.forecast || [];
  if (!fc.length || !j?.ready) return null;

  // Prefer explicit payload narrative fields when present.
  if (
    j.solar_wh != null ||
    j.load_wh != null ||
    j.start_soc != null ||
    j.end_soc != null
  ) {
    return {
      solarKwh: Number(j.solar_wh ?? 0) / 1000,
      loadKwh: Number(j.load_wh ?? 0) / 1000,
      socStart: Number(j.start_soc ?? j.starting_soc_pct ?? NaN),
      socEnd: Number(j.end_soc ?? NaN),
      hours: fc.length,
      peakSolar: Math.max(...fc.map((h) => Number(h.solar_w ?? 0)), 0),
      netKwh: null as number | null,
      lossKwh: null as number | null,
      fromPayload: true,
    };
  }

  let i = 0;
  while (i < fc.length && (fc[i].solar_w || 0) <= 0) i++;
  const dawnIdx = i;
  while (i < fc.length && (fc[i].solar_w || 0) > 0) i++;
  if (i <= dawnIdx) return { afterSunset: true as const };

  const socStart =
    dawnIdx > 0
      ? Number(fc[dawnIdx - 1].predicted_soc ?? fc[dawnIdx - 1].soc_pct)
      : Number(j.starting_soc_pct ?? NaN);
  const window = fc.slice(dawnIdx, i);
  const eff = Number(j.charge_efficiency ?? 0.85);
  let solarWh = 0;
  let loadWh = 0;
  let storedWh = 0;
  let peakSolar = 0;
  for (const h of window) {
    const dur = h.duration_h != null ? Math.max(0, Math.min(1, Number(h.duration_h))) : 1;
    const solar = Number(h.solar_w ?? 0);
    const load = Number(h.load_w ?? 0);
    const net = solar - load;
    solarWh += solar * dur;
    loadWh += load * dur;
    storedWh += (net > 0 ? net * eff : net) * dur;
    if (solar > peakSolar) peakSolar = solar;
  }
  const socEnd = Number(
    window[window.length - 1]?.predicted_soc ?? window[window.length - 1]?.soc_pct,
  );
  return {
    solarKwh: solarWh / 1000,
    loadKwh: loadWh / 1000,
    socStart,
    socEnd,
    hours: window.length,
    peakSolar,
    netKwh: storedWh / 1000,
    lossKwh: (solarWh - loadWh - storedWh) / 1000,
    fromPayload: false,
  };
}

export function coefficientSubtitle(forecast: ForecastPayload | null): string {
  const j = forecast;
  if (!j) return '—';
  const minFit = 2;
  const samples = j.fit_samples ?? 0;
  if (j.solar_coefficient === 0) return 'no solar production detected on this device';
  if (samples >= minFit) return `learned from ${samples} hourly samples`;
  const need = Math.max(1, minFit - samples);
  return `default — need ${need} more daylight hours of data to fit`;
}

export function loadSubtitle(forecast: ForecastPayload | null): string {
  const j = forecast;
  if (!j) return '—';
  if (j.parasitic_w != null) {
    const idle = Math.round(Number(j.parasitic_w));
    const packs = Number(j.pack_baseline_w || 0);
    return packs
      ? `idle ${idle} W when inverter on · +${Math.round(packs)} W packs`
      : `idle ${idle} W when inverter on`;
  }
  return 'idle 0 W when inverter off';
}
