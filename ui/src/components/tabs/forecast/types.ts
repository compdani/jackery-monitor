// Shared Forecast tab types (API payload shapes of /api/forecast*).
import type { ForecastHour } from '$lib/types';

export type GeoHit = {
  name?: string;
  admin1?: string;
  country?: string;
  latitude: number;
  longitude: number;
  label?: string;
};

/** A forecast hour (wire type ForecastHour) plus the legacy `soc_pct` alias. */
export type ForecastPoint = Partial<ForecastHour> & { soc_pct?: number };

export type ForecastPayload = {
  ready?: boolean;
  reason?: string;
  configured?: boolean;
  forecast?: ForecastPoint[];
  fit?: { r2?: number; samples?: number };
  forecast_solar?: { pending?: boolean };
  summary?: Record<string, unknown>;
  starting_soc_pct?: number;
  charge_efficiency?: number;
  capacity_wh?: number;
  low_battery_threshold?: number;
  today_actual_solar_wh?: number;
  solar_wh?: number;
  load_wh?: number;
  start_soc?: number;
  end_soc?: number;
  solar_coefficient?: number;
  fit_samples?: number;
  overall_load_w?: number;
  parasitic_w?: number;
  pack_baseline_w?: number;
  charge_ceiling_pct?: number | null;
  load_mode?: 'historical' | 'scheduled' | string;
};

export type DayTile = {
  key: string;
  label: string;
  startSoc: number;
  endSoc: number;
  minSoc: number;
  maxSoc: number;
  solarKwh: number;
  depleted: boolean;
  showLow: boolean;
  cls: string;
};

export type LoadWindow = {
  id: string;
  label: string;
  start: string;
  end: string;
  watts: number;
  kind: 'once' | 'weekly';
  date: string | null;
  weekdays: number[] | null;
};

export const WEEKDAY_LABELS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun'] as const;

export type LearnedSample = {
  hour?: number;
  weekend?: boolean;
  watts?: number;
};

export type LearnedHourRow = {
  hour: number;
  weekday: string | number;
  weekend: string | number;
};

export type AccuracySample = {
  target?: number;
  lead_time_h?: number;
  predicted_soc?: number;
  actual_soc?: number | null;
  made_at?: number;
  error?: number;
};

/** Per-lead-time bucket from `/forecast/accuracy` (`_bucket_accuracy`). */
export type AccuracyBucket = {
  n?: number;
  mae?: number;
  bias_pp?: number;
};

export type AccuracySummary = Record<string, AccuracyBucket>;

export type AccuracyDisplayRow = AccuracySample & { groupStart: boolean };

export const ACC_BUCKETS = ['≤6h', '≤24h', '≤72h', '>72h'] as const;
