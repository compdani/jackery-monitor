<script lang="ts">
  import type { Automation } from './state.svelte';

  let { a }: { a: Automation } = $props();
</script>

<section class="card device-card">
  <div class="card-header">
    <h2>AI insights</h2>
    {#if a.insights?.pending}
      <span class="alg-badge">{a.insights.pending}</span>
    {/if}
  </div>
  {#if a.insights?.status}
    <p class="hint" style="margin:6px 0 12px">{a.insights.status}</p>
  {/if}
  {#if a.insights?.suggestions?.length}
    <div class="alg-suggestions">
      {#each a.insights.suggestions as s, i (s.id ?? i)}
        <div class="alg-card" class:alg-anomaly={s.kind === 'anomaly'}>
          <div class="alg-card-head">
            <strong>{s.title || 'Suggestion'}</strong>
            {#if s.confidence}
              <span class="alg-conf alg-conf-{s.confidence}">{s.confidence}</span>
            {/if}
          </div>
          <p class="alg-reasoning">{s.summary || s.reasoning || ''}</p>
          <div class="alg-actions">
            <button
              class="btn btn-primary btn-small"
              type="button"
              disabled={a.busy || !s.id}
              onclick={() => a.applySuggestion(s)}
            >
              Apply
            </button>
            <button
              class="btn btn-ghost btn-small"
              type="button"
              disabled={a.busy || !s.id}
              onclick={() => a.dismissSuggestion(s)}
            >
              Dismiss
            </button>
          </div>
        </div>
      {/each}
    </div>
  {:else}
    <p class="empty-note">No pending suggestions.</p>
  {/if}
  <button
    class="btn btn-ghost"
    type="button"
    style="margin-top:14px"
    disabled={a.busy}
    onclick={a.loadInsights}
  >
    Refresh
  </button>
</section>
