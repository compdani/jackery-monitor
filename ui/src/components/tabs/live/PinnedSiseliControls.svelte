<script lang="ts">
  import { onMount } from 'svelte';
  import SiseliControlField from '../../shared/SiseliControlField.svelte';
  import { apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { siseliPinnedControls, viewingSiseli } from '$lib/siseli';
  import type { SiseliControl } from '$lib/types';

  let siseliStatusText = $state('');
  // ---- Siseli / JJN chrome (mirrors vanilla applySiseliChrome) ----
  const isSiseli = $derived(viewingSiseli(live.status));
  const siseliPinned = $derived(
    siseliPinnedControls(live.status?.siseli_controls, live.status?.device_prefs?.live_controls),
  );

  async function writeSiseliSetting(key: string, value: number) {
    const deviceId = live.selectedDeviceId;
    if (!deviceId) return;
    siseliStatusText = 'saving…';
    try {
      const j = await apiPost<{ controls?: SiseliControl[] }>('/siseli/settings', {
        device_id: deviceId,
        key,
        value,
      });
      if (Array.isArray(j?.controls) && live.status) live.status.siseli_controls = j.controls;
      siseliStatusText = 'saved';
    } catch (err) {
      siseliStatusText = err instanceof Error ? err.message : 'save failed';
    }
  }

  onMount(() =>
    live.onDeviceChange(() => {
      siseliStatusText = '';
    }),
  );
</script>

{#if isSiseli && siseliPinned.length}
  <section id="siseli-controls-card" class="card">
    <div class="card-header">
      <h2>Inverter controls</h2>
      <span id="siseli-controls-status" class="hint">
        {siseliStatusText || `${siseliPinned.length} on Live`}
      </span>
    </div>
    <p class="hint" style="margin:6px 0 12px">
      Writes go to the Siseli portal (solar.siseli.com). Choose which controls show here in
      Device → Inverter controls.
    </p>
    <div id="siseli-controls-body" class="siseli-controls">
      {#each siseliPinned as c (c.canonical)}
        <SiseliControlField control={c} onwrite={(k, v) => void writeSiseliSetting(k, v)} />
      {/each}
    </div>
  </section>
{/if}
