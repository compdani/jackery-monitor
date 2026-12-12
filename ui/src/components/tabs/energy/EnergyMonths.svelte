<script lang="ts">
  // Calendar-month totals for the active device: a month picker for the
  // headline card and a table of the last 12 months. Loaded on demand (not
  // on the totals poll).
  import { onDestroy } from 'svelte';
  import { scrollFade } from '$lib/actions/scrollFade';
  import { api } from '$lib/api';
  import { fmtKwh } from '$lib/format';
  import { savingsLines, type Savings } from '$lib/formatMoney';

  type Month = {
    month: string;
    label: string;
    partial?: boolean;
    input_wh?: number;
    output_wh?: number;
    solar_wh?: number;
    ac_input_wh?: number;
    transfer_in_wh?: number;
    savings?: Savings;
  };

  let { sn, currency = 'USD' }: { sn: string | undefined; currency?: string } = $props();

  let months = $state.raw<Month[]>([]);
  let selected = $state('');
  let error = $state('');
  let loading = $state(false);
  let lastSn = '';
  let retry: ReturnType<typeof setTimeout> | undefined;

  async function load(device: string) {
    clearTimeout(retry);
    loading = true;
    error = '';
    try {
      const r = await api<{ months?: Month[]; building?: boolean }>(
        `/energy/totals?device_sn=${encodeURIComponent(device)}&months=12`,
      );
      if (device !== lastSn) return;
      if (r.building) {
        error = 'Preparing energy history…';
        retry = setTimeout(() => load(device), 1500);
        return;
      }
      months = r.months || [];
      if (!months.some((m) => m.month === selected)) selected = months[0]?.month || '';
    } catch (err) {
      if (device === lastSn) error = err instanceof Error ? err.message : 'Could not load months';
    } finally {
      if (device === lastSn) loading = false;
    }
  }

  $effect(() => {
    if (sn && sn !== lastSn) {
      lastSn = sn;
      months = [];
      load(sn);
    }
  });
  onDestroy(() => {
    lastSn = '';
    clearTimeout(retry);
  });

  /** Months before the monitor was installed have no readings at all. */
  const filled = $derived(months.filter((m) => m.input_wh || m.output_wh || m.solar_wh || m.ac_input_wh));
  /** "2026-12" → "Dec 2026", short enough for the phone table. */
  const shortMonth = (key: string) =>
    new Date(`${key}-15T12:00:00`).toLocaleDateString(undefined, { month: 'short', year: 'numeric' }).replace(' ', '\u00a0');
  const cur = $derived(months.find((m) => m.month === selected));
  const lines = $derived(savingsLines(cur?.savings, currency));
  const hasTransfer = $derived(months.some((m) => (m.transfer_in_wh || 0) > 1));
</script>

<section class="card energy-months">
  <div class="card-header">
    <h2>Monthly</h2>
    <select class="device-select" bind:value={selected} aria-label="Month" disabled={!months.length}>
      {#each months as m (m.month)}
        <option value={m.month}>{m.label}{m.partial ? ' (so far)' : ''}</option>
      {/each}
    </select>
  </div>
  {#if error}
    <p class="hint">{error}</p>
  {:else if loading && !months.length}
    <p class="hint">Loading…</p>
  {:else if cur}
    <div class="kpi-row auto">
      <div>
        <div class="kpi-value"><span>{fmtKwh(cur.output_wh)}</span><small>kWh</small></div>
        <div class="kpi-sub">consumed</div>
      </div>
      <div>
        <div class="kpi-value alt"><span>{fmtKwh(cur.input_wh)}</span><small>kWh</small></div>
        <div class="kpi-sub">charged</div>
      </div>
      <div>
        <div class="kpi-value"><span>{fmtKwh(cur.solar_wh)}</span><small>kWh</small></div>
        <div class="kpi-sub">solar</div>
      </div>
      <div>
        <div class="kpi-value"><span>{fmtKwh(cur.ac_input_wh)}</span><small>kWh</small></div>
        <div class="kpi-sub">grid</div>
      </div>
      {#if hasTransfer}
        <div>
          <div class="kpi-value"><span>{fmtKwh(cur.transfer_in_wh)}</span><small>kWh</small></div>
          <div class="kpi-sub">from JJN</div>
        </div>
      {/if}
    </div>
    {#if lines}
      <div class="savings-row">
        <span class="sav-pos">{lines.solar}</span>
        <span class="sav-sep">·</span>
        <span class="sav-neg">{lines.grid}</span>
        <span class="sav-net">{lines.net}</span>
      </div>
    {/if}
    <div {@attach scrollFade} class="table-scroll" style="margin-top:12px">
      <table class="data-table">
        <thead>
          <tr>
            <th>Month</th>
            <th class="num">Solar kWh</th>
            <th class="num">Consumed kWh</th>
            <th class="num">Charged kWh</th>
            <th class="num">Grid kWh</th>
            {#if hasTransfer}<th class="num">From JJN kWh</th>{/if}
            <th class="num">Net</th>
          </tr>
        </thead>
        <tbody>
          {#each filled as m (m.month)}
            <tr class:sel={m.month === selected} onclick={() => (selected = m.month)}>
              <td class="month">{shortMonth(m.month)}{#if m.partial}<small>so far</small>{/if}</td>
              <td class="num">{fmtKwh(m.solar_wh)}</td>
              <td class="num">{fmtKwh(m.output_wh)}</td>
              <td class="num">{fmtKwh(m.input_wh)}</td>
              <td class="num">{fmtKwh(m.ac_input_wh)}</td>
              {#if hasTransfer}<td class="num">{fmtKwh(m.transfer_in_wh)}</td>{/if}
              <td class="num">{savingsLines(m.savings, currency)?.net ?? '—'}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>

<style>
  .energy-months .card-header { display: flex; justify-content: space-between; align-items: center; gap: 8px; flex-wrap: wrap; }
  tr.sel td { background: var(--border-soft) !important; }
  .month small { white-space: nowrap; }
  tbody tr { cursor: pointer; }
</style>
