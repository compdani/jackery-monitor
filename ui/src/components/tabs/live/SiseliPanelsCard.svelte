<script lang="ts">
  import { live } from '$lib/stores/live.svelte';
  import { fmt } from '$lib/format';

  const t = $derived(live.status?.telemetry ?? null);
  const siseliPanelW = $derived(
    t?.siseli_solar_w != null ? t.siseli_solar_w : (t?.solar_input_w ?? null),
  );
</script>

  <section class="card" id="siseli-panels-card">
    <div class="card-header"><h2>Solar panels</h2></div>
    <div class="kpi-row panels">
      <div>
        <div class="kpi-value"><span>{fmt(siseliPanelW, 0)}</span><small>W</small></div>
        <div class="kpi-sub">power</div>
      </div>
      <div>
        <div class="kpi-value"><span>{fmt(t?.pv_voltage_v, 1)}</span><small>V</small></div>
        <div class="kpi-sub">voltage</div>
      </div>
      <div>
        <div class="kpi-value"><span>{fmt(t?.pv_current_a, 2)}</span><small>A</small></div>
        <div class="kpi-sub">current</div>
      </div>
    </div>
  </section>
