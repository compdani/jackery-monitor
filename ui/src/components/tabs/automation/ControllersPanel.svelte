<script lang="ts">
  import TeslaChargingCard from './TeslaChargingCard.svelte';
  import TeslaSessionCard from './TeslaSessionCard.svelte';
  import type { Automation } from './state.svelte';

  let { a }: { a: Automation } = $props();
</script>

<TeslaSessionCard />
<TeslaChargingCard />

<section class="card device-card">
  <div class="card-header">
    <h2>Smart charge</h2>
    <span class="hint">{a.scMode}</span>
  </div>
  <p class="hint" style="margin:6px 0 12px">
    Grid plug assist when forecast SOC won't last to sunrise.
  </p>
  {#if a.showScConflicts}
    <div class="conflict-banner" role="alert">
      <div class="conflict-banner-body">
        <strong>Conflicting battery rules detected.</strong>
        <p class="hint" style="margin:4px 0">{a.scConflictHint}</p>
        <ul class="conflict-list">
          {#each a.scConflicts as rule (rule.id)}
            <li>
              <strong>{rule.name || rule.id}</strong>
              {#if rule.operator != null || rule.value != null || rule.action}
                : SOC {rule.operator || '?'} {rule.value ?? '?'}% →
                {(rule.action || '').toUpperCase()}
              {/if}
            </li>
          {/each}
        </ul>
      </div>
      <div class="conflict-banner-actions">
        <button
          class="btn btn-warn"
          type="button"
          disabled={a.busy || a.scConflictsBusy}
          onclick={a.disableScConflicts}
        >
          {a.scConflictsBusy ? 'Disabling…' : 'Disable them'}
        </button>
        <button
          class="btn btn-ghost"
          type="button"
          disabled={a.busy || a.scConflictsBusy}
          onclick={a.ignoreScConflicts}
        >
          Ignore
        </button>
      </div>
    </div>
  {/if}
  <form onsubmit={a.saveSmart}>
    <div class="settings-row">
      <label class="settings-label" for="sc-mode">
        <span class="settings-label-text">Mode</span>
      </label>
      <div class="settings-control">
        <select id="sc-mode" class="device-select" bind:value={a.scMode}>
          <option value="off">off</option>
          <option value="test">test (no Kasa toggle)</option>
          <option value="active">active</option>
        </select>
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="sc-kasa">
        <span class="settings-label-text">Kasa plug</span>
      </label>
      <div class="settings-control">
        <select id="sc-kasa" class="device-select" bind:value={a.scKasaHost}>
          <option value="">— none —</option>
          {#each a.kasa as d (d.host)}
            <option value={d.host}>{d.alias || d.host} ({d.host.slice(-7)})</option>
          {/each}
        </select>
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="sc-target">
        <span class="settings-label-text">Target sunrise SOC %</span>
      </label>
      <div class="settings-control">
        <input
          id="sc-target"
          class="forecast-input"
          type="number"
          min="5"
          max="95"
          bind:value={a.scTargetSoc}
        />
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="sc-maxw">
        <span class="settings-label-text">Max charge W</span>
      </label>
      <div class="settings-control">
        <input
          id="sc-maxw"
          class="forecast-input"
          type="number"
          min="100"
          max="10000"
          bind:value={a.scMaxChargeW}
        />
      </div>
    </div>
    <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:12px">
      <button class="btn btn-primary" type="submit" disabled={a.busy}>Save</button>
      <button class="btn btn-ghost" type="button" disabled={a.busy} onclick={a.evaluateSmart}>
        Evaluate now
      </button>
      <button class="btn btn-ghost" type="button" disabled={a.busy} onclick={a.loadSmart}>
        Refresh status
      </button>
    </div>
  </form>
  <p class="hint" style="margin-top:10px" role="status">
    Status: {a.statusLine(a.scStatus)}
    {#if a.scMsg} · {a.scMsg}{/if}
  </p>
  {#if a.scHistory.length}
    <h3 style="margin:14px 0 8px; font-size:14px">Recent decisions</h3>
    <ul class="device-params-list" style="list-style:none; padding:0; margin:0">
      {#each a.scHistory as row, i (`sc-${row.decided_at ?? i}`)}
        <li style="padding:6px 0; border-bottom:1px solid var(--border-soft)">
          <strong>{row.action || '—'}</strong>
          <span class="hint">
            · {a.fmtFired(row.decided_at)} · {row.reason || ''}
          </span>
        </li>
      {/each}
    </ul>
  {/if}
</section>

<section class="card device-card">
  <div class="card-header">
    <h2>Excess diversion (solar charge)</h2>
    <span class="hint">{a.solMode}</span>
  </div>
  <form onsubmit={a.saveSolar}>
    <div class="settings-row">
      <label class="settings-label" for="sol-mode">
        <span class="settings-label-text">Mode</span>
      </label>
      <div class="settings-control">
        <select id="sol-mode" class="device-select" bind:value={a.solMode}>
          <option value="off">off</option>
          <option value="test">test (no Kasa toggle)</option>
          <option value="active">active</option>
        </select>
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="sol-kasa">
        <span class="settings-label-text">Kasa plug</span>
      </label>
      <div class="settings-control">
        <select id="sol-kasa" class="device-select" bind:value={a.solKasaHost}>
          <option value="">— none —</option>
          {#each a.kasa as d (d.host)}
            <option value={d.host}>{d.alias || d.host} ({d.host.slice(-7)})</option>
          {/each}
        </select>
      </div>
    </div>
    <div style="display:flex; gap:8px; flex-wrap:wrap; margin-top:12px">
      <button class="btn btn-primary" type="submit" disabled={a.busy}>Save</button>
      <button class="btn btn-ghost" type="button" disabled={a.busy} onclick={a.evaluateSolar}>
        Evaluate now
      </button>
      <button class="btn btn-ghost" type="button" disabled={a.busy} onclick={a.loadSolar}>
        Refresh status
      </button>
    </div>
  </form>
  <p class="hint" style="margin-top:10px" role="status">
    Status: {a.statusLine(a.solStatus)}
    {#if a.solMsg} · {a.solMsg}{/if}
  </p>
  {#if a.solHistory.length}
    <h3 style="margin:14px 0 8px; font-size:14px">Recent decisions</h3>
    <ul class="device-params-list" style="list-style:none; padding:0; margin:0">
      {#each a.solHistory as row, i (`sol-${row.decided_at ?? i}`)}
        <li style="padding:6px 0; border-bottom:1px solid var(--border-soft)">
          <strong>{row.action || '—'}</strong>
          <span class="hint">
            · {a.fmtFired(row.decided_at)} · {row.reason || ''}
          </span>
        </li>
      {/each}
    </ul>
  {/if}
</section>
