<script lang="ts">
  import { api, apiPost } from '$lib/api';
  import { collapsible } from '$lib/actions/collapsible';
  import type { DeviceParam } from '$lib/types';

  let {
    activeSn,
    onCapacityChange,
  }: {
    activeSn: string;
    onCapacityChange: () => Promise<void>;
  } = $props();

  let busy = $state(false);
  let params = $state.raw<DeviceParam[]>([]);
  let paramDrafts = $state<Record<string, string>>({});
  let paramsMsg = $state('');

  async function loadParams() {
    if (!activeSn) {
      params = [];
      paramDrafts = {};
      return;
    }
    try {
      const j = await api<{ params?: DeviceParam[] }>(
        `/devices/params?device_sn=${encodeURIComponent(activeSn)}`,
      );
      params = j.params || [];
      paramDrafts = Object.fromEntries(
        params.map((p) => [p.key, p.value == null ? '' : String(shown(p.value))]),
      );
      paramsMsg = '';
    } catch (err) {
      params = [];
      paramDrafts = {};
      paramsMsg = err instanceof Error ? err.message : 'Params load failed';
    }
  }

  // Reload whenever the viewed device (activeSn) changes, including first mount.
  $effect(() => {
    void activeSn;
    void loadParams();
  });

  async function refitParam(key: string) {
    if (!activeSn) return;
    busy = true;
    paramsMsg = `Refitting ${key}…`;
    try {
      await apiPost('/devices/params/refit', { device_sn: activeSn, key });
      paramsMsg = `Refit ${key} done.`;
      await loadParams();
    } catch (err) {
      paramsMsg = err instanceof Error ? err.message : 'Refit failed';
    } finally {
      busy = false;
    }
  }

  /** Fitted values carry 15 digits; show four decimals so they fit the field. */
  const shown = (v: number) => Number(Number(v).toFixed(4));

  async function saveParam(key: string) {
    if (!activeSn) return;
    let value = parseFloat(String(paramDrafts[key] ?? ''));
    // An untouched field saves the full-precision value, not the rounded one.
    const current = params.find((p) => p.key === key)?.value;
    if (current != null && value === shown(current)) value = Number(current);
    if (!Number.isFinite(value)) {
      paramsMsg = 'Enter a valid number.';
      return;
    }
    busy = true;
    paramsMsg = `Saving ${key}…`;
    try {
      await apiPost('/devices/params', { device_sn: activeSn, key, value });
      if (key === 'battery_capacity_wh') {
        await apiPost('/devices/capacity', { device_sn: activeSn, capacity_wh: value });
      }
      paramsMsg = `Saved ${key}.`;
      await loadParams();
      if (key === 'battery_capacity_wh') await onCapacityChange();
    } catch (err) {
      paramsMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function resetParam(key: string) {
    if (!activeSn) return;
    busy = true;
    paramsMsg = `Clearing ${key}…`;
    try {
      await apiPost('/devices/params', { device_sn: activeSn, key, value: null });
      if (key === 'battery_capacity_wh') {
        await apiPost('/devices/capacity', { device_sn: activeSn, capacity_wh: null });
      }
      paramsMsg = `Cleared ${key}.`;
      await loadParams();
      if (key === 'battery_capacity_wh') await onCapacityChange();
    } catch (err) {
      paramsMsg = err instanceof Error ? err.message : 'Reset failed';
    } finally {
      busy = false;
    }
  }
</script>

<section class="card device-card" use:collapsible={{ key: 'learned-parameters', collapsed: true }}>
  <div class="card-header">
    <h2>Learned parameters</h2>
    <button class="btn btn-ghost btn-tiny" type="button" disabled={busy} onclick={loadParams}>
      Refresh
    </button>
  </div>
  {#if paramsMsg}
    <p class="hint" role="status">{paramsMsg}</p>
  {/if}
  {#if !params.length}
    <p class="hint">No resolved parameters for this device.</p>
  {:else}
    <ul class="device-params-list" style="list-style:none; padding:0; margin:0">
      {#each params as p (p.key)}
        <li
          style="display:flex; gap:10px; align-items:flex-start; justify-content:space-between; flex-wrap:wrap; padding:8px 0; border-bottom:1px solid var(--border-soft)"
        >
          <div style="flex:1; min-width:180px">
            <strong>{p.label || p.key}</strong>
            <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap; margin-top:4px">
              <input
                class="device-select"
                type="number"
                step="any"
                style="width:120px"
                disabled={busy}
                aria-label={`Value for ${p.label || p.key}`}
                bind:value={paramDrafts[p.key]}
              />
              {#if p.unit}<small class="hint">{p.unit}</small>{/if}
              <span class="hint">
                {p.source || '—'}
                {#if p.n_samples} · n={p.n_samples}{/if}
              </span>
            </div>
          </div>
          <div style="display:flex; gap:6px; flex-wrap:wrap">
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => saveParam(p.key)}
            >
              Save
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => refitParam(p.key)}
            >
              Refit
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => resetParam(p.key)}
            >
              Reset
            </button>
          </div>
        </li>
      {/each}
    </ul>
  {/if}
</section>
