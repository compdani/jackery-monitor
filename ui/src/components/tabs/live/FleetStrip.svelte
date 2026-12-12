<script lang="ts">
  import { live } from '$lib/stores/live.svelte';
  import type { FleetDevice } from '$lib/types';

  const showFleet = $derived(live.fleet.length >= 2);
  const selectedId = $derived(live.selectedDeviceId);

  function fleetStatus(d: FleetDevice) {
    const bs = d.battery_status;
    if (bs === 1) return { cls: 'charging', text: 'charging' };
    if (bs === 2) return { cls: 'discharging', text: 'discharging' };
    if (bs === 0) return { cls: 'idle', text: 'idle' };
    const net = (d.solar_w || 0) + (d.ac_input_w || 0) - (d.output_w || 0);
    if (net > 25) return { cls: 'charging', text: 'charging' };
    if (net < -25) return { cls: 'discharging', text: 'discharging' };
    return { cls: 'idle', text: 'idle' };
  }

  const watts = (w?: number | null) => `${Math.round(w || 0).toLocaleString()} W`;
</script>

{#if showFleet}
  <div class="fleet-strip">
    {#each live.fleet as d (d.device_id)}
      {@const st = fleetStatus(d)}
      {@const selected = String(d.device_id) === String(selectedId)}
      {@const socN = d.soc_pct != null && Number.isFinite(d.soc_pct) ? Math.round(d.soc_pct) : null}
      <button
        type="button"
        class="fleet-card {st.cls}"
        class:is-selected={selected}
        aria-pressed={selected}
        onclick={() => live.selectViewDevice(d.device_id)}
      >
        <div class="fleet-card-top">
          <span class="fleet-name">
            {d.name || d.model_name || d.device_sn || d.device_id}
            {#if d.source === 'siseli'}<span class="fleet-source">inverter</span>
            {:else if d.source === 'ecoflow'}<span class="fleet-source">ecoflow</span>{/if}
          </span>
          <span class="fleet-badge {st.cls}">{st.text}</span>
        </div>
        <div class="fleet-soc">
          <span class="fleet-soc-n">{socN ?? '—'}</span><small>%</small>
        </div>
        <div class="fleet-bar">
          <span class="fleet-bar-fill" style="width:{socN != null ? socN : 0}%"></span>
        </div>
        <div class="fleet-meta">
          <span class="fleet-watts">Solar {watts(d.solar_w)} · Load {watts(d.output_w)}</span>
          {#if (d.pack_count ?? 0) > 0}
            <span class="fleet-packs">+{d.pack_count} pack{d.pack_count === 1 ? '' : 's'}</span>
          {/if}
        </div>
      </button>
    {/each}
  </div>
{/if}
