/** Canvas chart renderers — keep visual output identical. */

import { fmt } from '../format';

export const SERIES_COLORS = {
  battery: '#fbbf24',
  output: '#4ade80',
  input: '#38bdf8',
} as const;

const SERIES_COLORS_LIGHT = {
  battery: '#b45309',
  output: '#15803d',
  input: '#0369a1',
} as const;

export type SeriesVisible = {
  battery?: boolean;
  output?: boolean;
  input?: boolean;
  soc?: boolean;
  load?: boolean;
  solar?: boolean;
};

export type LiveChartPoint = {
  ts?: number | null;
  output_power_w?: number | null;
  input_power_w?: number | null;
  battery_percent?: number | null;
};

export type LiveChartInput = {
  history?: LiveChartPoint[] | null;
} | null | undefined;

export type EnergyChartPoint = {
  ts: number;
  output_wh?: number | null;
  input_wh?: number | null;
  system_soc?: number | null;
  avg_battery_percent?: number | null;
  battery_pct?: number | null;
};

export type EnergyChartSeries = {
  device_sn?: string;
  name?: string;
  history?: EnergyChartPoint[] | null;
};

export type EnergyChartStyle = 'bar' | 'line';

export type EnergyChartInput = {
  series?: EnergyChartSeries[] | null;
  history?: EnergyChartPoint[] | null;
  device_sn?: string;
  chart_style?: EnergyChartStyle;
} | null | undefined;

export type ForecastChartPoint = {
  ts?: number;
  solar_w?: number | null;
  load_w?: number | null;
  predicted_soc?: number | null;
};

export type ForecastChartInput = {
  forecast?: ForecastChartPoint[] | null;
  low_battery_threshold?: number | null;
} | null | undefined;

/**
 * One tooltip line: `[swatch] label <b>value</b> unit`. Every part is
 * optional; text is always inserted as text (never parsed as HTML).
 */
export type ChartTooltipRow = { color?: string; label?: string; value?: string; unit?: string };
export type ChartTooltipContent = { title: string; rows: ChartTooltipRow[] };

export type ChartTooltipTarget = {
  x: number;
  y: number;
  content: ChartTooltipContent;
} | null;

type Point2D = [number, number];

type ChartHoverGeometry = {
  xs: ((i: number) => number) | number[];
  padL: number;
  padR: number;
  w: number;
  h: number;
  baseY: number;
  padT: number;
  padB: number;
  indexForX?: (x: number) => number;
};

type HoverState = {
  data: unknown[];
  content: (index: number, evt: MouseEvent) => ChartTooltipContent;
  geom: ChartHoverGeometry;
  redraw: () => void;
};

let lastStatus: LiveChartInput = null;

const _seriesVisible: Record<string, SeriesVisible> = {
  live: { battery: true, output: true, input: true },
  energy: { battery: true, output: true, input: true },
  forecast: { soc: true, load: true, solar: true },
};

export function setSeriesVisible(chart: string, series: SeriesVisible) {
  _seriesVisible[chart] = { ..._seriesVisible[chart], ...series };
}

/** Fired on `document` when a legend shows or hides a series; mounted charts repaint. */
const SERIES_EVENT = 'chart-series-toggled';

export function toggleSeries(chart: string, series: keyof SeriesVisible): boolean {
  const cur: SeriesVisible = { ...(_seriesVisible[chart] || {}) };
  cur[series] = !cur[series];
  _seriesVisible[chart] = cur;
  document.dispatchEvent(new Event(SERIES_EVENT));
  return !!cur[series];
}

export function isSeriesVisible(chart: string, series: keyof SeriesVisible): boolean {
  const cur = _seriesVisible[chart];
  return cur?.[series] !== false;
}

/** Shared Svelte 5 `{@attach}` factory for canvas charts. */
export function attachCanvasChart<T>(
  draw: (data: T, canvas: HTMLCanvasElement) => void,
  data: T,
): (canvas: HTMLCanvasElement) => void {
  return (canvas: HTMLCanvasElement) => {
    const redraw = () => draw(data, canvas);
    redraw();
    // A canvas keeps its old pixels, so repaint when the box, the theme or
    // the web font changes.
    const size = new ResizeObserver(redraw);
    size.observe(canvas);
    const theme = new MutationObserver(redraw);
    theme.observe(document.documentElement, { attributes: true, attributeFilter: ['class'] });
    document.addEventListener(SERIES_EVENT, redraw);
    let alive = true;
    if (document.fonts.status !== 'loaded') void document.fonts.ready.then(() => alive && redraw());
    return () => {
      alive = false;
      size.disconnect();
      theme.disconnect();
      document.removeEventListener(SERIES_EVENT, redraw);
    };
  };
}

// energyCompareColor — deterministic palette for multi-device compare
const COMPARE_PALETTE = ['#38bdf8', '#a78bfa', '#f472b6', '#fb923c', '#4ade80', '#fbbf24'];
export function energyCompareColor(deviceSn: string): string {
  let h = 0;
  for (let i = 0; i < deviceSn.length; i++) h = (h * 31 + deviceSn.charCodeAt(i)) | 0;
  return COMPARE_PALETTE[Math.abs(h) % COMPARE_PALETTE.length];
}

// ============================================================
// CHART RENDERERS (canvas, no deps)
// ============================================================
export function setCanvasSize(canvas: HTMLCanvasElement): {
  ctx: CanvasRenderingContext2D | null;
  w: number;
  h: number;
} {
  const dpr = window.devicePixelRatio || 1;
  const rect = canvas.getBoundingClientRect();
  canvas.width = Math.max(1, Math.floor(rect.width * dpr));
  canvas.height = Math.max(1, Math.floor(rect.height * dpr));
  const ctx = canvas.getContext('2d');
  ctx?.setTransform(dpr, 0, 0, dpr, 0, 0);
  return { ctx, w: rect.width, h: rect.height };
}

function chartCss(name: string, fallback: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim() || fallback;
}

function chartFont(px: number): string {
  return `${px}px 'Inter Variable', Inter, -apple-system, sans-serif`;
}

function isDark(): boolean {
  return document.documentElement.classList.contains('dark');
}

/** Series colour for the current theme; the light set is darker so thin lines stay visible on white. */
export function seriesColor(name: keyof typeof SERIES_COLORS): string {
  return isDark() ? SERIES_COLORS[name] : SERIES_COLORS_LIGHT[name];
}

/** Smallest 1/2/2.5/4/5/6/8 × 10ⁿ ceiling that also divides into four round gridlines. */
function niceCeil(v: number): number {
  if (!(v > 0)) return 100;
  const mag = 10 ** Math.floor(Math.log10(v));
  for (const m of [1, 1.2, 1.6, 2, 2.4, 3, 4, 5, 6, 8, 10]) {
    if (v <= m * mag * 1.0001) return m * mag;
  }
  return 10 * mag;
}

/** "800", "1.5k" — keeps axis labels short once the scale passes 10,000. */
function axisNum(v: number): string {
  if (v >= 10000) return `${Number((v / 1000).toFixed(1))}k`;
  return v >= 1000 ? Math.round(v).toLocaleString('en-US') : `${Number(v.toFixed(1))}`;
}

/** How many x-axis gaps fit without labels touching. */
function xTickCount(innerW: number, labelPx: number): number {
  return Math.max(1, Math.min(6, Math.floor(innerW / labelPx)));
}

/** Draw an x label centred on `x`, pulled inside the canvas at either end. */
function xLabel(ctx: CanvasRenderingContext2D, text: string, x: number, y: number, w: number) {
  const half = ctx.measureText(text).width / 2;
  ctx.textAlign = 'center';
  ctx.fillText(text, Math.max(half + 2, Math.min(w - half - 2, x)), y);
  ctx.textAlign = 'start';
}

function chartMuted(): string {
  return chartCss('--muted-foreground', '#6b7280');
}

function chartBorder(): string {
  return chartCss('--border', '#232a33');
}

function chartGrid(): string {
  // Dark gridlines vanish on a light canvas; light ones vanish in dark mode.
  return document.documentElement.classList.contains('dark')
    ? 'rgba(35,42,51,.7)'
    : 'rgba(15,23,42,.08)';
}

function chartCrosshair(): string {
  return document.documentElement.classList.contains('dark')
    ? 'rgba(255,255,255,.22)'
    : 'rgba(15,23,42,.35)';
}

function drawAxes(
  ctx: CanvasRenderingContext2D,
  w: number,
  h: number,
  padL: number,
  padR: number,
  padT: number,
  padB: number,
) {
  ctx.strokeStyle = chartBorder();
  ctx.lineWidth = 1;
  ctx.beginPath();
  ctx.moveTo(padL, padT);
  ctx.lineTo(padL, h - padB);
  ctx.lineTo(w - padR, h - padB);
  ctx.stroke();
}

// Monotone cubic (Fritsch–Carlson) through `pts` ([x,y] or null).
// Smooth, no x-reversal, no overshoot past neighbouring samples.
// Nulls lift the pen. `resume` skips moveTo on the first run so a fill
// that already lineTo'd the first point stays one subpath.
function _monotoneTangents(pts: Point2D[]): number[] {
  const n = pts.length;
  const m = new Array<number>(n).fill(0);
  if (n < 2) return m;
  const d = new Array<number>(n - 1);
  for (let i = 0; i < n - 1; i++) {
    const dx = pts[i + 1][0] - pts[i][0];
    d[i] = dx === 0 ? 0 : (pts[i + 1][1] - pts[i][1]) / dx;
  }
  m[0] = d[0];
  m[n - 1] = d[n - 2];
  for (let i = 1; i < n - 1; i++) {
    m[i] = d[i - 1] * d[i] <= 0 ? 0 : (d[i - 1] + d[i]) / 2;
  }
  for (let i = 0; i < n - 1; i++) {
    if (d[i] === 0) {
      m[i] = 0;
      m[i + 1] = 0;
      continue;
    }
    const a = m[i] / d[i];
    const b = m[i + 1] / d[i];
    const s = a * a + b * b;
    if (s > 9) {
      const t = 3 / Math.sqrt(s);
      m[i] = t * a * d[i];
      m[i + 1] = t * b * d[i];
    }
  }
  return m;
}

function _strokeRun(ctx: CanvasRenderingContext2D, run: Point2D[], resume: boolean) {
  if (!run.length) return;
  if (!resume) ctx.moveTo(run[0][0], run[0][1]);
  if (run.length === 1) return;
  if (run.length === 2) {
    ctx.lineTo(run[1][0], run[1][1]);
    return;
  }
  const m = _monotoneTangents(run);
  for (let i = 0; i < run.length - 1; i++) {
    const p0 = run[i];
    const p1 = run[i + 1];
    const dx = p1[0] - p0[0];
    ctx.bezierCurveTo(
      p0[0] + dx / 3,
      p0[1] + (m[i] * dx) / 3,
      p1[0] - dx / 3,
      p1[1] - (m[i + 1] * dx) / 3,
      p1[0],
      p1[1],
    );
  }
}

function _smoothPath(
  ctx: CanvasRenderingContext2D,
  pts: (Point2D | null)[],
  opts?: { resume?: boolean },
) {
  const resumeFirst = !!(opts && opts.resume);
  let i = 0;
  let isFirstRun = true;
  while (i < pts.length) {
    if (!pts[i]) {
      i++;
      continue;
    }
    let j = i + 1;
    while (j < pts.length && pts[j]) j++;
    const run = pts.slice(i, j) as Point2D[];
    _strokeRun(ctx, run, resumeFirst && isFirstRun);
    isFirstRun = false;
    i = j;
  }
}

// Stroke a smooth line through a series of values. `xs(i)`/`ys(v)` map
// data-space to canvas-space; null/NaN values lift the pen.
function drawSmoothLine(
  ctx: CanvasRenderingContext2D,
  points: (number | null | undefined)[],
  xs: (i: number) => number,
  ys: (v: number) => number,
  color: string,
  lineWidth = 2.5,
) {
  const pts: (Point2D | null)[] = points.map((v, i) =>
    v == null || Number.isNaN(v) ? null : [xs(i), ys(v)],
  );
  ctx.strokeStyle = color;
  ctx.lineWidth = lineWidth;
  ctx.lineJoin = 'round';
  ctx.lineCap = 'round';
  ctx.beginPath();
  _smoothPath(ctx, pts);
  ctx.stroke();
}

// Same shape as drawSmoothLine, but fills the area below the curve down to
// `baseY` with a vertical gradient (color at top, transparent at bottom).
function drawAreaFill(
  ctx: CanvasRenderingContext2D,
  points: (number | null | undefined)[],
  xs: (i: number) => number,
  ys: (v: number) => number,
  baseY: number,
  color: string,
  alphaTop = 0.25,
) {
  const pts: (Point2D | null)[] = points.map((v, i) =>
    v == null || Number.isNaN(v) ? null : [xs(i), ys(v)],
  );
  // Walk segments — we may have null gaps; fill each contiguous run
  // separately so a gap doesn't yield a polygon spanning the whole gap.
  let runStart = -1;
  for (let i = 0; i <= pts.length; i++) {
    const here = pts[i];
    if (here && runStart < 0) runStart = i;
    if ((!here || i === pts.length) && runStart >= 0) {
      const run = pts.slice(runStart, i) as Point2D[];
      if (run.length >= 1) {
        const minY = Math.min(...run.map((p) => p[1]));
        const grad = ctx.createLinearGradient(0, minY, 0, baseY);
        grad.addColorStop(0, _withAlpha(color, alphaTop));
        grad.addColorStop(1, _withAlpha(color, 0));
        ctx.fillStyle = grad;
        ctx.beginPath();
        ctx.moveTo(run[0][0], baseY);
        ctx.lineTo(run[0][0], run[0][1]);
        _smoothPath(ctx, run, { resume: true });
        ctx.lineTo(run[run.length - 1][0], baseY);
        ctx.closePath();
        ctx.fill();
      }
      runStart = -1;
    }
  }
}

function _withAlpha(color: string, a: number): string {
  // accept "#RRGGBB" or "#RGB"
  if (color[0] === '#') {
    let hex = color.slice(1);
    if (hex.length === 3) hex = hex.split('').map((c) => c + c).join('');
    const r = parseInt(hex.slice(0, 2), 16);
    const g = parseInt(hex.slice(2, 4), 16);
    const b = parseInt(hex.slice(4, 6), 16);
    return `rgba(${r},${g},${b},${a})`;
  }
  return color; // best-effort passthrough
}

// Hover tooltip — created on demand, shared by all charts. Returns a setter
// (call with {x, y, html} to position+show, or null to hide).
let _tooltipEl: HTMLDivElement | null = null;
function _ensureTooltip(): HTMLDivElement {
  if (_tooltipEl) return _tooltipEl;
  const t = document.createElement('div');
  t.className = 'chart-tooltip';
  t.hidden = true;
  document.body.appendChild(t);
  _tooltipEl = t;
  return t;
}
/** Builds `.cht-ts` + `.cht-row` nodes (same markup the old HTML strings produced). */
function tooltipNodes({ title, rows }: ChartTooltipContent): HTMLElement[] {
  const ts = document.createElement('div');
  ts.className = 'cht-ts';
  ts.textContent = title;
  return [
    ts,
    ...rows.map(({ color, label, value, unit }) => {
      const row = document.createElement('div');
      row.className = 'cht-row';
      if (color) {
        const swatch = document.createElement('i');
        swatch.style.background = color;
        row.append(swatch);
      }
      const lead = (color ? ' ' : '') + (label ? label + (value !== undefined ? ' ' : '') : '');
      if (lead) row.append(lead);
      if (value !== undefined) {
        const b = document.createElement('b');
        b.textContent = value;
        row.append(b);
      }
      if (unit) row.append(' ' + unit);
      return row;
    }),
  ];
}

export function chartTooltip(target: ChartTooltipTarget) {
  const el = _ensureTooltip();
  if (!target) {
    el.hidden = true;
    return;
  }
  el.hidden = false;
  el.replaceChildren(...tooltipNodes(target.content));
  // Position relative to viewport, but offset above the cursor.
  const left = Math.min(window.innerWidth - el.offsetWidth - 8, target.x + 12);
  const top = Math.max(8, target.y - el.offsetHeight - 12);
  el.style.left = left + 'px';
  el.style.top = top + 'px';
}

export function drawLiveChart(s: LiveChartInput, canvas: HTMLCanvasElement) {
  lastStatus = s;
  const { ctx, w, h } = setCanvasSize(canvas);
  if (!ctx) return;
  ctx.clearRect(0, 0, w, h);
  const padL = 46;
  const padR = 44;
  const padT = 24;
  const padB = 28;

  const hist = (s?.history || [])
    .slice()
    .filter((p): p is LiveChartPoint & { ts: number } => Boolean(p && p.ts != null))
    .sort((a, b) => (a.ts || 0) - (b.ts || 0));
  if (!hist.length) {
    ctx.fillStyle = chartMuted();
    ctx.font = chartFont(12);
    ctx.fillText('Waiting for data…', padL + 8, padT + 16);
    return;
  }
  const clampW = (v: number | null | undefined) =>
    v == null || Number.isNaN(Number(v)) ? 0 : Math.max(0, Number(v));
  const clampPct = (v: number | null | undefined) => {
    if (v == null || Number.isNaN(Number(v))) return null;
    return Math.max(0, Math.min(100, Number(v)));
  };
  const out = hist.map((p) => clampW(p.output_power_w));
  const inp = hist.map((p) => clampW(p.input_power_w));
  const bat = hist.map((p) => clampPct(p.battery_percent));
  const maxW = niceCeil(Math.max(50, ...out, ...inp));

  const t0 = hist[0].ts || 0;
  const t1 = hist[hist.length - 1].ts || t0;
  const span = Math.max(1e-6, t1 - t0);
  const xs = (i: number) => padL + (((hist[i]?.ts || t0) - t0) / span) * (w - padL - padR);
  const yWatts = (v: number) => h - padB - (v / Math.max(1e-6, maxW)) * (h - padT - padB);
  const yPct = (v: number) => h - padB - (v / 100) * (h - padT - padB);
  const baseY = h - padB;
  const indexForX = (x: number) => {
    const t = (x - padL) / Math.max(1e-6, w - padL - padR);
    const ts = t0 + t * (t1 - t0);
    let best = 0;
    let bestD = Infinity;
    for (let i = 0; i < hist.length; i++) {
      const d = Math.abs((hist[i].ts || 0) - ts);
      if (d < bestD) {
        bestD = d;
        best = i;
      }
    }
    return best;
  };

  // Subtle horizontal gridlines (4)
  ctx.strokeStyle = chartGrid();
  ctx.lineWidth = 1;
  for (let i = 0; i < 4; i++) {
    const y = padT + ((h - padT - padB) * i) / 4;
    ctx.beginPath();
    ctx.moveTo(padL, y);
    ctx.lineTo(w - padR, y);
    ctx.stroke();
  }
  drawAxes(ctx, w, h, padL, padR, padT, padB);

  // Left Y-axis labels (Watts)
  ctx.fillStyle = chartMuted();
  ctx.font = chartFont(11);
  ctx.textAlign = 'right';
  for (let i = 0; i <= 4; i++) {
    const v = (maxW * (4 - i)) / 4;
    const y = padT + ((h - padT - padB) * i) / 4;
    ctx.fillText(axisNum(v), padL - 6, y + 3);
  }
  ctx.fillText('W', padL - 6, 10);
  // Right Y-axis labels (Battery %)
  ctx.textAlign = 'left';
  ctx.fillStyle = seriesColor('battery');
  for (const v of [0, 50, 100]) {
    ctx.fillText(`${v}%`, w - padR + 4, yPct(v) + 3);
  }
  ctx.textAlign = 'start';

  // X-axis time ticks — first sample timestamp ... last (clamped to "now").
  if (hist.length >= 2) {
    const fmtMs = (ms: number) =>
      new Date(ms * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    ctx.fillStyle = chartMuted();
    const ticks = xTickCount(w - padL - padR, 76);
    for (let i = 0; i <= ticks; i++) {
      const ts = t0 + span * (i / ticks);
      const x = padL + ((ts - t0) / span) * (w - padL - padR);
      xLabel(ctx, fmtMs(ts), x, h - 8, w);
    }
  }

  if (_seriesVisible.live.input) {
    drawAreaFill(ctx, inp, xs, yWatts, baseY, seriesColor('input'), 0.22);
    drawSmoothLine(ctx, inp, xs, yWatts, seriesColor('input'), 2.5);
  }
  if (_seriesVisible.live.output) {
    drawAreaFill(ctx, out, xs, yWatts, baseY, seriesColor('output'), 0.25);
    drawSmoothLine(ctx, out, xs, yWatts, seriesColor('output'), 2.5);
  }
  // Battery on its own right axis, dashed to make the different scale obvious.
  if (_seriesVisible.live.battery) {
    ctx.save();
    ctx.setLineDash([4, 4]);
    drawSmoothLine(ctx, bat, xs, yPct, seriesColor('battery'), 2);
    ctx.restore();
  }

  // Hover state stored per canvas element
  _attachChartHover(
    canvas,
    hist,
    (i) => {
      const p = hist[i];
      const ts = p.ts ? new Date(p.ts * 1000).toLocaleTimeString() : '';
      return {
        title: ts,
        rows: [
          { color: seriesColor('output'), label: 'Output', value: fmt(p.output_power_w), unit: 'W' },
          { color: seriesColor('input'), label: 'Input', value: fmt(p.input_power_w), unit: 'W' },
          { color: seriesColor('battery'), label: 'Battery', value: fmt(p.battery_percent), unit: '%' },
        ],
      };
    },
    () => ({ xs, padL, padR, w, h, baseY: h - padB, padT, padB, indexForX }),
    () => drawLiveChart(lastStatus, canvas),
  );
}

// Generic chart-hover binder. Stores the per-render data + geometry +
// tooltip-builder in a WeakMap keyed by canvas so the (one-time) listener always
// reads the freshest closures, not stale ones from when it was bound.
const hoverStates = new WeakMap<HTMLCanvasElement, HoverState>();

function _attachChartHover(
  canvas: HTMLCanvasElement,
  hist: unknown[],
  contentFn: (index: number, evt: MouseEvent) => ChartTooltipContent,
  geomFn: () => ChartHoverGeometry,
  redrawFn?: () => void,
) {
  const prev = hoverStates.get(canvas);
  const redraw = redrawFn || prev?.redraw || (() => drawLiveChart(lastStatus, canvas));
  hoverStates.set(canvas, { data: hist, content: contentFn, geom: geomFn(), redraw });
  if (prev) return;
  canvas.style.cursor = 'crosshair';
  const onMove = (e: MouseEvent) => {
    const state = hoverStates.get(canvas);
    if (!state || !state.data.length) return;
    const { data, geom, content } = state;
    const rect = canvas.getBoundingClientRect();
    const x = e.clientX - rect.left;
    const t = (x - geom.padL) / (geom.w - geom.padL - geom.padR);
    const idx = geom.indexForX
      ? geom.indexForX(x)
      : Math.max(0, Math.min(data.length - 1, Math.round(t * (data.length - 1))));
    // Redraw the chart, then overlay the crosshair.
    state.redraw();
    const ctx = canvas.getContext('2d');
    if (ctx) {
      const xPos = typeof geom.xs === 'function' ? geom.xs(idx) : geom.xs[idx];
      ctx.strokeStyle = chartCrosshair();
      ctx.lineWidth = 1;
      ctx.beginPath();
      ctx.moveTo(xPos, geom.padT);
      ctx.lineTo(xPos, geom.baseY);
      ctx.stroke();
    }
    chartTooltip({ x: e.clientX, y: e.clientY, content: content(idx, e) });
  };
  const onLeave = () => {
    chartTooltip(null);
    hoverStates.get(canvas)?.redraw();
  };
  canvas.addEventListener('mousemove', onMove);
  canvas.addEventListener('mouseleave', onLeave);
}

export function energyChartSeries(j: EnergyChartInput): EnergyChartSeries[] {
  if (Array.isArray(j?.series) && j.series.length) return j.series;
  if (Array.isArray(j?.history)) {
    return [{ device_sn: j.device_sn, name: '', history: j.history }];
  }
  return [];
}

let energyCache: EnergyChartInput = null;

/** 'bar' | 'line' — single-device default is bars; user can switch to lines. */
let _energyChartStyle: EnergyChartStyle = 'bar';

export function setEnergyChartStyle(style: string | undefined) {
  _energyChartStyle = style === 'line' ? 'line' : 'bar';
}

export function getEnergyChartStyle(): EnergyChartStyle {
  return _energyChartStyle;
}

function _energyFmtTs(ts: number, span: number): string {
  const d = new Date(ts * 1000);
  if (span > 24 * 3600) return d.toLocaleDateString([], { month: 'short', day: 'numeric' });
  return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

export function drawEnergyChart(j: EnergyChartInput, canvas: HTMLCanvasElement) {
  energyCache = j;
  const { ctx, w, h } = setCanvasSize(canvas);
  if (!ctx) return;
  ctx.clearRect(0, 0, w, h);
  const padL = 46;
  const padR = 44;
  const padT = 24;
  const padB = 28;
  drawAxes(ctx, w, h, padL, padR, padT, padB);

  const series = energyChartSeries(j);
  const compare = series.length > 1;
  const style: EnergyChartStyle =
    j?.chart_style === 'line' || j?.chart_style === 'bar' ? j.chart_style : _energyChartStyle;
  const anyHist = series.some((s) => (s.history || []).length);
  if (!anyHist) {
    ctx.fillStyle = chartMuted();
    ctx.font = chartFont(12);
    ctx.fillText('No energy data yet — keep the monitor running.', padL + 8, padT + 16);
    return;
  }

  const tsSet = new Set<number>();
  let maxWh = 1;
  for (const s of series) {
    for (const p of s.history || []) {
      if (p.ts != null) tsSet.add(p.ts);
      if ((p.output_wh || 0) > maxWh) maxWh = p.output_wh || 0;
      if ((p.input_wh || 0) > maxWh) maxWh = p.input_wh || 0;
    }
  }
  maxWh = niceCeil(maxWh);
  const tsAxis = compare
    ? [...tsSet].sort((a, b) => a - b)
    : (series[0].history || []).map((p) => p.ts);
  if (!tsAxis.length) {
    ctx.fillStyle = chartMuted();
    ctx.font = chartFont(12);
    ctx.fillText('No energy data yet — keep the monitor running.', padL + 8, padT + 16);
    return;
  }

  // Grid + y-axis labels (Wh per bucket)
  ctx.strokeStyle = chartGrid();
  ctx.lineWidth = 1;
  ctx.fillStyle = chartMuted();
  ctx.font = chartFont(11);
  ctx.textAlign = 'right';
  for (let i = 0; i <= 4; i++) {
    const y = padT + ((h - padT - padB) * i) / 4;
    ctx.beginPath();
    ctx.moveTo(padL, y);
    ctx.lineTo(w - padR, y);
    ctx.stroke();
    const v = (maxWh * (4 - i)) / 4;
    ctx.fillText(axisNum(v), padL - 6, y + 3);
  }
  ctx.fillText('Wh', padL - 6, 10);
  // Right axis: battery %
  ctx.textAlign = 'left';
  ctx.fillStyle = compare ? chartMuted() : seriesColor('battery');
  for (const v of [0, 50, 100]) {
    ctx.fillText(`${v}%`, w - padR + 4, h - padB - (v / 100) * (h - padT - padB) + 3);
  }
  ctx.textAlign = 'start';

  const first = tsAxis[0];
  const last = tsAxis[tsAxis.length - 1];
  const span = Math.max(1, last - first);
  if (tsAxis.length >= 2) {
    const ticks = Math.min(tsAxis.length - 1, xTickCount(w - padL - padR, 76));
    const slotW = (w - padL - padR) / tsAxis.length;
    ctx.fillStyle = chartMuted();
    for (let i = 0; i <= ticks; i++) {
      const idx = Math.round((tsAxis.length - 1) * (i / ticks));
      xLabel(ctx, _energyFmtTs(tsAxis[idx], span), padL + slotW * (idx + 0.5), h - 8, w);
    }
  }

  const n = tsAxis.length;
  const totalW = w - padL - padR;
  const slot = totalW / Math.max(1, n);
  const xs = (i: number) => padL + slot * (i + 0.5);
  const yWh = (v: number) => h - padB - (v / maxWh) * (h - padT - padB);
  const yPct = (v: number) => h - padB - (v / 100) * (h - padT - padB);
  const yBase = h - padB;
  const indexForX = (x: number) =>
    Math.max(0, Math.min(n - 1, Math.round((x - padL) / Math.max(1e-6, slot) - 0.5)));

  const seriesByTs = series.map((s) => ({
    sn: s.device_sn || '',
    name: s.name || s.device_sn || '',
    color: compare ? energyCompareColor(s.device_sn || '') : null,
    byTs: new Map((s.history || []).map((p) => [p.ts, p])),
  }));

  if (style === 'bar' && !compare) {
    const hist = series[0].history || [];
    const out = hist.map((p) => p.output_wh || 0);
    const inp = hist.map((p) => p.input_wh || 0);
    const bat = hist.map((p) => p.system_soc ?? p.avg_battery_percent ?? p.battery_pct);
    const barW = Math.max(1, Math.min(slot * 0.4, 16));
    for (let i = 0; i < n; i++) {
      const xCenter = xs(i);
      if (_seriesVisible.energy.output) {
        const yOut = yBase - (out[i] / maxWh) * (h - padT - padB);
        ctx.fillStyle = seriesColor('output');
        ctx.fillRect(xCenter - barW - 1, yOut, barW, yBase - yOut);
      }
      if (_seriesVisible.energy.input) {
        const yIn = yBase - (inp[i] / maxWh) * (h - padT - padB);
        ctx.fillStyle = seriesColor('input');
        ctx.fillRect(xCenter + 1, yIn, barW, yBase - yIn);
      }
    }
    if (_seriesVisible.energy.battery && bat.some((v) => v != null)) {
      ctx.setLineDash([]);
      drawSmoothLine(ctx, bat, xs, yPct, seriesColor('battery'), 2);
    }
  } else if (style === 'bar' && compare) {
    // Grouped bars per timestamp: one pair (out/in) per device when visible.
    const active = seriesByTs;
    const groupN = Math.max(1, active.length);
    const groupW = Math.min(slot * 0.85, 28 * groupN);
    const barW = Math.max(1, (groupW / groupN) * 0.4);
    for (let i = 0; i < n; i++) {
      const ts = tsAxis[i];
      const xCenter = xs(i);
      const groupLeft = xCenter - groupW / 2;
      active.forEach((s, si) => {
        const p = s.byTs.get(ts);
        if (!p) return;
        const cx = groupLeft + (si + 0.5) * (groupW / groupN);
        const deviceColor = s.color || seriesColor('output');
        if (_seriesVisible.energy.output) {
          const out = p.output_wh || 0;
          const yOut = yWh(out);
          ctx.fillStyle = deviceColor;
          ctx.fillRect(cx - barW - 0.5, yOut, barW, yBase - yOut);
        }
        if (_seriesVisible.energy.input) {
          const inp = p.input_wh || 0;
          const yIn = yWh(inp);
          ctx.globalAlpha = 0.55;
          ctx.fillStyle = deviceColor;
          ctx.fillRect(cx + 0.5, yIn, barW, yBase - yIn);
          ctx.globalAlpha = 1;
        }
      });
    }
    for (const s of seriesByTs) {
      const bat = tsAxis.map((ts) => {
        const p = s.byTs.get(ts);
        if (!p) return null;
        const v = p.system_soc ?? p.avg_battery_percent ?? p.battery_pct;
        return v == null ? null : v;
      });
      if (_seriesVisible.energy.battery && bat.some((v) => v != null)) {
        ctx.setLineDash([]);
        drawSmoothLine(ctx, bat, xs, yPct, s.color || seriesColor('battery'), 1.4);
      }
    }
  } else {
    // Line mode (single or compare)
    for (const s of seriesByTs) {
      const color = s.color || seriesColor('output');
      const out = tsAxis.map((ts) => {
        const p = s.byTs.get(ts);
        return p ? p.output_wh || 0 : null;
      });
      const inp = tsAxis.map((ts) => {
        const p = s.byTs.get(ts);
        return p ? p.input_wh || 0 : null;
      });
      const bat = tsAxis.map((ts) => {
        const p = s.byTs.get(ts);
        if (!p) return null;
        const v = p.system_soc ?? p.avg_battery_percent ?? p.battery_pct;
        return v == null ? null : v;
      });
      if (!compare) {
        if (_seriesVisible.energy.output) {
          ctx.setLineDash([]);
          drawSmoothLine(ctx, out, xs, yWh, seriesColor('output'), 2.5);
        }
        if (_seriesVisible.energy.input) {
          ctx.setLineDash([]);
          drawSmoothLine(ctx, inp, xs, yWh, seriesColor('input'), 2.5);
        }
        if (_seriesVisible.energy.battery && bat.some((v) => v != null)) {
          ctx.setLineDash([]);
          drawSmoothLine(ctx, bat, xs, yPct, seriesColor('battery'), 2);
        }
      } else {
        if (_seriesVisible.energy.output) {
          ctx.setLineDash([]);
          drawSmoothLine(ctx, out, xs, yWh, color, 2.5);
        }
        if (_seriesVisible.energy.input) {
          ctx.setLineDash([6, 4]);
          drawSmoothLine(ctx, inp, xs, yWh, color, 2.5);
          ctx.setLineDash([]);
        }
        if (_seriesVisible.energy.battery && bat.some((v) => v != null)) {
          ctx.setLineDash([]);
          drawSmoothLine(ctx, bat, xs, yPct, color, 1.4);
        }
      }
    }
  }

  // Hover: one vertical guide + tooltip for the bucket under the cursor.
  const hoverPts = tsAxis.map((ts) => ({ ts }));
  _attachChartHover(
    canvas,
    hoverPts,
    (i) => {
      const ts = tsAxis[i];
      const rows: ChartTooltipRow[] = [];
      for (const s of seriesByTs) {
        const p = s.byTs.get(ts);
        if (!p) continue;
        const color = s.color || seriesColor('output');
        const label = compare ? s.name || s.sn : null;
        if (label) {
          rows.push({ color, value: String(label) });
        }
        if (_seriesVisible.energy.output) {
          rows.push({ color: compare ? color : seriesColor('output'), label: 'Consumed', value: fmt(p.output_wh), unit: 'Wh' });
        }
        if (_seriesVisible.energy.input) {
          rows.push({ color: compare ? color : seriesColor('input'), label: 'Charged', value: fmt(p.input_wh), unit: 'Wh' });
        }
        const soc = p.system_soc ?? p.avg_battery_percent ?? p.battery_pct;
        if (_seriesVisible.energy.battery && soc != null) {
          rows.push({ color: compare ? color : seriesColor('battery'), label: 'Battery', value: fmt(soc), unit: '%' });
        }
      }
      return {
        title: _energyFmtTs(ts, span),
        rows: rows.length ? rows : [{ label: 'No data' }],
      };
    },
    () => ({ xs, padL, padR, w, h, baseY: yBase, padT, padB, indexForX }),
    () => drawEnergyChart(energyCache, canvas),
  );
}

let forecastCache: ForecastChartInput = null;

export function drawForecastChart(j: ForecastChartInput, canvas: HTMLCanvasElement) {
  forecastCache = j;
  const { ctx, w, h } = setCanvasSize(canvas);
  if (!ctx) return;
  ctx.clearRect(0, 0, w, h);
  const padL = 46;
  const padR = 46;
  const padT = 24;
  const padB = 28;
  drawAxes(ctx, w, h, padL, padR, padT, padB);

  const fc = j?.forecast || [];
  if (!fc.length) {
    ctx.fillStyle = chartMuted();
    ctx.font = chartFont(12);
    ctx.fillText(
      'No forecast yet — keep the monitor running and check back.',
      padL + 8,
      padT + 16,
    );
    return;
  }

  const totalW = w - padL - padR;
  const innerH = h - padT - padB;
  const n = fc.length;
  const xAt = (i: number) => (n > 1 ? padL + (i / (n - 1)) * totalW : padL);
  const ts0 = fc[0].ts ?? 0;
  const ts1 = fc[fc.length - 1].ts ?? ts0;

  // Threshold band — shade where predicted SOC dips below user's low-batt %.
  const threshold = j?.low_battery_threshold || 20;
  const yThreshold = padT + innerH * (1 - threshold / 100);
  ctx.fillStyle = 'rgba(248, 113, 113, 0.08)';
  ctx.fillRect(padL, yThreshold, totalW, h - padB - yThreshold);
  ctx.strokeStyle = 'rgba(248, 113, 113, 0.4)';
  ctx.setLineDash([4, 4]);
  ctx.beginPath();
  ctx.moveTo(padL, yThreshold);
  ctx.lineTo(w - padR, yThreshold);
  ctx.stroke();
  ctx.setLineDash([]);

  const vis = _seriesVisible.forecast;
  // Right-axis grid: power scale based on whichever power series are
  // currently visible. If both are hidden, fall back to 1 so the SOC-only
  // view still draws cleanly.
  const powerSamples = [1];
  if (vis.solar) powerSamples.push(...fc.map((p) => p.solar_w || 0));
  if (vis.load) powerSamples.push(...fc.map((p) => p.load_w || 0));
  const maxPower = Math.max(...powerSamples);
  const niceMax = niceCeil(Math.max(100, maxPower));

  // Left-axis: SOC % grid + labels
  ctx.strokeStyle = chartGrid();
  ctx.lineWidth = 1;
  ctx.fillStyle = chartMuted();
  ctx.font = chartFont(11);
  ctx.textAlign = 'right';
  for (let i = 0; i <= 4; i++) {
    const y = padT + (innerH * i) / 4;
    ctx.beginPath();
    ctx.moveTo(padL, y);
    ctx.lineTo(w - padR, y);
    ctx.stroke();
    ctx.fillText(`${100 - i * 25}%`, padL - 6, y + 3);
    ctx.textAlign = 'left';
    ctx.fillText(axisNum((niceMax * (4 - i)) / 4), w - padR + 6, y + 3);
    ctx.textAlign = 'right';
  }
  ctx.textAlign = 'left';
  ctx.fillText('W', w - padR + 6, 10);
  ctx.textAlign = 'start';

  // X-axis labels
  const fmtTs = (ts: number) => {
    const d = new Date(ts * 1000);
    const span = ts1 - ts0;
    if (span > 24 * 3600)
      return d.toLocaleDateString([], { month: 'short', day: 'numeric' });
    return d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  };
  ctx.fillStyle = chartMuted();
  const ticks = Math.min(n - 1, xTickCount(totalW, 76));
  for (let i = 0; i <= ticks; i++) {
    const idx = ticks ? Math.round((n - 1) * (i / ticks)) : 0;
    xLabel(ctx, fmtTs(fc[idx].ts ?? 0), xAt(idx), h - 8, w);
  }

  if (vis.solar) {
    ctx.strokeStyle = seriesColor('input');
    ctx.lineWidth = 1.5;
    ctx.beginPath();
    fc.forEach((p, i) => {
      const x = xAt(i);
      const y = padT + innerH * (1 - (p.solar_w || 0) / niceMax);
      if (i === 0) ctx.moveTo(x, y);
      else ctx.lineTo(x, y);
    });
    ctx.stroke();
  }

  if (vis.load) {
    // Load is dashed so it visually reads as "demand" not "production".
    ctx.strokeStyle = seriesColor('output');
    ctx.lineWidth = 1.5;
    ctx.setLineDash([3, 3]);
    ctx.beginPath();
    fc.forEach((p, i) => {
      const x = xAt(i);
      const y = padT + innerH * (1 - (p.load_w || 0) / niceMax);
      if (i === 0) ctx.moveTo(x, y);
      else ctx.lineTo(x, y);
    });
    ctx.stroke();
    ctx.setLineDash([]);
  }

  if (vis.soc) {
    ctx.strokeStyle = seriesColor('battery');
    ctx.lineWidth = 2.5;
    ctx.beginPath();
    fc.forEach((p, i) => {
      const x = xAt(i);
      const y = padT + innerH * (1 - (p.predicted_soc || 0) / 100);
      if (i === 0) ctx.moveTo(x, y);
      else ctx.lineTo(x, y);
    });
    ctx.stroke();
  }

  _attachChartHover(
    canvas,
    fc,
    (i) => {
      const p = fc[i];
      const ts = p.ts
        ? new Date(p.ts * 1000).toLocaleString([], {
            weekday: 'short',
            hour: '2-digit',
            minute: '2-digit',
          })
        : '';
      const rows: ChartTooltipRow[] = [];
      if (vis.solar) rows.push({ color: seriesColor('input'), label: 'Solar', value: fmt(p.solar_w), unit: 'W' });
      if (vis.load) rows.push({ color: seriesColor('output'), label: 'Load', value: fmt(p.load_w), unit: 'W' });
      if (vis.soc) rows.push({ color: seriesColor('battery'), label: 'SOC', value: fmt(p.predicted_soc), unit: '%' });
      return { title: ts, rows };
    },
    () => ({
      xs: xAt,
      padL,
      padR,
      w,
      h,
      baseY: h - padB,
      padT,
      padB,
    }),
    () => forecastCache && drawForecastChart(forecastCache, canvas),
  );
}
