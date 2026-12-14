<script lang="ts">
  // Where the Tesla is plugged in, and the floors that protect each battery.
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import { fleetChoices, deviceName, isUnlisted } from './fleet';
  import type { TopologyConfig, TopologyStatus } from './types';

  const devices = $derived(fleetChoices());
  const jackery = $derived(devices.filter((d) => d.kind === 'jackery'));
  const siseli = $derived(devices.filter((d) => d.kind === 'siseli'));
  const ecoflow = $derived(devices.filter((d) => d.kind === 'ecoflow'));

  let cfg = $state<TopologyConfig>({
    tesla_connection: 'none',
    explorer_sn: '',
    explorer_port: 'ac',
    feeder_sn: '',
    delta_sn: '',
    delta_port: 'ac',
    feeder_floor_pct: 40,
    explorer_floor_pct: 10,
    delta_floor_pct: 10,
    feed_start_explorer_pct: 30,
    feed_stop_explorer_pct: 0,
    stop_delay_s: 30,
    hysteresis_pct: 3,
    feed_link: true,
  });
  let status = $state.raw<TopologyStatus | null>(null);
  let msg = $state('');
  let busy = $state(false);

  async function load() {
    try {
      const s = await api<TopologyStatus>('/automation/topology');
      status = s;
      cfg = { ...cfg, ...s.config };
      // Suggest sensible devices on first setup.
      if (!cfg.explorer_sn) cfg.explorer_sn = (jackery.find((d) => /2000/.test(d.name)) || jackery[0])?.sn || '';
      if (!cfg.feeder_sn) cfg.feeder_sn = siseli[0]?.sn || '';
      if (!cfg.delta_sn) cfg.delta_sn = (ecoflow.find((d) => d.parent === cfg.feeder_sn) || ecoflow[0])?.sn || '';
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Failed to load';
    }
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    msg = 'Saving…';
    try {
      await apiPost('/automation/topology', cfg);
      msg = 'Saved.';
      await load();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function rearm() {
    busy = true;
    try {
      await apiPost('/automation/topology/reset');
      await load();
    } finally {
      busy = false;
    }
  }

  const soc = (sn: string) => {
    const v = status?.soc?.[sn];
    return v == null ? '—' : `${Math.round(v)}%`;
  };

  onMount(() => {
    load();
    const t = setInterval(load, 30_000);
    return () => clearInterval(t);
  });
</script>

<section class="card">
  <div class="card-header">
    <h2>Tesla charging</h2>
    {#if status?.state?.stopped}
      <span class="hint">stopped at floor</span>
    {:else if status?.running}
      <span class="hint">stopping…</span>
    {/if}
  </div>
  <p class="hint">
    Tell the app where the Tesla is plugged in. It stops charging before a battery drops below its floor, then switches the port off after a delay. If the car can’t be told to stop, the port is switched off right away.
  </p>
  <form onsubmit={save}>
    <div class="settings-row">
      <label class="settings-label" for="tt-conn"><span class="settings-label-text">Tesla is plugged into</span></label>
      <div class="settings-control">
        <select id="tt-conn" class="device-select" bind:value={cfg.tesla_connection}>
          <option value="none">not managed</option>
          <option value="explorer">an Explorer (JJN can feed it)</option>
          <option value="delta">the Delta linked to JJN</option>
        </select>
      </div>
    </div>

    <div class="settings-row">
      <label class="settings-label" for="tt-feeder"><span class="settings-label-text">Inverter (JJN)</span></label>
      <div class="settings-control">
        <select id="tt-feeder" class="device-select" bind:value={cfg.feeder_sn}>
          <option value="">— none —</option>
          {#each siseli as d (d.sn)}<option value={d.sn}>{d.name}</option>{/each}
          {#if isUnlisted(cfg.feeder_sn, siseli)}<option value={cfg.feeder_sn}>{cfg.feeder_sn} (not found)</option>{/if}
        </select>
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="tt-ffloor"><span class="settings-label-text">JJN floor %</span></label>
      <div class="settings-control"><input id="tt-ffloor" type="number" min="0" max="100" bind:value={cfg.feeder_floor_pct} /></div>
    </div>

    <div class="settings-row">
      <label class="settings-label" for="tt-exp"><span class="settings-label-text">Explorer</span></label>
      <div class="settings-control">
        <select id="tt-exp" class="device-select" bind:value={cfg.explorer_sn}>
          <option value="">— none —</option>
          {#each jackery as d (d.sn)}<option value={d.sn}>{d.name}</option>{/each}
          {#if isUnlisted(cfg.explorer_sn, jackery)}<option value={cfg.explorer_sn}>{cfg.explorer_sn} (not found)</option>{/if}
        </select>
      </div>
    </div>

    {#if cfg.tesla_connection === 'explorer'}
      <div class="settings-row">
        <label class="settings-label" for="tt-eport"><span class="settings-label-text">Explorer port the Tesla uses</span></label>
        <div class="settings-control">
          <select id="tt-eport" class="device-select" bind:value={cfg.explorer_port}>
            <option value="ac">AC</option><option value="dc">DC</option><option value="car">Car</option>
          </select>
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="tt-efloor"><span class="settings-label-text">Explorer floor %</span></label>
        <div class="settings-control"><input id="tt-efloor" type="number" min="0" max="100" bind:value={cfg.explorer_floor_pct} /></div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="tt-fstart"><span class="settings-label-text">JJN starts feeding when Explorer ≤ %</span></label>
        <div class="settings-control"><input id="tt-fstart" type="number" min="0" max="100" bind:value={cfg.feed_start_explorer_pct} /></div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="tt-fstop"><span class="settings-label-text">JJN stops feeding when Explorer ≥ % (0 = only at JJN floor)</span></label>
        <div class="settings-control"><input id="tt-fstop" type="number" min="0" max="100" bind:value={cfg.feed_stop_explorer_pct} /></div>
      </div>
    {/if}

    {#if cfg.tesla_connection === 'delta'}
      <div class="settings-row">
        <label class="settings-label" for="tt-delta"><span class="settings-label-text">Delta</span></label>
        <div class="settings-control">
          <select id="tt-delta" class="device-select" bind:value={cfg.delta_sn}>
            <option value="">— none —</option>
            {#each ecoflow as d (d.sn)}<option value={d.sn}>{d.name}</option>{/each}
            {#if isUnlisted(cfg.delta_sn, ecoflow)}<option value={cfg.delta_sn}>{cfg.delta_sn} (not found)</option>{/if}
          </select>
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="tt-dfloor"><span class="settings-label-text">Delta floor %</span></label>
        <div class="settings-control"><input id="tt-dfloor" type="number" min="0" max="100" bind:value={cfg.delta_floor_pct} /></div>
      </div>
    {/if}

    {#if cfg.tesla_connection !== 'none'}
      <div class="settings-row">
        <label class="settings-label" for="tt-delay"><span class="settings-label-text">Seconds between "stop charging" and port off</span></label>
        <div class="settings-control"><input id="tt-delay" type="number" min="0" max="1800" bind:value={cfg.stop_delay_s} /></div>
      </div>
    {/if}

    <div class="settings-row">
      <label class="settings-label" for="tt-link"><span class="settings-label-text">Count JJN → Explorer as a transfer (not solar)</span></label>
      <div class="settings-control"><input id="tt-link" type="checkbox" bind:checked={cfg.feed_link} /></div>
    </div>

    <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:12px">
      <button class="btn btn-primary" type="submit" disabled={busy}>Save</button>
      {#if status?.state?.stopped}
        <button class="btn btn-ghost" type="button" disabled={busy} onclick={rearm}>Re-arm now</button>
      {/if}
    </div>
  </form>

  {#if status && status.config.tesla_connection !== 'none'}
    <p class="hint" style="margin-top:10px" role="status">
      {status.state.last_reason || 'waiting for the first check'}
      {#if status.state.last_error} · error: {status.state.last_error}{/if}
    </p>
    <p class="hint">
      {#if status.config.feeder_sn}{deviceName(status.config.feeder_sn)} {soc(status.config.feeder_sn)}
        {#if status.feeder_load_on != null} · load {status.feeder_load_on ? 'on' : 'off'}{/if}{/if}
      {#if status.config.explorer_sn} · {deviceName(status.config.explorer_sn)} {soc(status.config.explorer_sn)}{/if}
      {#if status.config.tesla_connection === 'delta' && status.config.delta_sn} · {deviceName(status.config.delta_sn)} {soc(status.config.delta_sn)}{/if}
      · Tesla {status.tesla_plugged_in == null ? 'state unknown' : status.tesla_plugged_in ? 'plugged in' : 'unplugged'}
    </p>
  {/if}
  {#if msg}<p class="hint" role="status">{msg}</p>{/if}
</section>
