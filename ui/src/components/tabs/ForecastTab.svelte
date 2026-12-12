<script lang="ts">
  import ChartLegend from '../shared/ChartLegend.svelte';
  import { onMount } from 'svelte';
  import { api } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { fmt } from '$lib/format';
  import { attachCanvasChart, drawForecastChart } from '$lib/charts/canvas';
  import AccuracyCard from './forecast/AccuracyCard.svelte';
  import ForecastKpis from './forecast/ForecastKpis.svelte';
  import LoadScheduleCard from './forecast/LoadScheduleCard.svelte';
  import LocationCards from './forecast/LocationCards.svelte';
  import SolarArrayCard from './forecast/SolarArrayCard.svelte';
  import TodayBudgetCard from './forecast/TodayBudgetCard.svelte';
  import { deviceQ } from './forecast/deviceQuery';
  import { buildDayTiles } from './forecast/summary';
  import type { ForecastPayload } from './forecast/types';

  // Each card owns its own data and reloads it on device change; this parent
  // owns the forecast payload (chart + day tiles) and the shared busy flag.
  let forecast = $state.raw<ForecastPayload | null>(null);
  let loadingForecast = $state(true);
  let forecastRequest = 0;
  let msg = $state('');
  let busy = $state(false);

  const dayTiles = $derived(buildDayTiles(forecast));

  const renderForecastChart = (data: ForecastPayload | null, canvas: HTMLCanvasElement) => {
    drawForecastChart(data || { forecast: [] }, canvas);
  };

  async function loadForecast() {
    const request = ++forecastRequest;
    const query = deviceQ();
    const path = `/forecast${query}`;
    loadingForecast = true;
    try {
      const initial = await api<ForecastPayload>(`${path}${query ? '&' : '?'}preview=1`);
      if (request !== forecastRequest) return;
      forecast = initial;
      loadingForecast = false;
      if (initial.ready && initial.forecast_solar?.pending) {
        const updated = await api<ForecastPayload>(path);
        if (request === forecastRequest && updated.ready) forecast = updated;
      }
    } catch (err) {
      if (request === forecastRequest) msg = err instanceof Error ? err.message : 'Forecast failed';
    } finally {
      if (request === forecastRequest) loadingForecast = false;
    }
  }

  onMount(() => {
    void loadForecast();
    const unsubscribe = live.onDeviceChange(() => void loadForecast());
    return () => {
      forecastRequest++;
      unsubscribe();
    };
  });
</script>

<section class="tab-panel">
  <LocationCards bind:busy bind:msg onsaved={loadForecast} />

  <section class="card">
    <div class="card-header">
      <h2>Forecast</h2>
      <span class="hint">
        {#if loadingForecast && !forecast}
          Loading…
        {:else if forecast?.ready === false}
          {forecast.reason || 'calibrating'}
        {:else if forecast?.fit?.r2 != null}
          R² {fmt(forecast.fit.r2, 2)} · {forecast.fit.samples ?? '—'} samples
        {/if}
      </span>
    </div>
    {#if msg}
      <p class="hint" role="status">{msg}</p>
    {/if}

    <ChartLegend
      chart="forecast"
      items={[
        { key: 'soc', label: 'Battery %', swatch: 'lg-bat' },
        { key: 'solar', label: 'Solar', swatch: 'lg-in' },
        { key: 'load', label: 'Load', swatch: 'lg-out' },
      ]}
    />
    <canvas
      id="chart-forecast"
      class="chart chart-tall"
      aria-label="Forecast chart"
      {@attach attachCanvasChart(renderForecastChart, forecast)}
    ></canvas>

    {#if dayTiles.length}
      <div class="forecast-day-strip" style="margin-top:14px">
        {#each dayTiles as d (d.key)}
          <div class="forecast-day-tile {d.cls}">
            <span class="fdt-label">{d.label}</span>
            <div class="fdt-soc">
              {#if Number.isFinite(d.startSoc) && Number.isFinite(d.endSoc)}
                <span>{Math.round(d.startSoc)}<small>%</small></span>
                <span class="fdt-arrow">→</span>
                <span>{Math.round(d.endSoc)}<small>%</small></span>
              {:else}
                —
              {/if}
            </div>
            <span class="fdt-solar">{d.solarKwh.toFixed(1)} kWh solar</span>
            {#if d.depleted}
              <span class="fdt-warn">depleted</span>
            {:else if d.showLow}
              <span class="fdt-warn">low {Math.round(d.minSoc)}%</span>
            {/if}
          </div>
        {/each}
      </div>
    {/if}
  </section>

  {#if forecast}
    <ForecastKpis {forecast} bind:busy onreload={loadForecast} />
  {/if}

  <TodayBudgetCard {forecast} />

  <AccuracyCard {busy} />

  <SolarArrayCard bind:busy onchanged={loadForecast} />

  <LoadScheduleCard bind:busy onchanged={loadForecast} />
</section>
