<script lang="ts">
  import { scrollFade } from '$lib/actions/scrollFade';
  import { onMount } from 'svelte';
  import { api } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { fmt } from '$lib/format';
  import { deviceQ } from './deviceQuery';
  import {
    ACC_BUCKETS,
    type AccuracyDisplayRow,
    type AccuracySample,
    type AccuracySummary,
  } from './types';

  let { busy = false }: { busy?: boolean } = $props();

  let accuracySamples = $state.raw<AccuracySample[]>([]);
  let accuracySummary = $state.raw<AccuracySummary>({});
  let accuracyShowLongLeads = $state(false);
  let accuracyMsg = $state('');

  const accuracyDisplayRows = $derived.by((): AccuracyDisplayRow[] => {
    let rows = accuracySamples;
    if (!accuracyShowLongLeads) {
      rows = rows.filter((s) => (s.lead_time_h ?? Infinity) <= 24);
    }
    const sliced = rows.slice(0, 40);
    return sliced.map((s, i) => ({
      ...s,
      groupStart: i === 0 || s.target !== sliced[i - 1]?.target,
    }));
  });
  const accuracyBucketTiles = $derived.by(() =>
    ACC_BUCKETS.map((key) => {
      const b = accuracySummary[key];
      return {
        key,
        mae: b?.mae,
        bias_pp: b?.bias_pp,
        n: b?.n ?? 0,
      };
    }),
  );

  function accuracySummaryHasData(summary: AccuracySummary | undefined): boolean {
    if (!summary) return false;
    return Object.values(summary).some((b) => (b?.n ?? 0) > 0);
  }

  async function loadAccuracy() {
    try {
      const j = await api<{
        samples?: AccuracySample[];
        summary?: AccuracySummary;
        summary_post_fix?: AccuracySummary;
        cutoff_ts?: number;
      }>(`/forecast/accuracy${deviceQ()}`);
      // Prefer post-fix buckets when they have samples; else full summary.
      // Response also includes cutoff_ts (FORECASTER_BREAKING_CHANGE_TS).
      const postFix = j.summary_post_fix || {};
      accuracySummary = accuracySummaryHasData(postFix) ? postFix : j.summary || {};
      accuracySamples = (j.samples || [])
        .filter((s) => s.actual_soc != null)
        .sort((a, b) => {
          const td = (b.target ?? 0) - (a.target ?? 0);
          if (td !== 0) return td;
          return (a.lead_time_h ?? 0) - (b.lead_time_h ?? 0);
        })
        .slice(0, 200);
      accuracyMsg = '';
    } catch (err) {
      accuracySamples = [];
      accuracySummary = {};
      accuracyMsg = err instanceof Error ? err.message : 'Accuracy load failed';
    }
  }

  function errCls(err: number) {
    const abs = Math.abs(err);
    if (abs <= 3) return 'acc-err-good';
    if (abs <= 8) return 'acc-err-warn';
    return 'acc-err-bad';
  }

  function fmtAccTs(ts: number | undefined | null): string {
    if (ts == null) return '—';
    return new Date(ts * 1000).toLocaleString([], {
      month: 'short',
      day: 'numeric',
      hour: '2-digit',
      minute: '2-digit',
    });
  }

  function fmtBias(bias: number | undefined): string {
    if (bias == null || !Number.isFinite(bias)) return '—';
    return (bias > 0 ? '+' : '') + bias.toFixed(1);
  }

  onMount(() => {
    void loadAccuracy();
    return live.onDeviceChange(() => void loadAccuracy());
  });
</script>

<section class="card">
  <div class="card-header">
    <h2>Forecast accuracy</h2>
    <button class="btn btn-ghost btn-tiny" type="button" disabled={busy} onclick={loadAccuracy}>
      Refresh
    </button>
  </div>
  {#if accuracyMsg}
    <p class="hint">{accuracyMsg}</p>
  {/if}
  {#if !accuracySamples.length}
    <p class="hint">No predicted-vs-actual rows yet.</p>
  {:else}
    <p class="hint" style="margin:0 0 10px">
      Same target can appear many times — each row is a forecast made earlier (Lead h). Short
      leads should track Actual; large +errors on long leads mean the model expected more
      charging than happened.
    </p>
    {#if accuracyBucketTiles.some((t) => t.n > 0)}
      <div class="acc-bucket-strip" aria-label="Accuracy by lead-time bucket">
        {#each accuracyBucketTiles as t (t.key)}
          <div class="acc-summary-tile">
            <div class="acc-summary-label">{t.key}</div>
            <div class="acc-summary-value">
              {#if t.mae != null}
                {t.mae.toFixed(1)}<small>MAE</small>
              {:else}
                —
              {/if}
            </div>
            <div class="acc-summary-sub">
              bias {fmtBias(t.bias_pp)} · n={t.n}
            </div>
          </div>
        {/each}
      </div>
    {/if}
    <label class="hint" style="display:flex; gap:6px; align-items:center; margin:0 0 10px">
      <input type="checkbox" bind:checked={accuracyShowLongLeads} />
      Show longer leads (&gt;24h)
    </label>
    <div {@attach scrollFade} class="table-scroll" style="max-height:320px">
      <table class="acc-table">
        <thead>
          <tr>
            <th>Target</th>
            <th>Made</th>
            <th class="num">Lead h</th>
            <th class="num">Predicted</th>
            <th class="num">Actual</th>
            <th class="num">Error</th>
          </tr>
        </thead>
        <tbody>
          {#each accuracyDisplayRows as s, i (`${s.target ?? i}-${s.made_at ?? 0}-${s.lead_time_h ?? 0}-${i}`)}
            {@const err =
              s.predicted_soc != null && s.actual_soc != null
                ? s.predicted_soc - s.actual_soc
                : null}
            <tr class:acc-group-start={s.groupStart}>
              <td>{fmtAccTs(s.target)}</td>
              <td>{fmtAccTs(s.made_at)}</td>
              <td class="num">{s.lead_time_h != null ? fmt(s.lead_time_h, 1) : '—'}</td>
              <td class="num">{s.predicted_soc != null ? `${Math.round(s.predicted_soc)}%` : '—'}</td>
              <td class="num">{s.actual_soc != null ? `${Math.round(s.actual_soc)}%` : '—'}</td>
              <td class="num {err != null ? errCls(err) : 'acc-missing'}">
                {#if err != null}
                  {(err > 0 ? '+' : '') + err.toFixed(1)}
                {:else}
                  —
                {/if}
              </td>
            </tr>
          {:else}
            <tr>
              <td colspan="6">
                No rows at ≤24h — enable “Show longer leads” to see farther forecasts.
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
</section>
