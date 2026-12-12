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
    <p class="empty-note">No saved Kasa plugs yet.</p>
  {:else}
    <ul class="kasa-list">
      {#each a.kasa as d (d.host)}
        <li class="kasa-row plug">
          <span class="kr-state {d.online ? (d.is_on ? 'on' : 'off') : 'offline'}">{d.online ? (d.is_on ? 'On' : 'Off') : '—'}</span>
          <div class="kr-name">
            <span class="kr-alias">{d.alias || d.host}</span>
            <span class="kr-meta">{d.host} · {d.online ? 'online' : 'offline'}</span>
            {#if d.error}<span class="kr-error">{d.error}</span>{/if}
          </div>
          <button class="btn btn-ghost" type="button" disabled={a.busy} onclick={() => a.toggleKasa(d)}>
            Turn {d.is_on ? 'off' : 'on'}
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  <button
    class="btn btn-ghost"
    type="button"
    style="margin-top:14px"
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

<style>
  .plug { grid-template-columns: auto minmax(0, 1fr) auto; }
</style>
