<script lang="ts">
  import type { Automation } from './state.svelte';

  let { a }: { a: Automation } = $props();
</script>

<section class="card">
  <div class="card-header">
    <h2>Automation rules</h2>
    <span class="hint">{a.rules.length}</span>
  </div>
  {#if !a.rules.length}
    <p class="hint">No rules yet.</p>
  {:else}
    <ul style="list-style:none; padding:0; margin:0">
      {#each a.rules as rule (rule.id)}
        <li
          style="display:flex; gap:12px; align-items:flex-start; justify-content:space-between; padding:10px 0; border-bottom:1px solid var(--border-soft)"
        >
          <div>
            <strong>{rule.name || rule.id}</strong>
            <div class="hint">
              SOC {rule.operator || '?'} {rule.value ?? '?'}% →
              {(rule.action || '').toUpperCase()} · {rule.kasa_alias || rule.kasa_host || '—'}
              · last {a.fmtFired(rule.last_fired)}
              {#if rule.last_error} · err: {rule.last_error}{/if}
            </div>
          </div>
          <div style="display:flex; gap:6px; flex-wrap:wrap">
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={a.busy}
              onclick={() => a.toggleRule(rule)}
            >
              {rule.enabled === false ? 'Enable' : 'Disable'}
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={a.busy}
              onclick={() => a.showRuleHistory(rule)}
            >
              History
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={a.busy}
              onclick={() => a.deleteRule(rule)}
            >
              Delete
            </button>
          </div>
        </li>
      {/each}
    </ul>
  {/if}
</section>

<section class="card device-card">
  <div class="card-header">
    <h2>Create rule</h2>
  </div>
  <form onsubmit={a.createRule}>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">Name</span>
        <input type="text" bind:value={a.ruleName} placeholder="Optional" />
      </label>
      <label class="auto-field">
        <span class="auto-label">Device SN</span>
        <select bind:value={a.ruleSn} required>
          <option value="">— pick —</option>
          {#each a.jackeryDevices as d (d.device_id || d.device_sn)}
            <option value={d.device_sn || ''}>
              {d.name || d.model_name || d.device_sn}
            </option>
          {/each}
        </select>
      </label>
      <label class="auto-field">
        <span class="auto-label">Kasa host</span>
        <select bind:value={a.ruleHost} required>
          <option value="">— pick —</option>
          {#each a.kasa as d (d.host)}
            <option value={d.host}>{d.alias || d.host}</option>
          {/each}
        </select>
      </label>
      <label class="auto-field">
        <span class="auto-label">Threshold %</span>
        <input type="number" min="0" max="100" bind:value={a.ruleThreshold} required />
      </label>
      <label class="auto-field">
        <span class="auto-label">Direction</span>
        <select bind:value={a.ruleDirection}>
          <option value="below">below (SOC &lt;)</option>
          <option value="above">above (SOC &gt;)</option>
        </select>
      </label>
      <label class="auto-field">
        <span class="auto-label">Action</span>
        <select bind:value={a.ruleAction}>
          <option value="on">on</option>
          <option value="off">off</option>
        </select>
      </label>
    </div>
    <button class="btn btn-primary" type="submit" style="margin-top:12px" disabled={a.busy}>
      Create rule
    </button>
  </form>
  {#if a.ruleMsg}
    <p class="hint" style="margin-top:10px" role="status">{a.ruleMsg}</p>
  {/if}
</section>

{#if a.historyRuleId}
  <section class="card">
    <div class="card-header">
      <h2>Rule history</h2>
      <span class="hint">{a.historyRuleId}</span>
    </div>
    {#if !a.ruleFirings.length}
      <p class="hint">No firings in the last 30 days.</p>
    {:else}
      <ul style="list-style:none; padding:0; margin:0">
        {#each a.ruleFirings.slice(0, 30) as f, i (`f-${f.fired_at ?? i}`)}
          <li style="padding:6px 0; border-bottom:1px solid var(--border-soft)">
            <strong>{(f.action || '').toUpperCase()}</strong>
            <span class="hint">
              · {a.fmtFired(f.fired_at)}
              {#if f.soc_at_fire != null} · SOC {Math.round(f.soc_at_fire)}%{/if}
              {#if f.reason} · {f.reason}{/if}
            </span>
          </li>
        {/each}
      </ul>
    {/if}
  </section>
{/if}
