<script lang="ts">
  // Raw device recording: captures Jackery and EcoFlow messages exactly as they
  // arrive, for finding undocumented values offline. Off by default.
  import { onMount } from 'svelte';
  import { api, apiPost, ApiError } from '$lib/api';
  import { fmtBytes } from '$lib/format';

  type Group = { device_sn: string; source: string; kind: string; rows: number; bytes: number; first: number; last: number };
  type Status = {
    active: boolean;
    until: number;
    started?: number;
    stopped?: number;
    stopped_reason?: string;
    rows: number;
    bytes: number;
    max_bytes: number;
    max_hours: number;
    dropped: number;
    groups: Group[] | null;
  };

  let status = $state<Status | null>(null);
  let hours = $state(24);
  let busy = $state(false);
  let message = $state('');
  let error = $state('');

  const describe = (e: unknown) =>
    e instanceof ApiError && e.status === 404
      ? 'Raw recording is unavailable on this server version. Update the server.'
      : e instanceof Error
        ? e.message
        : 'Request failed.';
  const when = (unix?: number) =>
    unix ? new Date(unix * 1000).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : '';
  const kindLabel: Record<string, string> = { mqtt: 'live messages', property: 'cloud readings', packs: 'battery packs' };

  async function load() {
    try {
      status = await api<Status>('/raw_capture');
      error = '';
    } catch (e) {
      error = describe(e);
    }
  }

  async function act(action: () => Promise<Status | void>, done: string) {
    busy = true;
    error = '';
    message = '';
    try {
      const next = await action();
      if (next) status = next;
      message = done;
    } catch (e) {
      error = describe(e);
    } finally {
      busy = false;
    }
  }

  const start = () => act(() => apiPost<Status>('/raw_capture', { enabled: true, hours }), 'Recording started.');
  const stop = () => act(() => apiPost<Status>('/raw_capture', { enabled: false }), 'Recording stopped.');
  function remove() {
    if (!confirm('Delete everything recorded? Export it first if you still need it.')) return;
    void act(() => api<Status>('/raw_capture', { method: 'DELETE' }), 'Recording deleted.');
  }

  async function exportFile() {
    await act(async () => {
      const res = await fetch('/api/raw_capture/export', { credentials: 'same-origin' });
      if (!res.ok) throw new Error(`Export failed (HTTP ${res.status})`);
      const blob = await res.blob();
      const name = /filename="([^"]+)"/.exec(res.headers.get('Content-Disposition') || '')?.[1] || 'raw-capture.jsonl.gz';
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = name;
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(a.href), 5000);
    }, 'Export downloaded.');
  }

  onMount(() => {
    void load();
    const timer = setInterval(() => {
      if (status?.active) void load();
    }, 10000);
    return () => clearInterval(timer);
  });
</script>

<section class="card device-card">
  <div class="card-header">
    <h2>Raw device recording</h2>
    <span class="hint">{status ? (status.active ? `Recording until ${when(status.until)}` : 'Off') : 'status unavailable'}</span>
  </div>
  <p class="hint">
    Saves every Jackery and EcoFlow message exactly as it arrives, including fields the app doesn't use yet. It's for
    troubleshooting and finding new data, and doesn't change any totals. It stops by itself after the time you choose or at
    {status ? fmtBytes(status.max_bytes) : '200 MB'}.
  </p>

  {#if status}
    <div class="settings-fields">
      <div class="settings-row">
        <label class="settings-label" for="raw-hours">
          <span class="settings-label-text">Record for</span>
          <span class="settings-hint">Keeps going after a restart.</span>
        </label>
        <div class="settings-control">
          <select id="raw-hours" class="device-select" bind:value={hours} disabled={busy || status.active}>
            <option value={1}>1 hour</option>
            <option value={6}>6 hours</option>
            <option value={24}>24 hours</option>
            <option value={status.max_hours}>{status.max_hours} hours</option>
          </select>
        </div>
      </div>
    </div>
    <div class="btn-row">
      {#if status.active}
        <button class="btn btn-primary" type="button" disabled={busy} onclick={stop}>Stop recording</button>
      {:else}
        <button class="btn btn-primary" type="button" disabled={busy} onclick={start}>Start recording</button>
      {/if}
      <button class="btn btn-ghost" type="button" disabled={busy || !status.rows} onclick={exportFile}>Export</button>
      <button class="btn btn-ghost" type="button" disabled={busy || status.active || !status.rows} onclick={remove}>Delete recording</button>
    </div>

    <p class="hint">
      {status.rows.toLocaleString()} messages · {fmtBytes(status.bytes)}{status.started ? ` · started ${when(status.started)}` : ''}{!status.active && status.stopped_reason ? ` · ${status.stopped_reason} ${when(status.stopped)}` : ''}{status.dropped ? ` · ${status.dropped.toLocaleString()} skipped while busy` : ''}
    </p>
    {#if status.groups?.length}
      <div class="settings-fields">
        {#each status.groups as g (`${g.source}|${g.device_sn}|${g.kind}`)}
          <div class="settings-row">
            <div class="settings-label">
              <span class="settings-label-text">{g.device_sn || `${g.source} (no serial)`}</span>
              <span class="settings-hint">{kindLabel[g.kind] ?? g.kind} · last {when(g.last)}</span>
            </div>
            <div class="settings-control hint">{g.rows.toLocaleString()} · {fmtBytes(g.bytes)}</div>
          </div>
        {/each}
      </div>
    {/if}
  {:else if !error}
    <p class="hint">Loading…</p>
  {/if}

  {#if !status}<button class="btn btn-ghost" type="button" onclick={load}>Retry</button>{/if}
  {#if message}<p class="hint" role="status">{message}</p>{/if}
  {#if error}<p class="hint" role="alert" style="color:var(--danger, #c33)">{error}</p>{/if}
</section>
