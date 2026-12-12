<script lang="ts">
  // Report generator (energy, Tesla charging, automations) and the Tesla
  // charge log the Tesla section is built from.
  import { scrollFade } from '$lib/actions/scrollFade';
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import { fmtKwh } from '$lib/format';
  import { fmtMoney, savingsLines, type Savings } from '$lib/formatMoney';
  import { fleetChoices, deviceName } from '../automation/fleet';

  type Split = {
    charged_kwh: number;
    from_solar_kwh: number;
    from_wall_kwh: number;
    source_output_kwh: number;
    wall_cost: number;
    currency: string;
    avg_rate_per_kwh?: number;
  };
  type Entry = {
    id: string;
    start_ts: number;
    end_ts: number;
    charged_kwh: number;
    source_sn: string;
    note?: string;
    split?: Split;
    prorated?: boolean;
    pending?: boolean;
    car_reported_kwh?: number;
    from_session?: boolean;
    detected?: { device_sn: string; name?: string; kwh: number; minutes: number }[];
  };
  type EnergyRow = {
    device_sn: string;
    name: string;
    input_wh: number;
    output_wh: number;
    solar_wh: number;
    ac_input_wh: number;
    transfer_in_wh: number;
    savings?: Savings;
  };
  type Report = {
    from_label: string;
    to_label: string;
    currency: string;
    energy?: { devices: EnergyRow[]; fleet: Record<string, number>; note: string };
    tesla?: { totals: Split; entries: Entry[]; note: string };
    automations?: { decisions: number; failed_steps: number; by_rule: { name: string; count: number; last: number }[] };
  };
  type Preset = { name: string; period: string; devices: string[]; sections: string[] };

  const devices = $derived(fleetChoices());

  // ---- report form
  function monthKey(d: Date) {
    return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`;
  }
  const monthOptions = (() => {
    const out: { key: string; label: string }[] = [];
    const d = new Date();
    d.setDate(1);
    for (let i = 0; i < 24; i++) {
      out.push({ key: monthKey(d), label: d.toLocaleDateString(undefined, { month: 'long', year: 'numeric' }) });
      d.setMonth(d.getMonth() - 1);
    }
    return out;
  })();
  const thisYear = new Date().getFullYear();

  let periodKind = $state<'month' | 'year' | 'custom'>('month');
  let month = $state(monthOptions[0].key);
  let year = $state(thisYear);
  let fromDate = $state('');
  let toDate = $state('');
  let pick = $state<string[]>([]);
  let sections = $state<string[]>(['energy', 'tesla', 'automations']);
  let report = $state.raw<Report | null>(null);
  let reportMsg = $state('');
  let busy = $state(false);
  let presets = $state<Preset[]>([]);

  function request(): Record<string, unknown> {
    const base: Record<string, unknown> = { devices: pick, sections };
    if (periodKind === 'month') return { ...base, month };
    if (periodKind === 'year') return { ...base, year: Number(year) };
    const from = fromDate ? new Date(fromDate + 'T00:00:00').getTime() / 1000 : 0;
    const to = toDate ? new Date(toDate + 'T00:00:00').getTime() / 1000 + 86400 : 0;
    return { ...base, from, to };
  }

  async function generate() {
    busy = true;
    reportMsg = 'Generating…';
    try {
      const r = await apiPost<Report & { building?: boolean }>('/reports/generate', request());
      if (r.building) {
        reportMsg = 'Energy history is still being prepared; try again in a minute.';
        return;
      }
      report = r;
      reportMsg = '';
    } catch (err) {
      reportMsg = err instanceof Error ? err.message : 'Report failed';
    } finally {
      busy = false;
    }
  }

  async function downloadCsv() {
    reportMsg = '';
    const res = await fetch('/api/reports/generate?format=csv', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(request()),
    });
    if (!res.ok) {
      reportMsg = `CSV failed (HTTP ${res.status})`;
      return;
    }
    if (res.status === 202) {
      reportMsg = 'Energy history is still being prepared; try again in a minute.';
      return;
    }
    const blob = await res.blob();
    const name = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '')?.[1] || 'report.csv';
    const a = document.createElement('a');
    a.href = URL.createObjectURL(blob);
    a.download = name;
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(a.href), 5000);
  }

  async function loadPresets() {
    try {
      presets = (await api<{ presets: Preset[] }>('/reports/presets')).presets || [];
    } catch {
      presets = [];
    }
  }
  async function savePreset() {
    const name = prompt('Preset name', periodKind === 'month' ? 'Monthly report' : 'Report');
    if (!name) return;
    const p: Preset = { name, period: periodKind === 'custom' ? 'month' : periodKind, devices: pick, sections };
    const next = [...presets.filter((x) => x.name !== name), p];
    await apiPost('/reports/presets', { presets: next });
    presets = next;
  }
  async function deletePreset(name: string) {
    const next = presets.filter((x) => x.name !== name);
    await apiPost('/reports/presets', { presets: next });
    presets = next;
  }
  function runPreset(p: Preset) {
    periodKind = p.period === 'year' ? 'year' : 'month';
    pick = [...p.devices];
    sections = [...p.sections];
    generate();
  }

  function toggle(list: string[], v: string) {
    return list.includes(v) ? list.filter((x) => x !== v) : [...list, v];
  }

  // ---- Tesla charge log
  let entries = $state.raw<Entry[]>([]);
  let detectMinW = $state(1000);
  let eStart = $state('');
  function dayAfter(date: string) {
    const d = new Date(date + 'T00:00:00');
    d.setDate(d.getDate() + 1);
    return d.getTime() / 1000;
  }
  let eEnd = $state('');
  let eKwh = $state<number | null>(null);
  let eNote = $state('');
  let eMsg = $state('');

  const preparing = 'Energy history is still being prepared.';
  let entriesRetry: ReturnType<typeof setTimeout> | undefined;
  let closed = false;
  async function loadEntries() {
    try {
      const r = await api<{ entries?: Entry[]; detect_min_w?: number; building?: boolean }>('/tesla/charge_entries');
      if (closed) return;
      if (r.building) {
        eMsg = preparing;
        clearTimeout(entriesRetry);
        entriesRetry = setTimeout(loadEntries, 3000);
        return;
      }
      if (eMsg === preparing) eMsg = '';
      entries = r.entries || [];
      if (r.detect_min_w) detectMinW = r.detect_min_w;
    } catch (err) {
      eMsg = err instanceof Error ? err.message : 'Could not load entries';
    }
  }

  async function addEntry(e: SubmitEvent) {
    e.preventDefault();
    if (!eStart || !eEnd || !eKwh) {
      eMsg = 'From, to and kWh are required.';
      return;
    }
    eMsg = 'Saving…';
    try {
      await apiPost('/tesla/charge_entries', {
        // Whole local days: from the start of the first to the end of the last.
        start_ts: new Date(eStart + 'T00:00:00').getTime() / 1000,
        end_ts: dayAfter(eEnd),
        charged_kwh: Number(eKwh),
        note: eNote.trim() || undefined,
      });
      eMsg = 'Saved.';
      eKwh = null;
      eNote = '';
      await loadEntries();
    } catch (err) {
      eMsg = err instanceof Error ? err.message : 'Save failed';
    }
  }

  let fill = $state<Record<string, number | null>>({});
  async function fillEntry(e: Entry) {
    const kwh = Number(fill[e.id] ?? e.car_reported_kwh);
    if (!(kwh > 0)) {
      eMsg = 'Enter the kWh the car charged.';
      return;
    }
    try {
      const { split: _split, prorated: _p, ...rest } = e;
      await apiPost('/tesla/charge_entries', { ...rest, charged_kwh: kwh });
      eMsg = 'Saved.';
      await loadEntries();
    } catch (err) {
      eMsg = err instanceof Error ? err.message : 'Save failed';
    }
  }

  async function saveDetect() {
    try {
      await apiPost('/tesla/charge_detect', { min_w: Number(detectMinW) });
      eMsg = 'Saved. Entries are recalculated.';
      await loadEntries();
    } catch (err) {
      eMsg = err instanceof Error ? err.message : 'Save failed';
    }
  }

  function batteryCell(e: Entry) {
    if (e.source_sn) return deviceName(e.source_sn);
    if (!e.detected?.length) return 'none found';
    return e.detected.map((d) => `${d.name || deviceName(d.device_sn)} ${d.kwh.toFixed(2)} kWh`).join(', ');
  }

  async function deleteEntry(id: string) {
    if (!confirm('Delete this charge entry?')) return;
    await api(`/tesla/charge_entries/${encodeURIComponent(id)}`, { method: 'DELETE' });
    await loadEntries();
  }

  /** Whole-day entries read as dates; session entries keep their times. */
  function fmtRange(e: Entry) {
    const whole = (ts: number) => { const d = new Date(ts * 1000); return d.getHours() === 0 && d.getMinutes() === 0; };
    if (whole(e.start_ts) && whole(e.end_ts)) {
      const opt: Intl.DateTimeFormatOptions = { month: 'short', day: 'numeric', year: 'numeric' };
      const a = new Date(e.start_ts * 1000).toLocaleDateString(undefined, opt);
      const b = new Date((e.end_ts - 1) * 1000).toLocaleDateString(undefined, opt);
      return a === b ? a : `${a} – ${b}`;
    }
    return `${fmtDate(e.start_ts)} – ${fmtDate(e.end_ts)}`;
  }
  const fmtDate = (ts: number) =>
    new Date(ts * 1000).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
  const k = (v?: number) => (v == null ? '—' : v.toFixed(2));

  onMount(() => {
    loadEntries();
    loadPresets();
    return () => {
      closed = true;
      clearTimeout(entriesRetry);
    };
  });
</script>

<section class="card device-card report-form no-print">
  <div class="card-header"><h2>Generate a report</h2></div>
  <div class="rp-grid">
    <label class="auto-field">
      <span class="auto-label">Period</span>
      <select bind:value={periodKind}>
        <option value="month">Month</option>
        <option value="year">Year</option>
        <option value="custom">Custom dates</option>
      </select>
    </label>
    {#if periodKind === 'month'}
      <label class="auto-field">
        <span class="auto-label">Month</span>
        <select bind:value={month}>
          {#each monthOptions as m (m.key)}<option value={m.key}>{m.label}</option>{/each}
        </select>
      </label>
    {:else if periodKind === 'year'}
      <label class="auto-field">
        <span class="auto-label">Year</span>
        <input type="number" min="2020" max={thisYear} bind:value={year} />
      </label>
    {:else}
      <label class="auto-field"><span class="auto-label">From</span><input type="date" bind:value={fromDate} /></label>
      <label class="auto-field"><span class="auto-label">To (inclusive)</span><input type="date" bind:value={toDate} /></label>
    {/if}
  </div>
  <fieldset class="auto-field rp-checks">
    <legend class="auto-label">Devices (none = all)</legend>
    {#each devices as d (d.sn)}
      <label><input type="checkbox" checked={pick.includes(d.sn)} onchange={() => (pick = toggle(pick, d.sn))} /> {d.name}</label>
    {/each}
  </fieldset>
  <fieldset class="auto-field rp-checks">
    <legend class="auto-label">Sections</legend>
    {#each [['energy', 'Energy'], ['tesla', 'Tesla charging'], ['automations', 'Automations']] as [key, label] (key)}
      <label><input type="checkbox" checked={sections.includes(key)} onchange={() => (sections = toggle(sections, key))} /> {label}</label>
    {/each}
  </fieldset>
  <div class="rp-buttons">
    <button class="btn btn-primary" type="button" disabled={busy || !sections.length} onclick={generate}>Generate</button>
    <button class="btn btn-ghost" type="button" disabled={!sections.length} onclick={downloadCsv}>Download CSV</button>
    <button class="btn btn-ghost" type="button" disabled={!report} onclick={() => window.print()}>Print / PDF</button>
    <button class="btn btn-ghost" type="button" onclick={savePreset}>Save as preset</button>
  </div>
  {#if presets.length}
    <div class="rp-presets">
      {#each presets as p (p.name)}
        <span class="rp-chip">
          <button class="btn btn-ghost btn-tiny" type="button" onclick={() => runPreset(p)}>{p.name}</button>
          <button class="btn btn-ghost btn-tiny" type="button" aria-label={`Delete preset ${p.name}`} onclick={() => deletePreset(p.name)}>✕</button>
        </span>
      {/each}
    </div>
  {/if}
  {#if reportMsg}<p class="hint" role="status">{reportMsg}</p>{/if}
</section>

{#if report}
  <section class="card report-out">
    <div class="card-header">
      <h2>Report · {report.from_label} – {report.to_label}</h2>
    </div>

    {#if report.tesla}
      <h3>Tesla charging</h3>
      <div class="kpi-row auto rp-kpis">
        <div><div class="kpi-value"><span>{k(report.tesla.totals.charged_kwh)}</span><small>kWh</small></div><div class="kpi-sub">charged total</div></div>
        <div><div class="kpi-value"><span>{k(report.tesla.totals.from_solar_kwh)}</span><small>kWh</small></div><div class="kpi-sub">charged from solar</div></div>
        <div><div class="kpi-value alt"><span>{k(report.tesla.totals.from_wall_kwh)}</span><small>kWh</small></div><div class="kpi-sub">charged from the wall</div></div>
        <div><div class="kpi-value alt"><span>{fmtMoney(report.tesla.totals.wall_cost, report.currency)}</span></div><div class="kpi-sub">wall cost</div></div>
      </div>
      {#if report.tesla.entries.length}
        <div {@attach scrollFade} class="table-scroll">
          <table class="data-table">
            <thead><tr><th>Period</th><th>Battery</th><th class="num">Charged</th><th class="num">Battery output</th><th class="num">Solar</th><th class="num">Wall</th><th class="num">Cost</th></tr></thead>
            <tbody>
              {#each report.tesla.entries as e (e.id)}
                <tr>
                  <td>{fmtRange(e)}{e.prorated ? ' (part)' : ''}</td>
                  <td>{batteryCell(e)}</td>
                  <td class="num">{e.pending ? 'kWh needed' : k(e.split?.charged_kwh)}</td>
                  <td class="num">{k(e.split?.source_output_kwh)}</td>
                  <td class="num">{k(e.split?.from_solar_kwh)}</td>
                  <td class="num">{k(e.split?.from_wall_kwh)}</td>
                  <td class="num">{fmtMoney(e.split?.wall_cost, report.currency)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {:else}
        <p class="hint">No Tesla charge entries in this period. Add them below.</p>
      {/if}
      <p class="hint">{report.tesla.note}</p>
    {/if}

    {#if report.energy}
      <h3>Energy</h3>
      <div {@attach scrollFade} class="table-scroll">
        <table class="data-table">
          <thead><tr><th>Device</th><th class="num">Consumed kWh</th><th class="num">Charged kWh</th><th class="num">Solar kWh</th><th class="num">Grid kWh</th><th class="num">From JJN kWh</th><th class="num">Net</th></tr></thead>
          <tbody>
            {#each report.energy.devices as d (d.device_sn)}
              <tr>
                <td>{d.name}</td>
                <td class="num">{fmtKwh(d.output_wh)}</td>
                <td class="num">{fmtKwh(d.input_wh)}</td>
                <td class="num">{fmtKwh(d.solar_wh)}</td>
                <td class="num">{fmtKwh(d.ac_input_wh)}</td>
                <td class="num">{fmtKwh(d.transfer_in_wh)}</td>
                <td class="num">{savingsLines(d.savings, report.currency)?.net ?? '—'}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
      <p class="hint">{report.energy.note}</p>
    {/if}

    {#if report.automations}
      <h3>Automations</h3>
      <p class="hint">{report.automations.decisions} firings · {report.automations.failed_steps} failed steps</p>
      {#if report.automations.by_rule.length}
        <ul class="rp-list">
          {#each report.automations.by_rule as r (r.name)}
            <li>{r.name} · {r.count}× · last {fmtDate(r.last)}</li>
          {/each}
        </ul>
      {/if}
    {/if}
  </section>
{/if}

<section class="card device-card no-print">
  <div class="card-header"><h2>Tesla charge log</h2></div>
  <p class="hint">
    Copy the home charging kWh from the Tesla app for a range of days, and this works out how much came from solar and how much from the wall. Tesla sessions add entries here automatically.
  </p>
  <details class="rp-how hint">
    <summary>How the split is worked out</summary>
    Every battery's history for the period is checked, and minutes where its output was at least the threshold below count as Tesla charging (JJN is skipped, since it only feeds the Explorer). From solar = that energy, up to the total; from the wall = the rest. No charging loss is applied.
  </details>
  <form onsubmit={addEntry}>
    <div class="rp-grid">
      <label class="auto-field"><span class="auto-label">From (date)</span><input type="date" bind:value={eStart} required /></label>
      <label class="auto-field"><span class="auto-label">To (date, inclusive)</span><input type="date" bind:value={eEnd} required /></label>
      <label class="auto-field"><span class="auto-label">Home charging in the Tesla app (kWh)</span><input type="number" min="0" step="0.01" bind:value={eKwh} required /></label>
      <label class="auto-field"><span class="auto-label">Note</span><input type="text" bind:value={eNote} placeholder="Optional" /></label>
    </div>
    <button class="btn btn-primary" type="submit" style="margin-top:12px">Add entry</button>
  </form>
  <div class="rp-detect">
    <label class="hint" for="rp-minw">Count battery output of at least</label>
    <input id="rp-minw" type="number" min="100" max="20000" step="50" bind:value={detectMinW} style="width:90px" />
    <span class="hint">W as Tesla charging</span>
    <button class="btn btn-ghost btn-tiny" type="button" onclick={saveDetect}>Save</button>
  </div>
  {#if eMsg}<p class="hint" role="status">{eMsg}</p>{/if}
  {#if entries.length}
    <div {@attach scrollFade} class="table-scroll" style="margin-top:12px">
      <table class="data-table log-table">
        <thead><tr><th>Period</th><th>Battery</th><th class="num">Charged</th><th class="num">Solar</th><th class="num">Wall</th><th class="num">Cost</th><th></th></tr></thead>
        <tbody>
          {#each entries as e (e.id)}
            <tr class:has-pending={e.pending}>
              <td>{fmtRange(e)}{#if e.from_session}<small>session</small>{/if}{#if e.note}<div class="hint">{e.note}</div>{/if}</td>
              <td>{batteryCell(e)}</td>
              {#if e.pending}
                {#each ['Charged', 'Solar', 'Wall', 'Cost'] as label (label)}
                  <td class="num" data-label={label}>—</td>
                {/each}
              {:else}
                <td class="num" data-label="Charged">{k(e.split?.charged_kwh)}</td>
                <td class="num" data-label="Solar">{k(e.split?.from_solar_kwh)}</td>
                <td class="num" data-label="Wall">{k(e.split?.from_wall_kwh)}</td>
                <td class="num" data-label="Cost">{fmtMoney(e.split?.wall_cost, e.split?.currency || 'USD')}</td>
              {/if}
              <td class="action"><button class="btn btn-ghost btn-tiny" type="button" onclick={() => deleteEntry(e.id)}>Delete</button></td>
            </tr>
            {#if e.pending}
              <tr class="pending-row">
                <td class="pending" colspan="7">
                  <span class="fill">
                  <span class="hint">Battery gave {k(e.split?.source_output_kwh)} kWh. Tesla kWh:</span>
                  <input
                    type="number"
                    min="0"
                    step="0.01"
                    style="width:80px"
                    placeholder={e.car_reported_kwh ? String(e.car_reported_kwh) : 'kWh'}
                    value={fill[e.id] ?? e.car_reported_kwh ?? ''}
                    oninput={(ev) => (fill[e.id] = Number((ev.currentTarget as HTMLInputElement).value) || null)}
                    aria-label="Tesla kWh charged"
                  />
                  <button class="btn btn-ghost btn-tiny" type="button" onclick={() => fillEntry(e)}>Save</button>
                  {#if e.car_reported_kwh}<span class="hint">Car reported {e.car_reported_kwh} kWh added</span>{/if}
                  </span>
                </td>
              </tr>
            {/if}
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<style>
  .rp-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(180px, 1fr)); gap: 12px; }
  .rp-checks { display: flex; flex-direction: row; flex-wrap: wrap; gap: 4px 14px; margin-top: 12px; }
  .rp-checks label { display: flex; gap: 6px; align-items: center; font-size: 14px; }
  .rp-buttons, .rp-presets { display: flex; gap: 8px; flex-wrap: wrap; margin-top: 12px; }
  .rp-how { margin-bottom: 14px; max-width: 100ch; }
  .rp-how summary { cursor: pointer; }
  .rp-chip { display: inline-flex; border: 1px solid var(--border-soft); border-radius: var(--radius-sm); }
  .rp-kpis { flex-wrap: wrap; margin-bottom: 12px; }
  .report-out h3 { margin: 18px 0 8px; font-size: 15px; }
  .rp-list { margin: 0; padding-left: 18px; }
  .rp-checks :global(legend) { margin-bottom: 8px; }
  .rp-detect { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; margin-top: 14px; }
  .has-pending td { border-bottom: none; padding-bottom: 4px; }
  .pending-row td { padding-top: 4px; }
  .fill { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  .pending .hint { font-family: var(--font-sans); }
  /* Phones: one block per entry instead of a sideways-scrolling table. */
  @media (max-width: 720px) {
    .log-table, .log-table tbody { display: block; }
    .log-table thead { display: none; }
    .log-table tr { display: grid; grid-template-columns: repeat(4, 1fr) auto; gap: 4px 8px; padding: 12px 0; border-bottom: 1px solid var(--border-soft); }
    .log-table tr:last-child { border-bottom: none; }
    .log-table tbody td { position: static; display: block; max-width: none; padding: 0; border: none; box-shadow: none; text-align: left; }
    .log-table td:nth-child(1), .log-table td:nth-child(2) { grid-column: 1 / -1; }
    .log-table tr.has-pending { border-bottom: none; padding-bottom: 4px; }
    .log-table tr.pending-row { padding-top: 4px; }
    .log-table td.pending { white-space: normal; }
    .fill .hint { flex: 1 1 100%; }
    .log-table td.action { align-self: end; }
    .log-table td[data-label]::before { content: attr(data-label); display: block; font: 500 11px var(--font-sans); color: var(--text-dim); }
  }
  @media print {
    :global(body *) { visibility: hidden; }
    .report-out, .report-out :global(*) { visibility: visible; }
    .report-out { position: absolute; left: 0; top: 0; width: 100%; box-shadow: none; border: none; }
  }
</style>
