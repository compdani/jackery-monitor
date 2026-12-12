<script lang="ts">
  import { api, apiPost } from '$lib/api';
  import { fmtBytes } from '$lib/format';
  import { onMount } from 'svelte';
  let snapshots = $state<{ name: string; size: number; modified: number }[]>([]);
  let listed = $state(false);
  let busy = $state(false);
  let message = $state('');
  async function list() {
    snapshots = (await api<{ snapshots: typeof snapshots }>('/backup/snapshots')).snapshots;
    listed = true;
  }
  async function run(action: () => Promise<void>) {
    busy = true;
    try { await action(); message = 'Done'; }
    catch (e) { message = e instanceof Error ? e.message : 'Backup failed'; }
    finally { busy = false; }
  }
  async function create() { await apiPost('/backup/run', {}); await list(); }
  async function restore(name: string) {
    if (!confirm(`Restore ${name}? This replaces the current application database. The server will restart.`)) return;
    await run(async () => { await apiPost('/backup/restore', { name }); });
  }
  onMount(() => void list().catch((e) => (message = e instanceof Error ? e.message : 'Could not list backups')));
</script>
<section class="card device-card">
  <div class="card-header"><h2>Local backups</h2></div>
  <p class="hint">PocketBase archives stored on this Raspberry Pi. Copy archives to separate storage for protection against disk failure.</p>
  <div class="btn-row">
    <button class="btn btn-primary" disabled={busy} onclick={() => run(create)}>{busy ? 'Working…' : 'Create backup'}</button>
    <button class="btn btn-ghost" disabled={busy} onclick={() => run(list)}>Refresh list</button>
    <span class="hint" role="status">{message}</span>
  </div>
  {#if snapshots.length}
    <div class="backup-snapshots" style="margin-top:14px">
      {#each snapshots as snapshot (snapshot.name)}
        <div class="settings-row">
          <div class="settings-label">
            <span class="settings-label-text">{snapshot.name}</span>
            <span class="settings-hint">{fmtBytes(snapshot.size)}</span>
          </div>
          <button class="btn btn-ghost" disabled={busy} onclick={() => restore(snapshot.name)}>Restore</button>
        </div>
      {/each}
    </div>
  {:else if listed}
    <p class="empty-note" style="margin-top:14px">No backups yet.</p>
  {/if}
</section>
