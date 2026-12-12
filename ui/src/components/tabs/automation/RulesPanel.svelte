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
              {#if rule.once}<span class="once-badge">{rule.enabled === false ? 'one-time · disarmed' : 'one-time · armed'}</span>{/if}
              {rule.actions?.length ? ruleSummary(rule) : legacySummary(rule)}
              · last {a.fmtFired(rule.last_fired)}
              {#if rule.cooldown_s} · cooldown {rule.cooldown_s}s{/if}
              {#if rule.last_error} · err: {rule.last_error}{/if}
            </div>
          </div>
          <div style="display:flex; gap:6px; flex-wrap:wrap">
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
      <ul style="list-style:none; padding:0; margin:0">
        {#each a.ruleFirings.slice(0, 40) as f, i (i)}
          <li style="padding:6px 0; border-bottom:1px solid var(--border-soft)">
            {#if f.step}
              <span class="hint">step {f.step}/{f.steps}</span>
              <strong>{f.action}</strong>
              <span class="hint">
                · {a.fmtFired(f.fired_at)} · {f.executed ? 'done' : `failed: ${f.error || 'error'}`}
              </span>
            {:else if f.trigger === 'conditions'}
              <strong>Fired</strong>
              <span class="hint">· {a.fmtFired(f.fired_at)} · {f.reason}</span>
            {:else}
              <strong>{(f.action || '').toUpperCase()}</strong>
              <span class="hint">
                · {a.fmtFired(f.fired_at)}
                {#if f.soc_at_fire != null} · SOC {Math.round(f.soc_at_fire)}%{/if}
                {#if f.reason} · {f.reason}{/if}
              </span>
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


<style>
  .once-badge { font-size: 11px; border: 1px solid var(--border); border-radius: 999px; padding: 1px 6px; margin-right: 4px; }
</style>
