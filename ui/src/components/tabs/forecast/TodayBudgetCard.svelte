<script lang="ts">
  import { buildBudget } from './summary';
  import type { ForecastPayload } from './types';

  let { forecast }: { forecast: ForecastPayload | null } = $props();

  const budget = $derived(buildBudget(forecast));
</script>

<section class="card" id="today-budget-card">
  <div class="card-header">
    <h2>Today's energy budget</h2>
    {#if budget && !('afterSunset' in budget) && Number.isFinite(budget.socStart) && Number.isFinite(budget.socEnd)}
      <span class="hint">
        {Math.round(budget.socStart)} → {Math.round(budget.socEnd)}% · {budget.solarKwh.toFixed(1)} kWh solar
      </span>
    {/if}
  </div>
  {#if !budget}
    <p class="hint">No daylight window in the forecast yet.</p>
  {:else if 'afterSunset' in budget}
    <p class="hint">After sunset — open tomorrow.</p>
  {:else}
    <div class="kpi-row auto">
      <div>
        <div class="kpi-value"><span>{budget.solarKwh.toFixed(1)}</span><small>kWh</small></div>
        <div class="kpi-sub">solar · {budget.hours} h, peak {Math.round(budget.peakSolar)}&nbsp;W</div>
      </div>
      <div>
        <div class="kpi-value"><span>{budget.loadKwh.toFixed(1)}</span><small>kWh</small></div>
        <div class="kpi-sub">
          load{budget.hours ? ` · avg ${Math.round((budget.loadKwh * 1000) / budget.hours)} W` : ''}
        </div>
      </div>
      <div>
        <div class="kpi-value">
          <span>
            {#if Number.isFinite(budget.socStart) && Number.isFinite(budget.socEnd)}
              {Math.round(budget.socStart)}→{Math.round(budget.socEnd)}
            {:else}
              —
            {/if}
          </span><small>%</small>
        </div>
        <div class="kpi-sub">
          {#if budget.netKwh != null}
            battery · net {budget.netKwh.toFixed(1)} kWh{budget.lossKwh != null
              ? ` · loss ${budget.lossKwh.toFixed(1)}`
              : ''}
          {:else}
            start → end SOC
          {/if}
        </div>
      </div>
    </div>
  {/if}
</section>
