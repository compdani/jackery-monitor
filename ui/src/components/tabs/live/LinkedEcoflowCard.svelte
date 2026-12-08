<script lang="ts">
  import { onMount } from 'svelte';
  import { apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { KEYS, getString, readTempUnit, setString } from '$lib/prefs';
  import { viewingSiseli } from '$lib/siseli';
  import { BusyKeys, PendingMap } from '$lib/pending.svelte';
  import type { LinkedEcoflow } from '$lib/types';
  import { packTemp as packTempIn } from './packs';

  const tempUnit = readTempUnit();
  const packTemp = (c: number | null | undefined) => packTempIn(c, tempUnit);

  let ecoflowCollapsed = $state(getString(KEYS.ecoflowCollapse) !== '0');
  let ecoflowReconnectBusy = $state(false);
  /** Short-lived optimistic EcoFlow output states, keyed `${sn}:${port}` (10 s). */
  const efOverride = new PendingMap<boolean>();
  const efBusy = new BusyKeys();

  const t = $derived(live.status?.telemetry ?? null);
  // ---- Siseli / JJN chrome (mirrors vanilla applySiseliChrome) ----
  const isSiseli = $derived(viewingSiseli(live.status));
  const linkedEf = $derived<LinkedEcoflow[]>(
    isSiseli && Array.isArray(t?.linked_ecoflow) ? t!.linked_ecoflow! : [],
  );
  const linkedEfFresh = $derived(linkedEf.filter((u) => u.fresh).length);
  const linkedEfSummary = $derived(
    linkedEf.length === 1
      ? `${linkedEf[0].alias || 'EcoFlow'}${linkedEfFresh ? '' : ' · stale'}`
      : `${linkedEf.length} units · ${linkedEfFresh} live`,
  );
  const efPorts = ['ac', 'dc'] as const;

  function toggleEcoflowCollapsed() {
    ecoflowCollapsed = !ecoflowCollapsed;
    setString(KEYS.ecoflowCollapse, ecoflowCollapsed ? '1' : '0');
  }

  function efOn(u: LinkedEcoflow, port: 'ac' | 'dc'): boolean {
    const o = efOverride.get(`${u.sn}:${port}`);
    if (o !== undefined) return o;
    return !!(port === 'ac' ? u.telemetry?.ac_on : u.telemetry?.dc_on);
  }

  async function toggleLinkedEcoflow(u: LinkedEcoflow, port: 'ac' | 'dc') {
    const sn = String(u.sn || '');
    if (!sn) return;
    const k = `${sn}:${port}`;
    if (efBusy.has(k)) return;
    const turnOn = !efOn(u, port);
    if (port === 'ac' && !turnOn) {
      if (!confirm('Turn EcoFlow AC output OFF? Anything plugged in will lose power.')) return;
    }
    await efBusy.run(k, async () => {
      const ok = await live.setOutput(port, turnOn, sn);
      if (ok) efOverride.set(k, turnOn, 10_000);
    });
  }

  async function reconnectEcoflowMqtt() {
    if (ecoflowReconnectBusy) return;
    ecoflowReconnectBusy = true;
    try {
      await apiPost('/ecoflow/reconnect');
    } catch (err) {
      live.showAlert(`EcoFlow reconnect failed: ${err instanceof Error ? err.message : err}`);
    } finally {
      setTimeout(() => (ecoflowReconnectBusy = false), 800);
    }
  }

  onMount(() => live.onDeviceChange(() => efOverride.clear()));
</script>

{#if isSiseli && linkedEf.length}
  <section
    id="linked-ecoflow-card"
    class="card collapsible"
    class:collapsed={ecoflowCollapsed}
  >
    <div
      class="card-header collapsible-header"
      id="linked-ecoflow-toggle"
      role="button"
      tabindex="0"
      aria-expanded={!ecoflowCollapsed}
      aria-controls="linked-ecoflow-body"
      onclick={toggleEcoflowCollapsed}
      onkeydown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          toggleEcoflowCollapsed();
        }
      }}
    >
      <h2>EcoFlow</h2>
      <span class="hint">{linkedEfSummary}</span>
      <span class="collapsible-chevron" aria-hidden="true">▾</span>
    </div>
    <div id="linked-ecoflow-body" class="linked-ecoflow-body">
      {#each linkedEf as u, i (u.sn || i)}
        {@const et = u.telemetry || {}}
        {@const d = u.detail || {}}
        {@const socNum = et.battery_percent != null ? Math.round(et.battery_percent) : null}
        {@const status =
          ({ 0: 'idle', 1: 'discharging', 2: 'charging' } as Record<number, string>)[
            Number(et.battery_status)
          ] || '—'}
        {@const temp = packTemp(et.battery_temp_c)}
        <div class="linked-ecoflow-unit">
          <div class="card-header" style="margin-bottom:8px">
            <strong>{u.alias || u.sn || 'EcoFlow'}</strong>
            <span class="hint">{(u.roles || []).join(', ') || 'linked'}{u.fresh ? '' : ' · stale'}</span>
          </div>
          <div class="linked-ecoflow-batt">
            <span class="pack-bar">
              <span
                class="pack-bar-fill"
                style="width:{socNum != null ? Math.max(0, Math.min(100, socNum)) : 0}%"
              ></span>
            </span>
            <span class="pack-soc">{socNum ?? '—'}<small>%</small></span>
            <span class="pack-temp">{temp?.text ?? '—'}</span>
          </div>
          <div class="linked-ecoflow-grid">
            <div class="linked-ecoflow-stat">
              <span class="stat-label">Status</span><span class="stat-value">{status}</span>
            </div>
            <div class="linked-ecoflow-stat">
              <span class="stat-label">Solar</span>
              <span class="stat-value">{Math.round(Number(et.solar_input_w) || 0)} W</span>
            </div>
            <div class="linked-ecoflow-stat">
              <span class="stat-label">Output</span>
              <span class="stat-value">{Math.round(Number(et.output_power_w) || 0)} W</span>
            </div>
            <div class="linked-ecoflow-stat">
              <span class="stat-label">Input</span>
              <span class="stat-value">{Math.round(Number(et.input_power_w) || 0)} W</span>
            </div>
            <div class="linked-ecoflow-stat">
              <span class="stat-label">AC in</span>
              <span class="stat-value">{Math.round(Number(et.ac_input_w) || 0)} W</span>
            </div>
            {#if d.pow_get_pv != null}
              <div class="linked-ecoflow-stat">
                <span class="stat-label">PV1</span>
                <span class="stat-value">{Math.round(d.pow_get_pv)} W</span>
              </div>
            {/if}
            {#if d.pow_get_pv2 != null}
              <div class="linked-ecoflow-stat">
                <span class="stat-label">PV2</span>
                <span class="stat-value">{Math.round(d.pow_get_pv2)} W</span>
              </div>
            {/if}
          </div>
          <div class="switches linked-ecoflow-switches">
            {#each efPorts as port (port)}
              {@const on = efOn(u, port)}
              {@const busy = efBusy.has(`${u.sn}:${port}`)}
              <button
                class="switch"
                class:on
                class:pending={busy}
                type="button"
                disabled={!u.fresh || busy}
                onclick={() => toggleLinkedEcoflow(u, port)}
              >
                <span class="sw-label">{port.toUpperCase()}</span>
                <span class="sw-state">{busy ? '…' : on ? 'ON' : 'OFF'}</span>
              </button>
            {/each}
            {#if i === 0}
              <button
                id="linked-ecoflow-reconnect"
                type="button"
                class="btn btn-ghost btn-small linked-ecoflow-reconnect"
                title="Restart EcoFlow MQTT session"
                disabled={ecoflowReconnectBusy}
                onclick={reconnectEcoflowMqtt}
              >
                Reconnect
              </button>
            {/if}
          </div>
        </div>
      {/each}
    </div>
  </section>
{/if}
