<script lang="ts">
  import { apiPost } from '$lib/api';
  import RuleBuilder from './RuleBuilder.svelte';
  import { deviceName, ruleSummary } from './fleet';
  import type { Automation } from './state.svelte';
  import type { Rule } from './types';

  let { a }: { a: Automation } = $props();
  let editing = $state<Rule | null>(null);
  let runMsg = $state('');

  async function runNow(rule: Rule) {
    if (!confirm(`Run “${rule.name || rule.id}” now? Its steps run even if the conditions are not met.`)) return;
    try {
      await apiPost(`/automation/rules/${encodeURIComponent(rule.id)}/run`);
      runMsg = `Started “${rule.name || rule.id}”. Steps appear in History.`;
    } catch (err) {
      runMsg = err instanceof Error ? err.message : 'Run failed';
    }
  }

  function legacySummary(rule: Rule) {
    return `When ${deviceName(rule.jackery_device_sn)} SOC ${rule.operator || '?'} ${rule.value ?? '?'}% → plug ${rule.kasa_alias || rule.kasa_host || '—'} ${(rule.action || '').toUpperCase()}`;
  }
</script>

<section class="card">
  <div class="card-header">
    <h2>Automation rules</h2>
    <span class="hint">{a.rules.length}</span>
  </div>
  {#if !a.rules.length}
    <p class="empty-note">No rules yet. Create one below.</p>
  {:else}
    <ul class="auto-rules">
      {#each a.rules as rule (rule.id)}
        <li class="auto-rule" class:disabled={rule.enabled === false}>
          <div>
            <div class="ar-title">
              {rule.name || rule.id}
              {#if rule.once}
                <span class="ev-tag" class:on={rule.enabled !== false}>{rule.enabled === false ? 'one-time · disarmed' : 'one-time · armed'}</span>
              {:else if rule.enabled === false}
                <span class="ev-tag">off</span>
              {/if}
            </div>
            <div class="ar-cond">{rule.actions?.length ? ruleSummary(rule) : legacySummary(rule)}</div>
            <div class="ar-meta">
              Last fired: {a.fmtFired(rule.last_fired)}{rule.cooldown_s ? ` · cooldown ${rule.cooldown_s} s` : ''}
            </div>
            {#if rule.last_error}<div class="ar-meta err">Error: {rule.last_error}</div>{/if}
          </div>
          <div class="auto-rule-actions">
            <button class="btn btn-ghost btn-tiny" type="button" disabled={a.busy} onclick={() => (editing = rule)}>
              Edit
            </button>
            {#if rule.actions?.length}
              <button class="btn btn-ghost btn-tiny" type="button" disabled={a.busy} onclick={() => runNow(rule)}>
                Run now
              </button>
            {/if}
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={a.busy}
              onclick={() => a.toggleRule(rule)}
            >
              {rule.once ? (rule.enabled === false ? 'Arm' : 'Disarm') : rule.enabled === false ? 'Enable' : 'Disable'}
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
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

{#if a.historyRuleId}
  <section class="card">
    <div class="card-header">
      <h2>Rule history</h2>
      <span class="hint">{a.rules.find((r) => r.id === a.historyRuleId)?.name || a.historyRuleId}</span>
      <button class="btn btn-ghost btn-tiny" type="button" onclick={() => (a.historyRuleId = null)}>Close</button>
    </div>
    {#if a.historyLoading}
      <p class="hint">Loading…</p>
    {:else if !a.ruleFirings.length}
      <p class="hint">No firings in the last 30 days.</p>
    {:else}
      <ul class="event-list">
        {#each a.ruleFirings.slice(0, 40) as f, i (i)}
          <li>
            <span class="ev-when">{a.fmtFired(f.fired_at)}</span>
            {#if f.step}
              <span class="ev-tag" class:err={!f.executed} class:on={f.executed}>{f.executed ? 'done' : 'failed'}</span>
              <span class="ev-text">Step {f.step}/{f.steps}: {f.action}{f.executed ? '' : ` — ${f.error || 'error'}`}</span>
            {:else if f.trigger === 'conditions'}
              <span class="ev-tag on">fired</span>
              <span class="ev-text">{f.reason}</span>
            {:else}
              <span class="ev-tag">{f.action || 'fired'}</span>
              <span class="ev-text">{[f.soc_at_fire != null ? `SOC ${Math.round(f.soc_at_fire)}%` : '', f.reason].filter(Boolean).join(' · ')}</span>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </section>
{/if}

{#if runMsg}
  <p class="hint" role="status">{runMsg}</p>
{/if}

{#key editing?.id ?? 'new'}
  <RuleBuilder
    kasa={a.kasa}
    {editing}
    onsaved={() => {
      editing = null;
      a.reloadRules();
    }}
    oncancel={() => (editing = null)}
  />
{/key}

