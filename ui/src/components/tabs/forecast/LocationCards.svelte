<script lang="ts">
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import type { GeoHit } from './types';

  type Props = {
    /** Shared with the other Forecast cards: disables their actions while one runs. */
    busy?: boolean;
    /** Status line rendered on the Forecast chart card. */
    msg?: string;
    /** Called after a location is saved so the forecast can reload. */
    onsaved: () => Promise<void>;
  };
  let { busy = $bindable(false), msg = $bindable(''), onsaved }: Props = $props();

  let loc = $state.raw<{
    latitude?: number;
    longitude?: number;
    label?: string;
  } | null>(null);
  let geoQ = $state('');
  let geoHits = $state.raw<GeoHit[]>([]);
  let lat = $state('');
  let lon = $state('');
  let showManual = $state(false);

  const needsConfig = $derived(!loc?.latitude || !loc?.longitude);

  async function loadLocation() {
    try {
      loc = await api('/location');
      if (loc?.latitude != null) lat = String(loc.latitude);
      if (loc?.longitude != null) lon = String(loc.longitude);
    } catch {
      loc = null;
    }
  }

  async function geocode() {
    const q = geoQ.trim();
    if (!q) return;
    busy = true;
    msg = '';
    try {
      const j = await api<{ results?: GeoHit[] }>(
        `/location/geocode?q=${encodeURIComponent(q)}&count=6`,
      );
      geoHits = j.results || [];
      if (!geoHits.length) msg = 'No matches.';
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Geocode failed';
    } finally {
      busy = false;
    }
  }

  async function saveLocation(latitude: number, longitude: number, label?: string) {
    busy = true;
    msg = '';
    try {
      loc = await apiPost('/location', { latitude, longitude, label });
      showManual = false;
      msg = 'Location saved.';
      await onsaved();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function saveCoords() {
    const latitude = parseFloat(lat);
    const longitude = parseFloat(lon);
    if (!Number.isFinite(latitude) || !Number.isFinite(longitude)) {
      msg = 'Enter valid lat/lon.';
      return;
    }
    await saveLocation(latitude, longitude);
  }

  async function useBrowserGeo() {
    if (!navigator.geolocation) {
      msg = 'Geolocation not available.';
      showManual = true;
      return;
    }
    busy = true;
    navigator.geolocation.getCurrentPosition(
      async (pos) => {
        await saveLocation(pos.coords.latitude, pos.coords.longitude, 'Browser location');
        busy = false;
      },
      () => {
        msg = 'Location permission denied — set manually.';
        showManual = true;
        busy = false;
      },
      { enableHighAccuracy: false, timeout: 10000 },
    );
  }

  onMount(() => {
    void loadLocation();
  });
</script>

{#if needsConfig}
  <section class="card">
    <h2>Allow location to enable forecasts</h2>
    <p class="hint">
      The forecaster needs your approximate location, then pulls solar irradiance and
      projects SOC from your array + load history.
    </p>
    <div class="forecast-geo-actions">
      <button class="btn btn-primary" type="button" disabled={busy} onclick={useBrowserGeo}>
        Use my location
      </button>
      <button class="btn btn-ghost" type="button" onclick={() => (showManual = true)}>
        Set manually
      </button>
    </div>
  </section>
{/if}

{#if showManual || !needsConfig}
  <section class="card" class:loc-compact={!showManual && !needsConfig}>
    <div class="card-header">
      <h2>Location</h2>
      {#if loc?.latitude != null}
        <span class="hint loc-current">{loc.label || `${loc.latitude}, ${loc.longitude}`}</span>
      {/if}
      {#if !needsConfig}
        <button class="btn btn-ghost btn-small" type="button" onclick={() => (showManual = !showManual)}>
          {showManual ? 'Hide' : 'Change'}
        </button>
      {/if}
    </div>
    {#if showManual || needsConfig}
      <div class="manual-loc-pane">
        <input
          class="device-select"
          type="text"
          bind:value={geoQ}
          placeholder="e.g. San Jose, CA"
          style="width:100%; max-width:360px"
        />
        <button class="btn btn-ghost" type="button" disabled={busy} onclick={geocode}>Search</button>
        <ul class="manual-loc-results">
          {#each geoHits as hit, i (`${hit.latitude}-${hit.longitude}-${i}`)}
            <li>
              <button
                type="button"
                class="btn btn-ghost"
                style="text-align:left"
                onclick={() =>
                  saveLocation(
                    hit.latitude,
                    hit.longitude,
                    hit.label || [hit.name, hit.admin1, hit.country].filter(Boolean).join(', '),
                  )}
              >
                {hit.label || [hit.name, hit.admin1, hit.country].filter(Boolean).join(', ')}
                <span class="hint"> ({hit.latitude}, {hit.longitude})</span>
              </button>
            </li>
          {/each}
        </ul>
        <div class="manual-loc-coord-row" style="margin-top:12px">
          <label>
            <span class="settings-label-text">Latitude</span>
            <input class="device-select" type="number" step="0.0001" bind:value={lat} style="width:140px" />
          </label>
          <label>
            <span class="settings-label-text">Longitude</span>
            <input class="device-select" type="number" step="0.0001" bind:value={lon} style="width:140px" />
          </label>
          <button class="btn btn-primary" type="button" disabled={busy} onclick={saveCoords}>Save</button>
        </div>
      </div>
    {/if}
  </section>
{/if}

<style>
  .loc-current { margin-right: auto; }
  .loc-compact { padding-top: 10px; padding-bottom: 10px; }
  .loc-compact .card-header { margin-bottom: 0; flex-wrap: nowrap; }
</style>
