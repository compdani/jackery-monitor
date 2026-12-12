<script lang="ts">
  import { createReloadSignal } from '$lib/reloadSignal';
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { formatDeviceErrorCode, fmtSecsMMSS } from '$lib/format';
  import { saveCloudCredentials, forgetCloudCredentials, cloudAuthStatus } from '$lib/auth';
  import { isSiseliDevice, viewingSiseli, viewingEcoflow } from '$lib/siseli';
  import type { SiseliControl } from '$lib/types';
  import { collapsible } from '$lib/actions/collapsible';
  import SiseliControlsCard from './device/SiseliControlsCard.svelte';
  import SiseliAccountCard from './device/SiseliAccountCard.svelte';
  import EcoflowAccountCard from './device/EcoflowAccountCard.svelte';
  import F7WatchdogCards from './device/F7WatchdogCards.svelte';
  import LearnedParamsCard from './device/LearnedParamsCard.svelte';
  import BluetoothBmsCard from './device/BluetoothBmsCard.svelte';

  let capacityWh = $state('');
  let capacityDefault = $state<number | null>(null);
  let capacityMsg = $state('');
  let email = $state('');
  let password = $state('');
  let region = $state('US');
  let cloudHasCreds = $state(false);
  let accountMsg = $state('');
  let pauseSeconds = $state('600');
  let pauseBusy = $state(false);
  let busy = $state(false);

  let alias = $state('');
  let aliasMsg = $state('');
  /** Tells the account-level cards to reload when the viewed device changes. */
  const deviceReload = createReloadSignal();

  const device = $derived(live.status?.device);
  const t = $derived(live.status?.telemetry);
  const cloud = $derived(live.status?.cloud);
  const pauseUntil = $derived(cloud?.pause_until ?? null);
  const isPaused = $derived(pauseUntil != null && Number(pauseUntil) > Date.now() / 1000);
  const pauseLeft = $derived(cloud?.pause_remaining_s ?? null);
  const deviceId = $derived(
    live.selectedDeviceId ||
      live.status?.cloud?.selected_device_id ||
      device?.device_sn ||
      '',
  );

  // Jackery-only cards (F7, learned params, polling) hide for Siseli/EcoFlow,
  // like the legacy `data-jackery-only` gating.
  const isSiseli = $derived(viewingSiseli(live.status));
  const isEcoflow = $derived(viewingEcoflow(live.status));
  const isJackery = $derived(!isSiseli && !isEcoflow);
  const siseliInverters = $derived(live.devices.filter((d) => isSiseliDevice(d)));
  const activeSn = $derived(live.activeDeviceSn() || '');
  const prefs = $derived(live.status?.device_prefs);
  const controls = $derived<SiseliControl[]>(
    Array.isArray(live.status?.siseli_controls) ? live.status!.siseli_controls! : [],
  );

  function inverterName(sn?: string | null) {
    if (!sn) return 'unassigned';
    const d = live.devices.find((x) => x.device_sn === sn || x.device_id === sn);
    return d?.name || `Siseli inverter (${sn.replace(/^siseli:/, '')})`;
  }

  const upsLabel = $derived.by(() => {
    const parts = [t?.ups_on && 'UPS', t?.super_charge_on && 'Super charge'].filter(Boolean);
    if (parts.length) return parts.join(' + ');
    if (t?.ups_on === false || t?.super_charge_on === false) return 'Off';
    return '—';
  });

  async function loadCapacity() {
    try {
      const j = await api<{
        capacity_wh?: number | null;
        default_wh?: number | null;
        override_wh?: number | null;
      }>('/devices/capacity');
      capacityDefault = j.default_wh ?? null;
      const ov = j.override_wh ?? j.capacity_wh;
      capacityWh = ov != null ? String(ov) : '';
    } catch {
      /* ignore */
    }
  }

  async function loadCloud() {
    try {
      const j = await cloudAuthStatus();
      cloudHasCreds = !!j.has_credentials;
    } catch {
      cloudHasCreds = false;
    }
  }

  async function loadAlias() {
    alias = live.status?.device_prefs?.alias || '';
  }

  async function refreshCore() {
    await Promise.all([loadCapacity(), loadCloud(), loadAlias()]);
  }

  onMount(() => {
    void refreshCore();
    return live.onDeviceChange(() => {
      deviceReload.emit();
      void refreshCore();
    });
  });

  async function saveCapacity(e: SubmitEvent) {
    e.preventDefault();
    const sn = device?.device_sn;
    if (!sn) {
      capacityMsg = 'No active device.';
      return;
    }
    busy = true;
    capacityMsg = '';
    try {
      const wh = capacityWh.trim() === '' ? null : parseInt(capacityWh, 10);
      await apiPost('/devices/capacity', { device_sn: sn, capacity_wh: wh });
      capacityMsg = 'Saved.';
      await loadCapacity();
    } catch (err) {
      capacityMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function clearCapacity() {
    capacityWh = '';
    const sn = device?.device_sn;
    if (!sn) return;
    busy = true;
    try {
      await apiPost('/devices/capacity', { device_sn: sn, capacity_wh: null });
      capacityMsg = 'Override cleared.';
      await loadCapacity();
    } catch (err) {
      capacityMsg = err instanceof Error ? err.message : 'Clear failed';
    } finally {
      busy = false;
    }
  }

  async function saveAlias(e: SubmitEvent) {
    e.preventDefault();
    const did = String(deviceId || '');
    if (!did) {
      aliasMsg = 'No device id.';
      return;
    }
    busy = true;
    aliasMsg = 'Saving…';
    try {
      await apiPost('/device_prefs', { device_id: did, alias: alias.trim() });
      aliasMsg = 'Alias saved.';
      await live.refreshStatus();
    } catch (err) {
      aliasMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function saveCloud(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    accountMsg = '';
    try {
      await saveCloudCredentials({ email: email.trim(), password, region });
      accountMsg = 'Jackery credentials saved.';
      password = '';
      await loadCloud();
      await live.reconnect();
    } catch (err) {
      accountMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function forgetCloud() {
    if (!confirm('Forget Jackery cloud credentials?')) return;
    busy = true;
    accountMsg = '';
    try {
      await forgetCloudCredentials();
      cloudHasCreds = false;
      accountMsg = 'Credentials forgotten.';
    } catch (err) {
      accountMsg = err instanceof Error ? err.message : 'Forget failed';
    } finally {
      busy = false;
    }
  }

  async function togglePause() {
    pauseBusy = true;
    try {
      if (isPaused) {
        await apiPost('/resume_polling');
      } else {
        await apiPost('/pause_polling', { seconds: parseInt(pauseSeconds, 10) || 600 });
      }
      await live.refreshStatus();
    } catch (err) {
      live.showAlert(err instanceof Error ? err.message : 'Pause toggle failed');
    } finally {
      pauseBusy = false;
    }
  }

  function describeCloud(meta: typeof cloud) {
    if (!meta) return '—';
    const parts: string[] = [];
    if (meta.mqtt_connected) parts.push('mqtt');
    if (meta.age_s != null) parts.push(`${meta.age_s}s ago`);
    if (meta.mqtt_error) parts.push(`(${meta.mqtt_error})`);
    return parts.join(' · ') || '—';
  }
  const modelName = $derived(
    live.devices.find((d) => d.device_id === deviceId || d.device_sn === device?.device_sn)?.model_name,
  );
</script>

<section class="tab-panel">
  <section class="card device-card" use:collapsible={{ key: 'device-info' }}>
    <div class="card-header">
      <h2>Device info</h2>
      <span class="pill pill-source">{live.status?.source || '—'}</span>
    </div>
    <dl>
      <dt>Portal / cloud name</dt>
      <dd>{device?.portal_name || device?.name || '—'}</dd>
      <dt>Model</dt>
      <dd>
        {modelName || '—'}{#if device?.model_code != null}<small>code {device.model_code}</small>{/if}
      </dd>
      <dt>Serial</dt>
      <dd>{device?.device_sn || '—'}</dd>
      <dt>Cloud</dt>
      <dd>{describeCloud(cloud)}</dd>
      <dt>Last update</dt>
      <dd>
        {live.status?.last_update_ts
          ? new Date(live.status.last_update_ts * 1000).toLocaleString()
          : '—'}
      </dd>
      <dt>UPS / Super charge</dt>
      <dd>{upsLabel}</dd>
      <dt>Error code</dt>
      <dd>{formatDeviceErrorCode(t?.error_code)}</dd>
    </dl>
  </section>

  <section class="card device-card" use:collapsible={{ key: 'device-alias' }}>
    <div class="card-header">
      <h2>Device alias</h2>
      {#if aliasMsg}<span class="hint">{aliasMsg}</span>{/if}
    </div>
    <form style="display:flex; gap:8px; align-items:center; flex-wrap:wrap" onsubmit={saveAlias}>
      <input
        class="device-select"
        type="text"
        style="width:220px"
        bind:value={alias}
        placeholder="Friendly name"
      />
      <button class="btn btn-primary" type="submit" disabled={busy}>Save alias</button>
    </form>
  </section>

  {#if isSiseli && controls.length}
    <SiseliControlsCard
      {deviceId}
      {controls}
      liveControlsPref={prefs?.live_controls}
      onControlsUpdate={(next) => {
        if (live.status) live.status.siseli_controls = next;
      }}
      onRefreshStatus={() => live.refreshStatus()}
    />
  {/if}

  <section class="card device-card" use:collapsible={{ key: 'battery-capacity' }}>
    <div class="card-header">
      <h2>Battery capacity</h2>
      {#if capacityMsg}<span class="hint">{capacityMsg}</span>{/if}
    </div>
    <p class="hint" style="margin:6px 0 12px">
      Override total Wh for extension batteries. Used by forecast SOC math.
    </p>
    <form onsubmit={saveCapacity}>
      <label class="hint" for="capacity-input" style="display:block; margin-bottom:6px">Total capacity (Wh)</label>
      <div class="btn-row">
        <input
          id="capacity-input"
          class="device-select"
          type="number"
          min="500"
          max="200000"
          step="1"
          placeholder="e.g. 10080"
          style="width:140px"
          bind:value={capacityWh}
        />
        <button class="btn btn-primary" type="submit" disabled={busy}>Save</button>
      </div>
      <p class="hint" style="margin:8px 0 12px">Device default: {capacityDefault ?? '—'}</p>
      <button class="btn btn-ghost" type="button" disabled={busy} onclick={clearCapacity}>
        Clear override
      </button>
    </form>
  </section>

  {#if isJackery}
    <section class="card device-card" use:collapsible={{ key: 'polling' }}>
      <div class="card-header">
        <h2>Polling</h2>
      </div>
      <p class="hint" style="margin:6px 0 12px">
        Pause cloud polling to free the Jackery session for the phone app.
      </p>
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
        {#if isPaused && pauseLeft != null}
          <span class="hint">paused — {fmtSecsMMSS(pauseLeft)} left</span>
        {/if}
      </div>
    </section>

    <section class="card device-card" use:collapsible={{ key: 'account', collapsed: true }}>
      <div class="card-header">
        <h2>Jackery account</h2>
        <span class="hint">{cloudHasCreds ? 'credentials saved' : 'no credentials'}</span>
      </div>
      <p class="hint" style="margin:6px 0 12px">
        Cloud credentials are encrypted on disk. Forget them to force a fresh sign-in.
      </p>
      <form onsubmit={saveCloud}>
        <div class="auto-form-grid">
          <label class="auto-field">
            <span class="auto-label">Email</span>
            <input type="email" bind:value={email} autocomplete="username" required />
          </label>
          <label class="auto-field">
            <span class="auto-label">Password</span>
            <input type="password" bind:value={password} autocomplete="current-password" required />
          </label>
          <label class="auto-field">
            <span class="auto-label">Region</span>
            <select bind:value={region}>
              <option value="US">US</option>
              <option value="EU">EU</option>
            </select>
          </label>
        </div>
        <div style="margin-top:14px; display:flex; gap:8px; flex-wrap:wrap">
          <button class="btn btn-primary" type="submit" disabled={busy}>Save credentials</button>
          <button class="btn btn-ghost" type="button" disabled={busy} onclick={forgetCloud}>
            Sign out / Forget credentials
          </button>
        </div>
      </form>
      {#if accountMsg}
        <p class="hint" style="margin-top:10px" role="status">{accountMsg}</p>
      {/if}
    </section>
  {/if}

  <SiseliAccountCard reload={deviceReload} />

  <EcoflowAccountCard
    reload={deviceReload}
    {activeSn}
    {isSiseli}
    {siseliInverters}
    {inverterName}
    onStatusChanged={() => live.refreshStatus()}
  />

  <F7WatchdogCards {activeSn} {isJackery} />

  {#if isJackery}
    <LearnedParamsCard {activeSn} onCapacityChange={loadCapacity} />
  {/if}

  <BluetoothBmsCard
    reload={deviceReload}
    {activeSn}
    {deviceId}
    {isSiseli}
    ignoreInverterSoc={!!prefs?.ignore_inverter_soc}
    calcGrid={!!prefs?.calc_grid}
    {siseliInverters}
    {inverterName}
    onStatusChanged={() => live.refreshStatus()}
  />
</section>
