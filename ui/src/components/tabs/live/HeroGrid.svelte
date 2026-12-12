<script lang="ts">
  import { onMount } from 'svelte';
  import { MediaQuery } from 'svelte/reactivity';
  import HouseIcon from '@lucide/svelte/icons/house';
  import SunIcon from '@lucide/svelte/icons/sun';
  import ZapIcon from '@lucide/svelte/icons/zap';
  import { api, apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { fmt, fmtKwh, formatTemp } from '$lib/format';
  import { savingsLines } from '$lib/formatMoney';
  import { applyHeroOrder, writeHeroOrder, readTempUnit } from '$lib/prefs';
  import { viewingEcoflow, viewingSiseli } from '$lib/siseli';
  import { sortable } from '$lib/actions/sortable';
  import { deriveEod, flowDur, flowEtaLabel, type EodState, type ForecastPayload } from '$lib/eod';
  import { PendingMap } from '$lib/pending.svelte';

  // Battery / power-flow / today cards in the user-sortable hero grid.
  const FLOW_IDLE_W = 5;
  const IDLE_W = 25;

  let tempUnit = $state(readTempUnit());
  let eod = $state<EodState>({ kind: 'hidden' });
  /**
   * Optimistic device_prefs (shared pending helper, one key each). An entry
   * shows the user's choice while the save is in flight and is dropped when it
   * lands; on failure it holds the previous value until the device changes.
   */
  const unifiedOverride = new PendingMap<boolean>();
  const loadSourcesOverride = new PendingMap<string[] | null>();
  let loadMenuOpen = $state(false);

  const t = $derived(live.status?.telemetry ?? null);
  const energy = $derived(live.status?.energy);
  const today = $derived(energy?.today);
  const savings = $derived(
    savingsLines(
      energy?.today_savings as Parameters<typeof savingsLines>[0],
      energy?.cost_plan?.currency || 'USD',
    ),
  );

  const soc = $derived(
    t?.system_soc_pct != null ? Number(t.system_soc_pct) : Number(t?.battery_percent ?? NaN),
  );
  const socDisplay = $derived(Number.isFinite(soc) ? Math.round(soc) : null);
  const barPct = $derived(socDisplay != null ? Math.max(0, Math.min(100, socDisplay)) : 0);

  const inW = $derived(Number(t?.input_power_w ?? 0));
  const outW = $derived(Number(t?.output_power_w ?? 0));
  const netW = $derived(inW - outW);

  const batteryMood = $derived({
    charging: netW > IDLE_W,
    discharging: netW < -IDLE_W,
    low: Number(t?.battery_percent ?? 100) <= 20,
  });

  const timeLabel = $derived.by(() => {
    if (!t) return 'Loading…';
    const capacityWh = Number(t.capacity_wh ?? 5040);
    const ttFull = Number(t.time_to_full_h ?? 0);
    const ttEmpty = Number(t.time_remaining_h ?? 0);
    if (Math.abs(netW) < IDLE_W) return 'Idle';
    if (netW > 0) {
      if (ttFull > 0) return `${fmt(ttFull, 1)} h until full`;
      const wh = ((100 - (socDisplay ?? 0)) / 100) * capacityWh;
      const eta = wh / netW;
      return eta > 0 && isFinite(eta) ? `${fmt(eta, 1)} h until full` : 'Charging…';
    }
    if (ttEmpty > 0) return `${fmt(ttEmpty, 1)} h until empty`;
    const wh = ((socDisplay ?? 0) / 100) * capacityWh;
    const eta = wh / Math.abs(netW);
    return eta > 0 && isFinite(eta) ? `${fmt(eta, 1)} h until empty` : 'Discharging…';
  });

  const tempLabel = $derived(
    t?.battery_temp_c != null ? formatTemp(Number(t.battery_temp_c), tempUnit) : '—',
  );
  const hideTemp = $derived(t?.system_soc_pct != null);

  const solarInputs = $derived(Array.isArray(t?.solar_inputs) ? t!.solar_inputs! : []);
  const loadInputs = $derived(Array.isArray(t?.load_inputs) ? t!.load_inputs! : []);
  const unifiedSolar = $derived(
    unifiedOverride.get('solar_flow_unified') ?? !!live.status?.device_prefs?.solar_flow_unified,
  );
  const selectedLoadIds = $derived.by(() => {
    const pref = loadSourcesOverride.get('load_sources') ?? live.status?.device_prefs?.load_sources;
    if (Array.isArray(pref)) return new Set(pref.map(String));
    return new Set(loadInputs.map((row) => String(row.id ?? '')));
  });
  const solarW = $derived.by(() => {
    if (!unifiedSolar && solarInputs.length) {
      return Math.max(
        0,
        Math.round(solarInputs.reduce((sum, row) => sum + Math.max(0, Number(row.watts) || 0), 0)),
      );
    }
    return Math.max(0, Math.round(Number(t?.solar_input_w ?? 0)));
  });
  const gridW = $derived(Math.max(0, Math.round(Number(t?.ac_input_w ?? 0))));
  const loadW = $derived.by(() => {
    if (loadInputs.length >= 2) {
      return Math.max(
        0,
        Math.round(
          loadInputs.reduce(
            (sum, row) =>
              selectedLoadIds.has(String(row.id ?? ''))
                ? sum + Math.max(0, Number(row.watts) || 0)
                : sum,
            0,
          ),
        ),
      );
    }
    return Math.max(0, Math.round(Number(t?.output_power_w ?? 0)));
  });
  const solarLabel = $derived(
    !unifiedSolar && solarInputs.length > 1 ? `SOLAR (${solarInputs.length})` : 'SOLAR',
  );
  const flowEta = $derived(flowEtaLabel(t));

  // Node positions: a wide row on desktop, a compact near 1:1 drawing on phones.
  const narrow = new MediaQuery('max-width: 720px');
  const geo = $derived(
    narrow.current
      ? {
          box: '0 0 360 290',
          solar: { x: 56, y: 62 },
          grid: { x: 56, y: 206 },
          battery: { x: 184, y: 134 },
          load: { x: 308, y: 134 },
          r: 32,
          rBattery: 46,
          icon: 26,
        }
      : {
          box: '0 0 1000 300',
          solar: { x: 200, y: 72 },
          grid: { x: 200, y: 226 },
          battery: { x: 500, y: 149 },
          load: { x: 800, y: 149 },
          r: 38,
          rBattery: 60,
          icon: 32,
        },
  );
  const flows = $derived([
    { id: 'solar' as const, label: solarLabel, watts: solarW, icon: SunIcon },
    { id: 'grid' as const, label: 'GRID', watts: gridW, icon: ZapIcon },
    { id: 'load' as const, label: 'LOADS', watts: loadW, icon: HouseIcon },
  ]);

  async function fetchEod() {
    const sn = live.activeDeviceSn();
    if (
      live.status?.source === 'siseli' ||
      viewingSiseli(live.status) ||
      viewingEcoflow(live.status)
    ) {
      eod = { kind: 'hidden' };
      return;
    }
    try {
      const url = sn ? `/forecast?device_sn=${encodeURIComponent(sn)}` : '/forecast';
      const j = await api<ForecastPayload>(url);
      eod = deriveEod(j);
    } catch {
      eod = { kind: 'hidden' };
    }
  }

  async function toggleUnified(on: boolean) {
    unifiedOverride.set('solar_flow_unified', on);
    const deviceId = live.selectedDeviceId;
    if (!deviceId) return;
    try {
      await apiPost('/device_prefs', { device_id: deviceId, solar_flow_unified: on });
      unifiedOverride.delete('solar_flow_unified'); // follow server again
    } catch (err) {
      unifiedOverride.set('solar_flow_unified', !on);
      live.showAlert(err instanceof Error ? err.message : 'Failed to save preference');
    }
  }

  async function setLoadSources(next: string[]) {
    const deviceId = live.selectedDeviceId;
    if (!deviceId) return;
    const prev =
      loadSourcesOverride.get('load_sources') ??
      (Array.isArray(live.status?.device_prefs?.load_sources)
        ? [...live.status!.device_prefs!.load_sources!]
        : null);
    loadSourcesOverride.set('load_sources', next);
    try {
      await apiPost('/device_prefs', { device_id: deviceId, load_sources: next });
      loadSourcesOverride.delete('load_sources');
    } catch (err) {
      loadSourcesOverride.set('load_sources', prev);
      live.showAlert(err instanceof Error ? err.message : 'Failed to save preference');
    }
  }

  function toggleLoadMenu(e: MouseEvent) {
    e.stopPropagation();
    loadMenuOpen = !loadMenuOpen;
  }

  function onLoadSourceChange(id: string, checked: boolean) {
    const next = checked
      ? [...new Set([...selectedLoadIds, id])]
      : [...selectedLoadIds].filter((x) => x !== id);
    void setLoadSources(next);
  }

  onMount(() => {
    applyHeroOrder(document.querySelector('.hero-grid') as HTMLElement | null);
    tempUnit = readTempUnit();
    void fetchEod();
    const eodTimer = setInterval(() => void fetchEod(), 30 * 60_000);
    const onDocClick = (e: MouseEvent) => {
      if (!loadMenuOpen) return;
      if (e.target instanceof Element && e.target.closest('.flow-load-gear-wrap')) return;
      loadMenuOpen = false;
    };
    document.addEventListener('click', onDocClick);
    const unsub = live.onDeviceChange(() => {
      unifiedOverride.clear();
      loadSourcesOverride.clear();
      loadMenuOpen = false;
      eod = { kind: 'hidden' };
      void fetchEod();
    });
    return () => {
      clearInterval(eodTimer);
      document.removeEventListener('click', onDocClick);
      unsub();
    };
  });
</script>

<div
  class="grid hero-grid"
  use:sortable={{ handle: '.grab-handle', onEnd: (ids) => writeHeroOrder(ids) }}
>
  <section
    class="card battery-card has-accent"
    data-card="battery"
    class:charging={batteryMood.charging}
    class:discharging={batteryMood.discharging}
    class:low={batteryMood.low}
  >
    <span class="grab-handle" aria-label="Drag to reorder" title="Drag to reorder"></span>
    <div class="card-eyebrow">
      <span>State of charge</span>
      <span class="pill pill-source">{live.status?.source || '—'}</span>
    </div>

    <div class="battery-top">
      <div class="battery-pct">
        <span>{socDisplay ?? '—'}</span><small>%</small>
      </div>

      {#if eod.kind === 'calibrating'}
        <div class="eod-forecast calibrating" title={eod.title}>
          <span class="eod-label">Calibrating</span>
          <span class="eod-row">
            <span>{eod.haveH}/{eod.needH} h · {eod.haveW}/{eod.needW} cycles</span>
          </span>
        </div>
      {:else if eod.kind === 'ready' && eod.showBoth}
        <div class="eod-forecast eod-pair" class:low={eod.low} title={eod.title}>
          <span class="eod-stat">
            <span class="eod-label">Peak</span>
            <span class="eod-row">{eod.peakVal}<small>%</small></span>
          </span>
          <span class="eod-stat">
            <span class="eod-label">Sunset</span>
            <span class="eod-row">{eod.sunsetVal}<small>%</small></span>
          </span>
        </div>
      {:else if eod.kind === 'ready'}
        <div class="eod-forecast" class:low={eod.low} title={eod.title}>
          <span class="eod-label">{eod.label}</span>
          <span class="eod-row">
            {#if eod.trend}
              <span class="eod-trend {eod.trend}">{eod.trend === 'up' ? '↑' : '↓'}</span>
            {/if}
            {eod.sunsetVal}<small>%</small>
          </span>
        </div>
      {/if}
    </div>

    <div class="battery-bar">
      <div class="battery-bar-fill" style="width:{barPct}%"></div>
    </div>
    <div class="battery-meta">
      <span>{timeLabel}</span>
      {#if !hideTemp}
        <span class="meta-segment">
          <span class="dot-sep">·</span>
          <span>{tempLabel}</span>
        </span>
      {/if}
    </div>
  </section>

  <section class="card kpi-card power-flow has-accent" data-card="power-flow">
    <span class="grab-handle" aria-label="Drag to reorder" title="Drag to reorder"></span>
    <div class="card-eyebrow">
      <span>Power flow</span>
      <span class="hint">
        {#if t?.ac_output_v != null}
          {Math.round(Number(t.ac_output_v))} V
          {#if t.ac_output_hz != null} · {Math.round(Number(t.ac_output_hz))} Hz{/if}
        {:else}
          —
        {/if}
      </span>
      {#if solarInputs.length >= 2}
        <label class="flow-unified-toggle" title="Collapse all solar inputs into one node">
          <input
            type="checkbox"
            checked={unifiedSolar}
            onchange={(e) => toggleUnified((e.currentTarget as HTMLInputElement).checked)}
          />
          <span>Unified solar</span>
        </label>
      {/if}
    </div>

    {#if !unifiedSolar && solarInputs.length >= 2}
      <div class="flow-solar-inputs">
        {#each solarInputs as row, i (`${row.id ?? row.label ?? 'solar'}-${i}`)}
          <div class="flow-solar-chip source-{row.source || 'siseli'}">
            <span class="chip-label">{row.label || 'Solar'}</span>
            <span class="chip-w">{Math.round(Number(row.watts) || 0)} W</span>
          </div>
        {/each}
      </div>
    {/if}

    <div class="power-flow-diagram">
      <svg
        class="power-flow-svg"
        class:narrow={narrow.current}
        viewBox={geo.box}
        preserveAspectRatio="xMidYMid meet"
        role="img"
        aria-label="Power flow: solar {solarW} W, grid {gridW} W, loads {loadW} W"
      >
        {#each flows as f (f.id)}
          {@const to = f.id === 'load' ? geo.load : geo.battery}
          {@const from = f.id === 'load' ? geo.battery : geo[f.id]}
          {@const active = f.watts >= FLOW_IDLE_W}
          <path id="path-flow-{f.id}" class="flow-channel {f.id}" class:active d="M {from.x} {from.y} L {to.x} {to.y}" />
          <g class="flow-dot {f.id}" class:active>
            <circle r="6" />
            <animateMotion dur={flowDur(f.watts)} repeatCount="indefinite">
              <mpath href="#path-flow-{f.id}" />
            </animateMotion>
          </g>
        {/each}

        <!-- Nodes are opaque and drawn last, so lines stop at their edges. -->
        {#each flows as f (f.id)}
          {@const at = geo[f.id]}
          {@const Icon = f.icon}
          <text class="flow-label" x={at.x} y={at.y - geo.r - 10}>{f.label}</text>
          <circle class="flow-node {f.id}" class:active={f.watts >= FLOW_IDLE_W} cx={at.x} cy={at.y} r={geo.r} />
          <Icon class="flow-icon" x={at.x - geo.icon / 2} y={at.y - geo.icon / 2} size={geo.icon} strokeWidth={1.75} />
          <text class="flow-w" x={at.x} y={at.y + geo.r + 22}>{f.watts.toLocaleString()} W</text>
        {/each}

        <text class="flow-label" x={geo.battery.x} y={geo.battery.y - geo.rBattery - 10}>BATTERY</text>
        <circle
          class="flow-node battery"
          class:charging={solarW + gridW - loadW > IDLE_W}
          class:discharging={solarW + gridW - loadW < -IDLE_W}
          cx={geo.battery.x}
          cy={geo.battery.y}
          r={geo.rBattery}
        />
        <text class="flow-soc" x={geo.battery.x} y={geo.battery.y - 8}>{socDisplay != null ? `${socDisplay}%` : '—'}</text>
        <text class="flow-eta {flowEta.cls}" x={geo.battery.x} y={geo.battery.y + (narrow.current ? 14 : 24)}>
          <title>{flowEta.title}</title>
          {flowEta.text}
        </text>
      </svg>
      {#if loadInputs.length >= 2}
        <div class="flow-load-gear-wrap">
          <button
            type="button"
            class="flow-load-gear"
            aria-label="Choose load sources"
            aria-expanded={loadMenuOpen}
            aria-controls="flow-load-menu"
            title="Load sources"
            onclick={toggleLoadMenu}
          >⚙</button>
          <div
            class="flow-load-menu"
            id="flow-load-menu"
            hidden={!loadMenuOpen}
            role="group"
            aria-label="Load sources"
          >
            {#each loadInputs as row, i (`${row.id ?? row.label ?? 'load'}-${i}`)}
              {@const id = String(row.id ?? '')}
              <label class="flow-load-option">
                <input
                  type="checkbox"
                  checked={selectedLoadIds.has(id)}
                  onchange={(e) =>
                    onLoadSourceChange(id, (e.currentTarget as HTMLInputElement).checked)}
                />
                <span class="opt-label">{row.label || row.id || 'Load'}</span>
                <span class="opt-w">{Math.round(Number(row.watts) || 0)} W</span>
              </label>
            {/each}
          </div>
        </div>
      {/if}
    </div>
  </section>

  <section class="card kpi-card today has-accent" data-card="today">
    <span class="grab-handle" aria-label="Drag to reorder" title="Drag to reorder"></span>
    <div class="card-eyebrow"><span>Today</span></div>
    <div class="kpi-value">
      <span>{fmtKwh(today?.output_wh)}</span><small>kWh consumed</small>
    </div>
    <div class="kpi-sub">
      <span>{fmtKwh(today?.input_wh)}</span><small>kWh charged</small>
    </div>
    {#if (today?.solar_wh ?? 0) >= 50 && (today?.ac_input_wh ?? 0) >= 50}
      <div class="kpi-sub charged-split">
        <small>☀ {fmtKwh(today?.solar_wh)} solar · ⚡ {fmtKwh(today?.ac_input_wh)} AC kWh</small>
      </div>
    {/if}
    {#if (today?.solar_charge_diverted_wh ?? 0) >= 50}
      <div class="kpi-sub">
        <span>{fmtKwh(today?.solar_charge_diverted_wh)}</span>
        <small>kWh diverted to excess load</small>
      </div>
    {/if}
    {#if savings}
      <div class="savings-row">
        <span class="sav-pos">{savings.solar}</span>
        <span class="sav-neg">{savings.grid}</span>
        <span class="sav-net">{savings.net}</span>
      </div>
    {/if}
  </section>
</div>
