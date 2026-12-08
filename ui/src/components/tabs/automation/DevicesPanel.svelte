<script lang="ts">
  import type { Automation } from './state.svelte';

  let { a }: { a: Automation } = $props();
</script>

<section class="card">
  <div class="card-header">
    <h2>Kasa devices</h2>
    <span class="hint">{a.kasa.length} saved</span>
  </div>
  {#if !a.kasa.length}
    <p class="hint">No saved Kasa plugs yet.</p>
  {:else}
    <ul class="device-params-list" style="list-style:none; padding:0; margin:0">
      {#each a.kasa as d (d.host)}
        <li
          style="display:flex; gap:12px; align-items:center; justify-content:space-between; padding:8px 0; border-bottom:1px solid var(--border-soft)"
        >
          <div>
            <strong>{d.alias || d.host}</strong>
            <div class="hint">
              {d.host} · {d.online ? 'online' : 'offline'} · {d.is_on ? 'ON' : 'OFF'}
              {#if d.error} · {d.error}{/if}
            </div>
          </div>
          <button
            class="btn btn-ghost"
            type="button"
            disabled={a.busy}
            onclick={() => a.toggleKasa(d)}
          >
            Turn {d.is_on ? 'off' : 'on'}
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  <button
    class="btn btn-ghost"
    type="button"
    style="margin-top:10px"
    disabled={a.busy}
    onclick={a.loadKasa}
  >
    Refresh
  </button>
</section>

<section class="card device-card">
  <div class="card-header">
    <h2>Kasa cloud credentials</h2>
    <span class="hint">{a.kasaHasCreds ? 'credentials saved' : 'no credentials'}</span>
  </div>
  <form onsubmit={a.saveKasaCreds}>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">Email</span>
        <input type="email" bind:value={a.kasaEmail} autocomplete="username" required />
      </label>
      <label class="auto-field">
        <span class="auto-label">Password</span>
        <input
          type="password"
          bind:value={a.kasaPassword}
          autocomplete="current-password"
          required
        />
      </label>
    </div>
    <button class="btn btn-primary" type="submit" style="margin-top:12px" disabled={a.busy}>
      Save credentials
    </button>
  </form>
  {#if a.kasaCredMsg}
    <p class="hint" style="margin-top:10px" role="status">{a.kasaCredMsg}</p>
  {/if}
</section>
