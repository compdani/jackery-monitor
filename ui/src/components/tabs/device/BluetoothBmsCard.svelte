<script lang="ts">
  import { onMount } from 'svelte';
  import type { ReloadSignal } from '$lib/reloadSignal';
  import { api, apiPost } from '$lib/api';
  import { collapsible } from '$lib/actions/collapsible';
  import type { BmsPack, InverterOption } from '$lib/types';

  /** A pack is online when its last good reading is recent (poller runs every ~15 s). */
  const BMS_STALE_S = 120;

  let {
    reload,
    activeSn,
    deviceId,
    isSiseli,
    ignoreInverterSoc,
    calcGrid,
    siseliInverters,
    inverterName,
    onStatusChanged,
  }: {
    /** Fires when the viewed device changes. */
    reload: ReloadSignal;
    activeSn: string;
    deviceId: string;
    isSiseli: boolean;
    ignoreInverterSoc: boolean;
    calcGrid: boolean;
    siseliInverters: InverterOption[];
    inverterName: (sn?: string | null) => string;
    onStatusChanged: () => Promise<void>;
  } = $props();

  let busy = $state(false);
  let bmsPacks = $state.raw<BmsPack[]>([]);
  let bmsScan = $state.raw<{ mac?: string; name?: string; likely_jbd?: boolean }[]>([]);
  let bmsMsg = $state('');
  let bmsBleOk = $state(true);
  let bmsInverters = $state.raw<Record<string, { use_as_main?: boolean }>>({});
  let bmsMac = $state('');
  let bmsAlias = $state('');
  let bmsCapacity = $state('');
  let bmsSiseli = $state('');
  let bmsEditing = $state(false);
  let bmsFormMsg = $state('');
  let prefsMsg = $state('');

  const useAsMain = $derived(bmsInverters[activeSn]?.use_as_main !== false);
  const bmsPacksHere = $derived(
    isSiseli ? bmsPacks.filter((p) => p.siseli_device_sn === activeSn) : bmsPacks,
  );
  const bmsSummary = $derived.by(() => {
    if (!bmsPacks.length) return 'none saved';
    const online = bmsPacks.filter((p) => packState(p) === 'online').length;
    return `${bmsPacks.length} saved · ${online} online`;
  });

  function packSoc(p: BmsPack): number | null {
    const v = p.reading?.soc_pct;
    return typeof v === 'number' && Number.isFinite(v) ? v : null;
  }

  function packError(p: BmsPack): string {
    return String(p.error || p.reading?.error || '');
  }

  /** online = fresh SOC; offline = had a reading but it went stale; none = never read. */
  function packState(p: BmsPack): 'online' | 'offline' | 'none' {
    const ts = Number(p.reading?.ts ?? p.last_seen_ts ?? 0);
    if (packSoc(p) == null || !ts) return 'none';
    return Date.now() / 1000 - ts < BMS_STALE_S ? 'online' : 'offline';
  }

  function ago(ts: number): string {
    const s = Math.max(0, Math.round(Date.now() / 1000 - ts));
    if (s < 90) return `${s}s ago`;
    if (s < 5400) return `${Math.round(s / 60)}m ago`;
    return `${Math.round(s / 3600)}h ago`;
  }

  function packAge(p: BmsPack): string {
    const ts = Number(p.reading?.ts ?? p.last_seen_ts ?? 0);
    return ts ? ago(ts) : '';
  }

  function scrollToForm(id: string) {
    requestAnimationFrame(() =>
      document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'center' }),
    );
  }

  async function loadBms() {
    try {
      const j = await api<{
        packs?: BmsPack[];
        inverters?: Record<string, { use_as_main?: boolean }>;
        ble?: { available?: boolean; error?: string };
      }>('/bms/saved');
      bmsPacks = j.packs || [];
      bmsInverters = j.inverters || {};
      bmsBleOk = j.ble?.available !== false;
      if (j.ble?.error) bmsMsg = j.ble.error;
    } catch (err) {
      bmsPacks = [];
      bmsMsg = err instanceof Error ? err.message : 'BMS load failed';
    }
  }

  function reloadBms() {
    void loadBms().then(() => {
      if (!bmsEditing) bmsSiseli = isSiseli ? activeSn : '';
    });
  }

  onMount(() => {
    reloadBms();
    return reload.subscribe(reloadBms);
  });

  function resetBmsForm() {
    bmsMac = '';
    bmsAlias = '';
    bmsCapacity = '';
    bmsSiseli = isSiseli ? activeSn : '';
    bmsEditing = false;
  }

  function editBms(p: BmsPack) {
    bmsMac = p.mac || '';
    bmsAlias = p.alias || '';
    bmsCapacity = p.capacity_wh ? String(p.capacity_wh) : '';
    bmsSiseli = p.siseli_device_sn || '';
    bmsEditing = true;
    scrollToForm('bms-pack-form');
    bmsFormMsg = 'Editing — save to update.';
  }

  function pickScanned(d: { mac?: string; name?: string }) {
    const saved = bmsPacks.find((p) => p.mac === d.mac);
    if (saved) {
      editBms(saved);
      return;
    }
    resetBmsForm();
    bmsMac = d.mac || '';
    if (d.name && d.name !== d.mac) bmsAlias = d.name;
    bmsFormMsg = 'Fill in and save the pack.';
    scrollToForm('bms-pack-form');
  }

  async function saveBms(e: SubmitEvent) {
    e.preventDefault();
    const mac = bmsMac.trim();
    if (!mac) {
      bmsFormMsg = 'MAC is required.';
      return;
    }
    const cap = bmsCapacity.trim() === '' ? null : Number(bmsCapacity);
    if (cap != null && (!Number.isInteger(cap) || cap <= 0)) {
      bmsFormMsg = 'Capacity must be a whole number of Wh.';
      return;
    }
    busy = true;
    bmsFormMsg = 'Saving…';
    try {
      await apiPost('/bms/saved', {
        mac,
        alias: bmsAlias.trim(),
        capacity_wh: cap,
        siseli_device_sn: bmsSiseli,
      });
      bmsFormMsg = bmsSiseli
        ? `Saved · assigned to ${inverterName(bmsSiseli)}.`
        : 'Saved · unassigned (not used for any inverter SOC).';
      resetBmsForm();
      await loadBms();
      await onStatusChanged();
    } catch (err) {
      bmsFormMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function deleteBms(p: BmsPack) {
    if (!p.mac || !confirm(`Remove BMS ${p.alias || p.mac}?`)) return;
    busy = true;
    try {
      await api(`/bms/saved/${encodeURIComponent(p.mac)}`, { method: 'DELETE' });
      bmsFormMsg = 'Removed.';
      if (bmsMac === p.mac) resetBmsForm();
      await loadBms();
      await onStatusChanged();
    } catch (err) {
      bmsFormMsg = err instanceof Error ? err.message : 'Remove failed';
    } finally {
      busy = false;
    }
  }

  async function setUseAsMain(on: boolean) {
    if (!activeSn) return;
    busy = true;
    try {
      await apiPost(`/bms/inverter/${encodeURIComponent(activeSn)}`, { use_as_main: on });
      bmsInverters = {
        ...bmsInverters,
        [activeSn]: { ...bmsInverters[activeSn], use_as_main: on },
      };
      await onStatusChanged();
    } catch (err) {
      prefsMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function savePref(key: 'ignore_inverter_soc' | 'calc_grid', on: boolean) {
    const did = String(deviceId || '');
    if (!did) return;
    busy = true;
    prefsMsg = '';
    try {
      await apiPost('/device_prefs', { device_id: did, [key]: on });
      await onStatusChanged();
    } catch (err) {
      prefsMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function scanBms() {
    busy = true;
    bmsMsg = 'Scanning…';
    try {
      const j = await apiPost<{
        devices?: { mac?: string; name?: string; likely_jbd?: boolean }[];
        error?: string | null;
        ble_available?: boolean;
      }>('/bms/scan', { seconds: 8 });
      bmsScan = j.devices || [];
      bmsBleOk = j.ble_available !== false;
      bmsMsg = j.error || `Found ${bmsScan.length} device(s).`;
    } catch (err) {
      bmsMsg = err instanceof Error ? err.message : 'Scan failed';
    } finally {
      busy = false;
    }
  }
</script>

<section class="card device-card" use:collapsible={{ key: 'bluetooth-bms', collapsed: true }}>
  <div class="card-header">
    <h2>Bluetooth BMS</h2>
    <span class="hint">
      {bmsBleOk ? bmsSummary : 'BLE unavailable'}
    </span>
  </div>
  <p class="hint" style="margin:6px 0 12px">
    JBD / Overkill packs assigned to a Siseli inverter replace its voltage-based SOC on Live,
    capacity-weighted across packs. Unassigned packs are polled but not used.
  </p>

  {#if isSiseli}
    <div class="settings-row">
      <label class="settings-label" for="bms-main">
        <span class="settings-label-text">Use packs as main battery display</span>
      </label>
      <div class="settings-control">
        <input
          id="bms-main"
          type="checkbox"
          checked={useAsMain}
          disabled={busy}
          onchange={(e) => setUseAsMain(e.currentTarget.checked)}
        />
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="bms-ignore-soc">
        <span class="settings-label-text">Ignore inverter SOC</span>
        <span class="hint"
          >Use pack SOC only; the inverter's reading is hidden and not stored.</span
        >
      </label>
      <div class="settings-control">
        <input
          id="bms-ignore-soc"
          type="checkbox"
          checked={ignoreInverterSoc}
          disabled={busy}
          onchange={(e) => savePref('ignore_inverter_soc', e.currentTarget.checked)}
        />
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="bms-calc-grid">
        <span class="settings-label-text">Calculate grid</span>
        <span class="hint"
          >Estimate grid watts when solar + battery fall short of load (display only).</span
        >
      </label>
      <div class="settings-control">
        <input
          id="bms-calc-grid"
          type="checkbox"
          checked={calcGrid}
          disabled={busy}
          onchange={(e) => savePref('calc_grid', e.currentTarget.checked)}
        />
      </div>
    </div>
    {#if prefsMsg}<p class="hint" role="status">{prefsMsg}</p>{/if}
  {/if}

  {#if bmsMsg}
    <p class="hint" role="status">{bmsMsg}</p>
  {/if}
  {#if bmsPacks.length}
    <ul class="device-params-list" style="list-style:none; padding:0; margin:0">
      {#each bmsPacks as p (p.mac)}
        {@const soc = packSoc(p)}
        {@const err = packError(p)}
        {@const state = packState(p)}
        {@const age = packAge(p)}
        <li
          style="display:flex; gap:8px; align-items:center; justify-content:space-between; flex-wrap:wrap; padding:8px 0; border-bottom:1px solid var(--border-soft)"
        >
          <div style="flex:1; min-width:200px">
            <strong>{p.alias || p.mac || '—'}</strong>
            <span class="hint">
              · {p.mac}
              {#if soc != null} · {Math.round(soc)}%{/if}
              · {p.capacity_wh ? `${p.capacity_wh} Wh` : 'capacity unset'}
              ·
              {#if state === 'none'}
                no reading yet
              {:else}
                <span class="pack-state {state}">{state}</span>
                · last reading {age}
              {/if}
            </span>
            <div class="hint">→ {inverterName(p.siseli_device_sn)}</div>
            {#if err}
              <div class="hint pack-error" title={err}>
                ⚠ Last poll failed: {err.slice(0, 140)}
              </div>
            {/if}
          </div>
          <div style="display:flex; gap:6px; flex-wrap:wrap">
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => editBms(p)}
            >
              Edit
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => deleteBms(p)}
            >
              Remove
            </button>
          </div>
        </li>
      {/each}
    </ul>
    {#if isSiseli && !bmsPacksHere.length}
      <p class="hint" style="margin-top:8px">
        No pack is assigned to {inverterName(activeSn)} yet — Edit a pack and pick it under
        “Inverter”.
      </p>
    {/if}
  {:else}
    <p class="hint">No saved BMS packs. Scan or enter a MAC.</p>
  {/if}

  <h3 class="sub-head" id="bms-pack-form">
    {bmsEditing ? `Edit ${bmsAlias || bmsMac}` : 'Add pack'}
  </h3>
  <form onsubmit={saveBms}>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">MAC</span>
        <input
          type="text"
          bind:value={bmsMac}
          placeholder="AA:BB:CC:DD:EE:FF"
          autocomplete="off"
          required
          readonly={bmsEditing}
        />
      </label>
      <label class="auto-field">
        <span class="auto-label">Alias</span>
        <input type="text" bind:value={bmsAlias} placeholder="Pack 1" />
      </label>
      <label class="auto-field">
        <span class="auto-label">Capacity (Wh)</span>
        <input
          type="number"
          min="1"
          step="1"
          bind:value={bmsCapacity}
          placeholder="blank = infer"
        />
      </label>
      <label class="auto-field">
        <span class="auto-label">Inverter</span>
        <select bind:value={bmsSiseli}>
          <option value="">— unassigned —</option>
          {#each siseliInverters as inv (inv.device_id)}
            <option value={inv.device_sn || inv.device_id}
              >{inv.name || inv.device_sn || inv.device_id}</option
            >
          {/each}
        </select>
      </label>
    </div>
    <div style="margin-top:12px; display:flex; gap:8px; flex-wrap:wrap">
      <button class="btn btn-primary" type="submit" disabled={busy}>
        {bmsEditing ? 'Update pack' : 'Save pack'}
      </button>
      {#if bmsEditing}
        <button
          class="btn btn-ghost"
          type="button"
          disabled={busy}
          onclick={() => {
            resetBmsForm();
            bmsFormMsg = '';
          }}
        >
          Cancel
        </button>
      {/if}
    </div>
  </form>
  {#if bmsFormMsg}
    <p class="hint" style="margin-top:10px" role="status">{bmsFormMsg}</p>
  {/if}

  <div style="margin-top:12px; display:flex; gap:8px; flex-wrap:wrap; align-items:center">
    <button class="btn btn-ghost" type="button" disabled={busy} onclick={scanBms}>
      {busy && bmsMsg === 'Scanning…' ? 'Scanning…' : 'Scan BLE'}
    </button>
    <button class="btn btn-ghost" type="button" disabled={busy} onclick={loadBms}>
      Refresh
    </button>
    <span class="hint">Scan takes ~8 s.</span>
  </div>
  {#if bmsScan.length}
    <h3 class="sub-head">Scan results</h3>
    <ul style="list-style:none; padding:0; margin:0">
      {#each bmsScan as d, i (`${d.mac ?? i}`)}
        {@const saved = bmsPacks.some((p) => p.mac === d.mac)}
        <li
          style="display:flex; gap:8px; align-items:center; justify-content:space-between; padding:4px 0"
        >
          <span class="hint">
            {d.name || 'unknown'} · {d.mac || '—'}
            {#if d.likely_jbd} · likely JBD{/if}
            {#if saved} · saved{/if}
          </span>
          <button
            class="btn btn-ghost btn-tiny"
            type="button"
            disabled={busy || !d.mac}
            onclick={() => pickScanned(d)}
          >
            {saved ? 'Edit' : 'Use'}
          </button>
        </li>
      {/each}
    </ul>
  {/if}
</section>

<style>
  .sub-head {
    margin: 20px 0 10px;
    font-size: 13px;
    font-weight: 600;
    letter-spacing: 0.02em;
    color: var(--text);
  }
  .pack-state.online {
    color: var(--pow-green);
  }
  .pack-state.offline,
  .pack-error {
    color: var(--destructive, #c92a2a);
  }
</style>
