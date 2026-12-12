<script lang="ts">
  import { apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { fmt } from '$lib/format';
  import { coefficientSubtitle, loadSubtitle } from './summary';
  import type { ForecastPayload } from './types';

  type Props = {
    forecast: ForecastPayload;
    busy?: boolean;
    /** Reloads the forecast after the coefficient is reset. */
    onreload: () => Promise<void>;
  };
  let { forecast, busy = $bindable(false), onreload }: Props = $props();

  let coeffMsg = $state('');
  const coeffDisplay = $derived(
    forecast?.solar_coefficient != null && Number.isFinite(forecast.solar_coefficient)
      ? fmt(forecast.solar_coefficient, 2)
      : '—',
  );
  const coeffSub = $derived(coefficientSubtitle(forecast));
  const loadSub = $derived(loadSubtitle(forecast));

  async function resetCoefficient() {
    const sn = live.activeDeviceSn();
    if (!sn) {
      coeffMsg = 'No device selected';
      return;
    }
    busy = true;
    coeffMsg = 'Resetting coefficient…';
    try {
      // Clear stored param and re-resolve from history (same as Device tab Refit).
      const j = await apiPost<{ value?: number; source?: string; n_samples?: number }>(
        '/devices/params/refit',
        { device_sn: sn, key: 'solar_coefficient' },
      );
      coeffMsg =
        j.value != null
          ? `Reset · k=${fmt(j.value, 2)} (${j.source || 'fit'}, ${j.n_samples ?? 0} samples)`
          : 'Coefficient cleared — reloading forecast…';
      await onreload();
    } catch (err) {
      coeffMsg = err instanceof Error ? err.message : 'Reset failed';
    } finally {
      busy = false;
    }
  }
</script>

<div class="grid forecast-stats-grid" id="forecast-stats">
  <section class="card">
    <div class="card-eyebrow"><span>Battery capacity</span></div>
    <div class="kpi-value"><span>{forecast.capacity_wh != null ? Math.round(forecast.capacity_wh).toLocaleString() : '—'}</span><small>Wh</small></div>
  </section>
  <section class="card">
    <div class="card-header" style="margin-bottom:8px">
      <div class="card-eyebrow" style="margin:0"><span>Solar coefficient (W per W/m²)</span></div>
      <button
        class="btn btn-ghost btn-tiny"
        type="button"
        disabled={busy || !live.activeDeviceSn()}
        onclick={resetCoefficient}
      >
        Reset
      </button>
    </div>
    <div class="kpi-value"><span>{coeffDisplay}</span></div>
    <div class="kpi-sub">{coeffSub}</div>
    {#if forecast.charge_ceiling_pct != null && Number.isFinite(forecast.charge_ceiling_pct)}
      <div class="kpi-sub">Charge ceiling {Math.round(forecast.charge_ceiling_pct)}%</div>
    {/if}
    {#if coeffMsg}<p class="hint" role="status">{coeffMsg}</p>{/if}
  </section>
  <section class="card">
    <div class="card-eyebrow"><span>Avg load</span></div>
    <div class="kpi-value"><span>{fmt(forecast.overall_load_w)}</span><small>W</small></div>
    <div class="kpi-sub">{loadSub}</div>
  </section>
</div>
