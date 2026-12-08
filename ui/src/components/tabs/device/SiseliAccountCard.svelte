<script lang="ts">
  import { onMount } from 'svelte';
  import type { ReloadSignal } from '$lib/reloadSignal';
  import { api, apiPost } from '$lib/api';
  import { collapsible } from '$lib/actions/collapsible';

  /** `reload` fires when the viewed device changes. */
  let { reload }: { reload: ReloadSignal } = $props();

  let siseliUser = $state('');
  let siseliPass = $state('');
  let siseliStation = $state('');
  let siseliTz = $state('');
  let siseliStatus = $state('—');
  let siseliMsg = $state('');
  let busy = $state(false);

  async function loadSiseli() {
    try {
      const j = await api<{
        has_credentials?: boolean;
        user_id?: string;
        station_id?: string;
        time_zone?: string;
      }>('/siseli/credentials');
      siseliStatus = j.has_credentials
        ? `saved${j.user_id ? ` · ${j.user_id}` : ''}${j.station_id ? ` · station ${j.station_id}` : ''}`
        : 'no credentials';
      if (j.user_id) siseliUser = j.user_id;
      if (j.station_id) siseliStation = j.station_id;
      if (j.time_zone) siseliTz = j.time_zone;
    } catch (err) {
      siseliStatus = err instanceof Error ? err.message : 'unavailable';
    }
  }

  onMount(() => {
    void loadSiseli();
    return reload.subscribe(() => void loadSiseli());
  });

  async function saveSiseli(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    siseliMsg = 'Saving…';
    try {
      await apiPost('/siseli/credentials', {
        user_id: siseliUser.trim(),
        password: siseliPass,
        station_id: siseliStation.trim(),
        time_zone: siseliTz.trim() || undefined,
      });
      siseliPass = '';
      siseliMsg = 'Siseli credentials saved.';
      await loadSiseli();
    } catch (err) {
      siseliMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }
</script>

<section class="card device-card" use:collapsible={{ key: 'siseli-account', collapsed: true }}>
  <div class="card-header">
    <h2>Siseli account</h2>
    <span class="hint">{siseliStatus}</span>
  </div>
  <form onsubmit={saveSiseli}>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">User ID</span>
        <input type="text" bind:value={siseliUser} required />
      </label>
      <label class="auto-field">
        <span class="auto-label">Password</span>
        <input type="password" bind:value={siseliPass} autocomplete="current-password" />
      </label>
      <label class="auto-field">
        <span class="auto-label">Station ID</span>
        <input type="text" bind:value={siseliStation} required />
      </label>
      <label class="auto-field">
        <span class="auto-label">Timezone</span>
        <input type="text" bind:value={siseliTz} placeholder="e.g. America/Los_Angeles" />
      </label>
    </div>
    <button class="btn btn-primary" type="submit" style="margin-top:12px" disabled={busy}>
      Save Siseli credentials
    </button>
  </form>
  {#if siseliMsg}
    <p class="hint" style="margin-top:10px" role="status">{siseliMsg}</p>
  {/if}
</section>
