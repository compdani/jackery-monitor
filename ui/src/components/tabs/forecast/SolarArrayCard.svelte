<script lang="ts">
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { KEYS, getString, setString } from '$lib/prefs';
  import { deviceQ } from './deviceQuery';

  type Props = {
    busy?: boolean;
    /** Called after the array or API key changes so the forecast can reload. */
    onchanged: () => Promise<void>;
  };
  let { busy = $bindable(false), onchanged }: Props = $props();

  let arrayCfg = $state({ declination: 30, azimuth: 0, kwp: 1 });
  let hasSolarKey = $state(false);
  let solarKey = $state('');
  let arrayHint = $state('');
  // Default collapsed unless the user explicitly expanded (same as Live packs).
  let arrayCollapsed = $state(getString(KEYS.forecastArrayCollapse) !== '0');

  const arraySummary = $derived.by(() => {
    const dec = arrayCfg.declination;
    const az = arrayCfg.azimuth;
    const kwp = arrayCfg.kwp;
    if (![dec, az, kwp].every((n) => n != null && Number.isFinite(Number(n)))) {
      return 'tilt / azimuth / kWp — click to edit';
    }
    const kwpStr = String(Number(Number(kwp).toFixed(2)));
    return `tilt ${dec}° · az ${az}° · ${kwpStr} kWp`;
  });

  async function loadArray() {
    try {
      const j = await api<{
        array?: { declination?: number; azimuth?: number; kwp?: number };
        has_key?: boolean;
      }>(`/forecast/solar_array${deviceQ()}`);
      const a = j.array || {};
      arrayCfg = {
        declination: a.declination ?? 30,
        azimuth: a.azimuth ?? 0,
        kwp: a.kwp ?? 1,
      };
      hasSolarKey = !!j.has_key;
    } catch {
      /* keep defaults */
    }
  }

  function toggleArrayCollapsed() {
    arrayCollapsed = !arrayCollapsed;
    setString(KEYS.forecastArrayCollapse, arrayCollapsed ? '1' : '0');
  }

  async function inferArray() {
    busy = true;
    arrayHint = 'Inferring from last 14 days of solar vs GHI…';
    try {
      const j = await apiPost<{
        declination?: number;
        azimuth?: number;
        kwp?: number;
        confidence?: string;
        correlation?: number;
        n_samples?: number;
        notes?: string;
      }>(`/forecast/solar_array/infer${deviceQ()}`);
      arrayCfg = {
        declination: j.declination ?? arrayCfg.declination,
        azimuth: j.azimuth ?? arrayCfg.azimuth,
        kwp: j.kwp ?? arrayCfg.kwp,
      };
      const bits: string[] = [];
      if (j.confidence) bits.push(`${j.confidence} confidence`);
      if (j.correlation != null) bits.push(`r=${j.correlation}`);
      if (j.n_samples != null) bits.push(`${j.n_samples} hours`);
      arrayHint =
        (j.notes || 'Filled from history') +
        (bits.length ? ` (${bits.join(' · ')})` : '') +
        ' — Save to apply.';
    } catch (err) {
      arrayHint = err instanceof Error ? err.message : 'Infer failed';
    } finally {
      busy = false;
    }
  }

  async function saveArray() {
    busy = true;
    arrayHint = 'Saving…';
    try {
      const sn = live.activeDeviceSn();
      const j = await apiPost<{
        declination?: number;
        azimuth?: number;
        kwp?: number;
      }>('/forecast/solar_array', {
        declination: arrayCfg.declination,
        azimuth: arrayCfg.azimuth,
        kwp: arrayCfg.kwp,
        device_sn: sn,
      });
      arrayHint = `Saved · tilt ${j.declination ?? arrayCfg.declination}° · az ${j.azimuth ?? arrayCfg.azimuth}° · ${j.kwp ?? arrayCfg.kwp} kWp`;
      await onchanged();
    } catch (err) {
      arrayHint = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function saveSolarKey() {
    const key = solarKey.trim();
    if (!key) {
      arrayHint = 'Paste an API key first.';
      return;
    }
    busy = true;
    try {
      await apiPost('/forecast/solar_key', { api_key: key });
      solarKey = '';
      hasSolarKey = true;
      arrayHint = 'API key saved.';
      await onchanged();
    } catch {
      arrayHint = 'Could not save key.';
    } finally {
      busy = false;
    }
  }

  async function clearSolarKey() {
    busy = true;
    try {
      await api('/forecast/solar_key', { method: 'DELETE' });
      hasSolarKey = false;
      arrayHint = 'API key cleared.';
      await onchanged();
    } catch (err) {
      arrayHint = err instanceof Error ? err.message : 'Clear failed';
    } finally {
      busy = false;
    }
  }

  onMount(() => {
    void loadArray();
    return live.onDeviceChange(() => void loadArray());
  });
</script>

<section class="card collapsible solar-array-card" class:collapsed={arrayCollapsed} id="solar-array-card">
  <div
    class="card-header collapsible-header"
    id="solar-array-toggle"
    role="button"
    tabindex="0"
    aria-expanded={!arrayCollapsed}
    aria-controls="solar-array-body"
    onclick={toggleArrayCollapsed}
    onkeydown={(e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        toggleArrayCollapsed();
      }
    }}
  >
    <h2>Solar array</h2>
    <span class="hint">{arraySummary}</span>
    <span class="collapsible-chevron" aria-hidden="true">▾</span>
  </div>
  <div id="solar-array-body" class="solar-array-body">
    <p class="hint" style="margin:0 0 12px">
      Public estimate covers today + 1 day (12 calls/hour). A personal API key extends the horizon.
      Remaining hours of the 7-day chart still use Open-Meteo × learned k.
      Infer from history guesses tilt, azimuth, and kWp from your last 14 days of solar vs GHI — check the numbers before saving.
    </p>
    <div class="settings-row">
      <label class="settings-label" for="fs-dec">
        <span class="settings-label-text">Tilt (declination)</span>
        <span class="settings-hint">0 = flat, 90 = vertical, degrees from the ground.</span>
      </label>
      <div class="settings-control">
        <input
          id="fs-dec"
          class="forecast-input"
          type="number"
          min="0"
          max="90"
          step="1"
          bind:value={arrayCfg.declination}
          placeholder="0–90"
        />
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="fs-az">
        <span class="settings-label-text">Azimuth</span>
        <span class="settings-hint">Forecast.Solar: −180…180. 0 = south, −90 = east, 90 = west.</span>
      </label>
      <div class="settings-control">
        <input
          id="fs-az"
          class="forecast-input"
          type="number"
          min="-180"
          max="180"
          step="1"
          bind:value={arrayCfg.azimuth}
          placeholder="0 = S"
        />
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="fs-kwp">
        <span class="settings-label-text">Array size (kWp)</span>
        <span class="settings-hint">Installed DC capacity feeding this Jackery.</span>
      </label>
      <div class="settings-control">
        <input
          id="fs-kwp"
          class="forecast-input"
          type="number"
          min="0.01"
          max="100"
          step="0.01"
          bind:value={arrayCfg.kwp}
          placeholder="kWp"
        />
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="fs-key">
        <span class="settings-label-text">Forecast.Solar API key</span>
        <span class="settings-hint">Optional. Leave blank to use the public estimate URL.</span>
      </label>
      <div class="settings-control forecast-key-row">
        <input
          id="fs-key"
          class="forecast-input"
          type="password"
          autocomplete="off"
          bind:value={solarKey}
          placeholder="optional"
        />
        <span class="hint">{hasSolarKey ? 'key saved' : 'no key'}</span>
        <button class="btn btn-ghost btn-small" type="button" disabled={busy} onclick={saveSolarKey}>
          Save key
        </button>
        <button class="btn btn-ghost btn-small" type="button" disabled={busy} onclick={clearSolarKey}>
          Clear
        </button>
      </div>
    </div>
    <div class="forecast-config-actions">
      <button class="btn btn-ghost" type="button" disabled={busy} onclick={inferArray}>
        Infer from history
      </button>
      <button class="btn btn-primary" type="button" disabled={busy} onclick={saveArray}>
        Save array
      </button>
    </div>
    {#if arrayHint}
      <p class="hint" id="fs-array-hint" role="status">{arrayHint}</p>
    {/if}
  </div>
</section>
