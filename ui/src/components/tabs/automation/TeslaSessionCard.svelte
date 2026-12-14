<script lang="ts">
  // "I just plugged the Tesla in": arm the chosen rules and count the
  // battery's output as Tesla charging until one of them fires.
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import { fleetChoices, deviceName, isUnlisted } from './fleet';
  import type { Rule } from './types';

  /** compact: the small Live-tab widget (one row, no explainer). */
  let { compact = false }: { compact?: boolean } = $props();

  type Session = {
    active: boolean;
    started_at?: number;
    ended_at?: number;
    end_reason?: string;
    source_sn?: string;
    entry_id?: string;
    output_kwh?: number;
    rules?: { id: string; name: string; enabled: boolean }[];
    default_source_sn?: string;
  };

  const batteries = $derived(fleetChoices().filter((d) => d.kind !== 'siseli'));
  let session = $state.raw<Session | null>(null);
  let rules = $state.raw<Rule[]>([]);
  let source = $state('');
  let picked = $state<string[]>([]);
  let msg = $state('');
  let busy = $state(false);

  const stopsTesla = (r: Rule) => (r.actions || []).some((a) => a.kind === 'tesla' && a.command === 'charge_stop');

  async function load() {
    try {
      const [s, r] = await Promise.all([
        api<Session>('/tesla/session'),
        api<{ rules?: Rule[] }>('/automation/rules'),
      ]);
      session = s;
      rules = (r.rules || []).filter((x) => x.actions?.length);
      if (!picked.length) picked = rules.filter(stopsTesla).map((x) => x.id);
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Failed to load';
    }
  }

  async function start() {
    busy = true;
    msg = '';
    try {
      session = await apiPost<Session>('/tesla/session/start', { source_sn: source, rule_ids: picked });
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Could not start';
    } finally {
      busy = false;
    }
  }

  async function end() {
    busy = true;
    try {
      session = await apiPost<Session>('/tesla/session/end');
      msg = 'Session ended. Add the kWh the car reports in Energy → Reports → Tesla charge log.';
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Could not end';
    } finally {
      busy = false;
    }
  }

  function since(ts?: number) {
    if (!ts) return '';
    const m = Math.max(0, Math.round((Date.now() / 1000 - ts) / 60));
    return m < 60 ? `${m} min` : `${Math.floor(m / 60)} h ${m % 60} min`;
  }
  const at = (ts?: number) =>
    ts ? new Date(ts * 1000).toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) : '';

  // The device list can arrive after the session does, so pick the default
  // battery whenever both are there and nothing is chosen yet.
  $effect(() => {
    if (source || !session) return;
    source = session.default_source_sn || (batteries.find((d) => /2000/.test(d.name)) || batteries[0])?.sn || '';
  });

  onMount(() => {
    load();
    const t = setInterval(load, 30_000);
    return () => clearInterval(t);
  });
</script>

{#if compact}
<section class="card ts-mini">
  <div class="card-header">
    <h2>Tesla session</h2>
    {#if session?.active}<span class="hint">running · {since(session.started_at)}</span>{/if}
  </div>
  {#if session?.active}
    <div class="ts-row">
      <span><strong>{(session.output_kwh ?? 0).toFixed(2)} kWh</strong> from {deviceName(session.source_sn)}</span>
      <button class="btn btn-ghost btn-small" type="button" disabled={busy} onclick={end}>End</button>
    </div>
    {#if session.rules?.length}
      <p class="hint ts-small">Stops on {session.rules.map((r) => r.name || r.id).join(' or ')}</p>
    {/if}
  {:else}
    <div class="ts-row">
      <select class="device-select" bind:value={source} aria-label="Tesla is plugged into">
        {#each batteries as d (d.sn)}<option value={d.sn}>{d.name}</option>{/each}
        {#if isUnlisted(source, batteries)}<option value={source}>{source} (not found)</option>{/if}
      </select>
      {#each rules as r (r.id)}
        <label class="ts-check ts-small">
          <input
            type="checkbox"
            checked={picked.includes(r.id)}
            onchange={() => (picked = picked.includes(r.id) ? picked.filter((x) => x !== r.id) : [...picked, r.id])}
          />
          {r.name || r.id}
        </label>
      {/each}
      <button class="btn btn-primary btn-small" type="button" disabled={busy || !source} onclick={start}>Start</button>
    </div>
    {#if session?.ended_at}
      <p class="hint ts-small">Last: {at(session.started_at)} · {(session.output_kwh ?? 0).toFixed(2)} kWh from {deviceName(session.source_sn)}</p>
    {/if}
  {/if}
  {#if msg}<p class="hint ts-small" role="status">{msg}</p>{/if}
</section>
{:else}
<section class="card device-card">
  <div class="card-header">
    <h2>Tesla session</h2>
    {#if session?.active}<span class="hint">running · {since(session.started_at)}</span>{/if}
  </div>
  {#if session?.active}
    <p>
      Counting <strong>{deviceName(session.source_sn)}</strong> output as Tesla charging since {at(session.started_at)}:
      <strong>{(session.output_kwh ?? 0).toFixed(2)} kWh</strong> so far.
    </p>
    <p class="hint">
      Ends when {session.rules?.length ? session.rules.map((r) => r.name || r.id).join(' or ') : 'you end it'} fires.
    </p>
    <button class="btn btn-ghost" type="button" disabled={busy} onclick={end}>End session now</button>
  {:else}
    <p class="hint">
      Plugged the car in? Start a session: it arms the rules you pick and counts the battery's output as Tesla charging until one of them fires. Then it disarms them.
    </p>
    <div class="ts-grid">
      <label class="auto-field">
        <span class="auto-label">Tesla is plugged into</span>
        <select bind:value={source}>
          {#each batteries as d (d.sn)}<option value={d.sn}>{d.name}</option>{/each}
          {#if isUnlisted(source, batteries)}<option value={source}>{source} (not found)</option>{/if}
        </select>
      </label>
      <fieldset class="auto-field">
        <legend class="auto-label">Rules to arm</legend>
        {#if !rules.length}
          <span class="hint">No step rules yet. Create one under Automation → Rules.</span>
        {/if}
        {#each rules as r (r.id)}
          <label class="ts-check">
            <input
              type="checkbox"
              checked={picked.includes(r.id)}
              onchange={() => (picked = picked.includes(r.id) ? picked.filter((x) => x !== r.id) : [...picked, r.id])}
            />
            {r.name || r.id}
          </label>
        {/each}
      </fieldset>
    </div>
    <button class="btn btn-primary" type="button" disabled={busy || !source} onclick={start}>Start Tesla session</button>
    {#if session?.ended_at}
      <p class="hint" style="margin-top:8px">
        Last session: {at(session.started_at)} – {at(session.ended_at)} · {(session.output_kwh ?? 0).toFixed(2)} kWh from {deviceName(session.source_sn)}
        · {session.end_reason}
      </p>
    {/if}
  {/if}
  {#if msg}<p class="hint" role="status">{msg}</p>{/if}
</section>
{/if}

<style>
  .ts-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 12px; margin-bottom: 12px; }
  .ts-check { display: flex; gap: 8px; align-items: center; font-size: 14px; }
  .ts-mini { padding-top: 12px; padding-bottom: 12px; }
  .ts-mini .card-header { margin-bottom: 6px; }
  .ts-mini h2 { font-size: 15px; }
  .ts-row { display: flex; flex-wrap: wrap; gap: 8px 12px; align-items: center; }
  .ts-row select { width: auto; min-width: 0; padding-top: 5px; padding-bottom: 5px; }
  .ts-small { font-size: 12.5px; margin: 6px 0 0; }
  .ts-row .ts-small { margin: 0; }
</style>
