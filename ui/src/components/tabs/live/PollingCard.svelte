<script lang="ts">
  import { apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';

  let pauseSeconds = $state('600');
  let pauseBusy = $state(false);
  const pauseUntil = $derived(live.status?.cloud?.pause_until ?? null);
  const isPaused = $derived(pauseUntil != null && Number(pauseUntil) > Date.now() / 1000);
  const pauseRemaining = $derived(live.status?.cloud?.pause_remaining_s ?? null);

  async function togglePause() {
    pauseBusy = true;
    try {
      if (isPaused) await apiPost('/resume_polling');
      else await apiPost('/pause_polling', { seconds: parseInt(pauseSeconds, 10) || 600 });
      await live.refreshStatus();
    } catch (err) {
      live.showAlert(err instanceof Error ? err.message : 'Pause toggle failed');
    } finally {
      pauseBusy = false;
    }
  }
</script>

<section class="card">
  <div class="card-header">
    <h2>Polling</h2>
    <span class="hint">
      {#if isPaused}
        paused{#if pauseRemaining != null} — {Math.max(0, Math.round(pauseRemaining))}s left{/if}
      {:else}
        live
      {/if}
    </span>
  </div>
  <div style="display:flex; gap:8px; align-items:center; flex-wrap:wrap">
    <select class="device-select" bind:value={pauseSeconds} disabled={isPaused || pauseBusy}>
      <option value="60">1 min</option>
      <option value="300">5 min</option>
      <option value="600">10 min</option>
      <option value="1800">30 min</option>
      <option value="3600">1 hour</option>
    </select>
    <button class="btn btn-ghost" type="button" disabled={pauseBusy} onclick={togglePause}>
      {isPaused ? 'Resume polling' : 'Pause polling'}
    </button>
  </div>
</section>
