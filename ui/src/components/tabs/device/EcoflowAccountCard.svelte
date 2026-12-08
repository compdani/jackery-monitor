<script lang="ts">
  import { onMount } from 'svelte';
  import type { ReloadSignal } from '$lib/reloadSignal';
  import { api, apiPost } from '$lib/api';
  import { collapsible } from '$lib/actions/collapsible';
  import type { EcoflowDevice, InverterOption } from '$lib/types';

  type EcoflowStatus = {
    has_credentials?: boolean;
    email?: string | null;
    api_host?: string | null;
    state?: string;
    error?: string | null;
    last_poll_ts?: number | null;
    mqtt_msg_count?: number;
    mqtt_update_count?: number;
    devices?: EcoflowDevice[];
    reconnect?: { auto_reconnect?: boolean; reconnect_start?: string | null; reconnect_end?: string | null };
  };

  type EcoflowRole = 'solar' | 'battery' | 'output';
  const EF_ROLES: EcoflowRole[] = ['solar', 'battery', 'output'];
  const EF_TYPES = [
    { value: 'DELTA_3_MAX_PLUS', label: 'Delta 3 Max Plus' },
    { value: 'DELTA_3', label: 'Delta 3' },
    { value: 'DELTA_3_1500', label: 'Delta 3 1500' },
  ];

  let {
    reload,
    activeSn,
    isSiseli,
    siseliInverters,
    inverterName,
    onStatusChanged,
  }: {
    /** Fires when the viewed device changes. */
    reload: ReloadSignal;
    activeSn: string;
    isSiseli: boolean;
    siseliInverters: InverterOption[];
    inverterName: (sn?: string | null) => string;
    onStatusChanged: () => Promise<void>;
  } = $props();

  let busy = $state(false);
  let ecoflowEmail = $state('');
  let ecoflowPass = $state('');
  let ecoflowStatus = $state('—');
  let ecoflowMsg = $state('');
  let ecoflowDevices = $state.raw<EcoflowDevice[]>([]);
  let ecoflowHost = $state('api.ecoflow.com');
  let ecoflowHasCreds = $state(false);
  let efSn = $state('');
  let efType = $state('DELTA_3_MAX_PLUS');
  let efAlias = $state('');
  let efSiseli = $state('');
  let efRoles = $state<Record<EcoflowRole, boolean>>({ solar: true, battery: true, output: true });
  let efEditing = $state(false);
  let efDeviceMsg = $state('');
  let efAuto = $state(true);
  let efStart = $state('');
  let efEnd = $state('');
  let efReconnectMsg = $state('');

  const ecoflowLinkedCount = $derived(ecoflowDevices.filter((d) => d.siseli_device_sn).length);

  function ecoflowStatusText(j: EcoflowStatus) {
    if (!j.has_credentials) return 'no credentials';
    const email = j.email ? ` · ${j.email}` : '';
    if (j.error) return `error: ${j.error}`;
    if (j.state === 'connected') {
      if (j.last_poll_ts) {
        const age = Math.max(0, Math.round(Date.now() / 1000 - Number(j.last_poll_ts)));
        return `connected · live ${age}s ago${email}`;
      }
      if ((j.mqtt_msg_count || 0) > 0 && !j.mqtt_update_count) {
        return `connected · MQTT msgs but decode empty${email}`;
      }
      return `connected · waiting for telemetry${email}`;
    }
    if (j.state && j.state !== 'idle') return `${j.state}${email}`;
    return `saved${email}`;
  }

  async function loadEcoflow() {
    try {
      const j = await api<EcoflowStatus>('/ecoflow/credentials');
      ecoflowHasCreds = !!j.has_credentials;
      ecoflowStatus = ecoflowStatusText(j);
      if (j.email) ecoflowEmail = j.email;
      ecoflowHost = j.api_host || 'api.ecoflow.com';
      ecoflowDevices = j.devices || [];
      efAuto = j.reconnect?.auto_reconnect !== false;
      efStart = j.reconnect?.reconnect_start || '';
      efEnd = j.reconnect?.reconnect_end || '';
    } catch (err) {
      ecoflowStatus = err instanceof Error ? err.message : 'unavailable';
    }
  }

  function reloadEcoflow() {
    void loadEcoflow().then(() => {
      if (!efEditing) efSiseli = isSiseli ? activeSn : '';
    });
  }

  onMount(() => {
    reloadEcoflow();
    return reload.subscribe(reloadEcoflow);
  });

  function scrollToForm(id: string) {
    requestAnimationFrame(() =>
      document.getElementById(id)?.scrollIntoView({ behavior: 'smooth', block: 'center' }),
    );
  }

  function resetEfForm() {
    efSn = '';
    efType = 'DELTA_3_MAX_PLUS';
    efAlias = '';
    efSiseli = isSiseli ? activeSn : '';
    efRoles = { solar: true, battery: true, output: true };
    efEditing = false;
  }

  function editEcoflowDevice(d: EcoflowDevice) {
    efSn = d.raw_sn || String(d.sn || '').replace(/^ecoflow:/, '');
    efType = d.device_type || 'DELTA_3_MAX_PLUS';
    efAlias = d.alias || '';
    efSiseli = d.siseli_device_sn || '';
    const set = new Set((d.roles || []).map((r) => String(r).toLowerCase()));
    const all = set.size === 0;
    efRoles = {
      solar: all || set.has('solar'),
      battery: all || set.has('battery'),
      output: all || set.has('output'),
    };
    efEditing = true;
    scrollToForm('ef-device-form');
    efDeviceMsg = 'Editing — save to update.';
  }

  async function saveEcoflow(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    ecoflowMsg = 'Saving…';
    try {
      await apiPost('/ecoflow/credentials', {
        email: ecoflowEmail.trim(),
        password: ecoflowPass,
        api_host: ecoflowHost,
      });
      ecoflowPass = '';
      ecoflowMsg = 'EcoFlow credentials saved.';
      await loadEcoflow();
    } catch (err) {
      ecoflowMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function forgetEcoflow() {
    if (!confirm('Forget EcoFlow credentials? Linked EcoFlow data stops updating.')) return;
    busy = true;
    try {
      await api('/ecoflow/credentials', { method: 'DELETE' });
      ecoflowPass = '';
      ecoflowMsg = 'Credentials forgotten.';
      await loadEcoflow();
    } catch (err) {
      ecoflowMsg = err instanceof Error ? err.message : 'Forget failed';
    } finally {
      busy = false;
    }
  }

  async function saveEcoflowDevice(e: SubmitEvent) {
    e.preventDefault();
    const raw = efSn.trim();
    if (!raw) {
      efDeviceMsg = 'Serial number is required.';
      return;
    }
    const roles = EF_ROLES.filter((r) => efRoles[r]);
    busy = true;
    efDeviceMsg = 'Saving…';
    try {
      await apiPost('/ecoflow/devices', {
        raw_sn: raw,
        device_type: efType,
        alias: efAlias.trim(),
        siseli_device_sn: efSiseli,
        roles: roles.length ? roles : EF_ROLES,
      });
      efDeviceMsg = efSiseli
        ? `Saved · linked to ${inverterName(efSiseli)}.`
        : 'Saved · not linked (shows as its own device).';
      resetEfForm();
      await loadEcoflow();
      await onStatusChanged();
    } catch (err) {
      efDeviceMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function linkEcoflowHere(d: EcoflowDevice) {
    if (!d.sn || !activeSn) return;
    busy = true;
    efDeviceMsg = 'Linking…';
    try {
      await apiPost(`/ecoflow/devices/${encodeURIComponent(d.sn)}/link`, {
        siseli_device_sn: activeSn,
        roles: d.roles?.length ? d.roles : EF_ROLES,
      });
      efDeviceMsg = `Linked to ${inverterName(activeSn)}.`;
      await loadEcoflow();
      await onStatusChanged();
    } catch (err) {
      efDeviceMsg = err instanceof Error ? err.message : 'Link failed';
    } finally {
      busy = false;
    }
  }

  async function removeEcoflowDevice(d: EcoflowDevice) {
    if (!d.sn || !confirm(`Remove ${d.alias || d.sn}?`)) return;
    busy = true;
    try {
      await api(`/ecoflow/devices/${encodeURIComponent(d.sn)}`, { method: 'DELETE' });
      efDeviceMsg = 'Removed.';
      await loadEcoflow();
      await onStatusChanged();
    } catch (err) {
      efDeviceMsg = err instanceof Error ? err.message : 'Remove failed';
    } finally {
      busy = false;
    }
  }

  async function saveEcoflowReconnect(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    efReconnectMsg = 'Saving…';
    try {
      const j = await apiPost<{
        auto_reconnect?: boolean;
        reconnect_start?: string | null;
        reconnect_end?: string | null;
      }>('/ecoflow/reconnect_settings', {
        auto_reconnect: efAuto,
        reconnect_start: efStart.trim() || null,
        reconnect_end: efEnd.trim() || null,
      });
      efAuto = j.auto_reconnect !== false;
      efStart = j.reconnect_start || '';
      efEnd = j.reconnect_end || '';
      efReconnectMsg = 'Saved.';
    } catch (err) {
      efReconnectMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }
</script>

<section class="card device-card" use:collapsible={{ key: 'ecoflow-account', collapsed: true }}>
  <div class="card-header">
    <h2>EcoFlow</h2>
    <span class="hint"
      >{ecoflowStatus}{ecoflowLinkedCount ? ` · ${ecoflowLinkedCount} linked` : ''}</span
    >
  </div>
  <p class="hint" style="margin:6px 0 12px">
    EcoFlow power stations linked to a Siseli inverter (JJN) become part of it: their solar,
    battery and output fold into the inverter's Live view and they leave the fleet strip.
    Unlinked devices show as their own card.
  </p>
  <form onsubmit={saveEcoflow}>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">Email</span>
        <input type="email" bind:value={ecoflowEmail} autocomplete="username" required />
      </label>
      <label class="auto-field">
        <span class="auto-label">Password</span>
        <input
          type="password"
          bind:value={ecoflowPass}
          autocomplete="current-password"
          placeholder={ecoflowHasCreds ? 'blank keeps saved' : 'required first time'}
        />
      </label>
      <label class="auto-field">
        <span class="auto-label">API host</span>
        <select bind:value={ecoflowHost}>
          <option value="api.ecoflow.com">Global / US (api.ecoflow.com)</option>
          <option value="api-e.ecoflow.com">Europe (api-e.ecoflow.com)</option>
        </select>
      </label>
    </div>
    <div style="margin-top:12px; display:flex; gap:8px; flex-wrap:wrap">
      <button class="btn btn-primary" type="submit" disabled={busy}>Save credentials</button>
      {#if ecoflowHasCreds}
        <button class="btn btn-ghost" type="button" disabled={busy} onclick={forgetEcoflow}>
          Forget
        </button>
      {/if}
    </div>
  </form>
  {#if ecoflowMsg}
    <p class="hint" style="margin-top:10px" role="status">{ecoflowMsg}</p>
  {/if}

  <h3 class="sub-head">Devices</h3>
  {#if ecoflowDevices.length}
    <ul class="device-params-list" style="list-style:none; padding:0; margin:0">
      {#each ecoflowDevices as d, i (d.sn || d.raw_sn || i)}
        <li
          style="display:flex; gap:8px; align-items:center; justify-content:space-between; flex-wrap:wrap; padding:8px 0; border-bottom:1px solid var(--border-soft)"
        >
          <div style="flex:1; min-width:200px">
            <strong>{d.alias || d.raw_sn || d.sn || '—'}</strong>
            <span class="hint"> · {d.device_type || 'device'} · {d.raw_sn || d.sn}</span>
            <div class="hint">
              {#if d.siseli_device_sn}
                part of {inverterName(d.siseli_device_sn)} ·
                {(d.roles?.length ? d.roles : EF_ROLES).join(', ')}
              {:else}
                not linked · shows as its own device
              {/if}
            </div>
          </div>
          <div style="display:flex; gap:6px; flex-wrap:wrap">
            {#if isSiseli && d.siseli_device_sn !== activeSn}
              <button
                class="btn btn-ghost btn-tiny"
                type="button"
                disabled={busy}
                title={`Make this part of ${inverterName(activeSn)}`}
                onclick={() => linkEcoflowHere(d)}
              >
                Link here
              </button>
            {/if}
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => editEcoflowDevice(d)}
            >
              Edit
            </button>
            <button
              class="btn btn-ghost btn-tiny"
              type="button"
              disabled={busy}
              onclick={() => removeEcoflowDevice(d)}
            >
              Remove
            </button>
          </div>
        </li>
      {/each}
    </ul>
  {:else}
    <p class="hint">No EcoFlow devices yet.</p>
  {/if}

  <h3 class="sub-head" id="ef-device-form">
    {efEditing ? `Edit ${efAlias || efSn}` : 'Add device'}
  </h3>
  <form onsubmit={saveEcoflowDevice}>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">Serial number</span>
        <input
          type="text"
          bind:value={efSn}
          required
          placeholder="from EcoFlow app"
          autocomplete="off"
          readonly={efEditing}
        />
      </label>
      <label class="auto-field">
        <span class="auto-label">Model</span>
        <select bind:value={efType}>
          {#each EF_TYPES as o (o.value)}
            <option value={o.value}>{o.label}</option>
          {/each}
        </select>
      </label>
      <label class="auto-field">
        <span class="auto-label">Alias</span>
        <input type="text" bind:value={efAlias} placeholder="optional" />
      </label>
      <label class="auto-field">
        <span class="auto-label">Part of inverter</span>
        <select bind:value={efSiseli}>
          <option value="">— none (own device) —</option>
          {#each siseliInverters as inv (inv.device_id)}
            <option value={inv.device_sn || inv.device_id}
              >{inv.name || inv.device_sn || inv.device_id}</option
            >
          {/each}
        </select>
      </label>
      <fieldset class="auto-field roles-field" style="grid-column:1/-1" disabled={!efSiseli}>
        <legend class="auto-label">Roles when linked</legend>
        <span style="display:flex; gap:14px; flex-wrap:wrap">
          {#each EF_ROLES as r (r)}
            <label><input type="checkbox" bind:checked={efRoles[r]} /> {r}</label>
          {/each}
        </span>
        {#if !efSiseli}
          <span class="hint"
            >Pick “Part of inverter” first — roles only apply to a linked device.</span
          >
        {/if}
      </fieldset>
    </div>
    <div style="margin-top:12px; display:flex; gap:8px; flex-wrap:wrap">
      <button class="btn btn-primary" type="submit" disabled={busy}>
        {efEditing ? 'Update device' : 'Add device'}
      </button>
      {#if efEditing}
        <button
          class="btn btn-ghost"
          type="button"
          disabled={busy}
          onclick={() => {
            resetEfForm();
            efDeviceMsg = '';
          }}
        >
          Cancel
        </button>
      {/if}
    </div>
  </form>
  {#if efDeviceMsg}
    <p class="hint" style="margin-top:10px" role="status">{efDeviceMsg}</p>
  {/if}

  <h3 class="sub-head">Auto-reconnect</h3>
  <p class="hint" style="margin:0 0 10px">
    Restart the MQTT session when it stays connected but silent. Leave both times blank to allow
    any hour.
  </p>
  <form onsubmit={saveEcoflowReconnect}>
    <div class="settings-row">
      <label class="settings-label" for="ef-auto">
        <span class="settings-label-text">Enable auto-reconnect</span>
      </label>
      <div class="settings-control">
        <input id="ef-auto" type="checkbox" bind:checked={efAuto} />
      </div>
    </div>
    <div class="auto-form-grid">
      <label class="auto-field">
        <span class="auto-label">Window start</span>
        <input type="time" bind:value={efStart} />
      </label>
      <label class="auto-field">
        <span class="auto-label">Window end</span>
        <input type="time" bind:value={efEnd} />
      </label>
    </div>
    <button class="btn btn-primary" type="submit" style="margin-top:12px" disabled={busy}>
      Save reconnect settings
    </button>
  </form>
  {#if efReconnectMsg}
    <p class="hint" style="margin-top:10px" role="status">{efReconnectMsg}</p>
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
  .roles-field:disabled label {
    opacity: 0.55;
  }
</style>
