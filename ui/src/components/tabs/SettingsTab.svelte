<script lang="ts">
  import ElectricityRatesSettings from "./ElectricityRatesSettings.svelte";
  import LocalBackups from "./LocalBackups.svelte";
  import RawCaptureSettings from "./RawCaptureSettings.svelte";
  import TeslaSettings from "./TeslaSettings.svelte";
  import IntelligenceSettings from './settings/IntelligenceSettings.svelte';
  import { createIntelligence } from './settings/intelligence.svelte';
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import {
    KEYS,
    getString,
    setString,
    settingsCollapseKey,
    readTempUnit,
    writeTempUnit,
    isKeepAwakeOn,
    setKeepAwake,
    type TempUnit,
  } from '$lib/prefs';
  import { setMode, userPrefersMode } from 'mode-watcher';
  import * as ToggleGroup from '$lib/components/ui/toggle-group/index.js';

  type SettingSpec = {
    key: string;
    label?: string;
    hint?: string;
    value?: number | string | boolean;
    default?: number | string | boolean;
    min?: number;
    max?: number;
    step?: number;
  };

  type Subtab = 'general' | 'intelligence' | 'rates' | 'tesla' | 'backup';
  let subtab = $state<Subtab>(
    (getString(KEYS.settingsSubtab, 'general') as Subtab) || 'general',
  );
  let settings = $state.raw<SettingSpec[]>([]);
  let values = $state<Record<string, string | number>>({});
  let settingsMsg = $state('');
  let tempUnit = $state<TempUnit>(readTempUnit());
  let keepAwake = $state(isKeepAwakeOn());
  let keepAwakeStatus = $state('');
  let wakeLock: WakeLockSentinel | null = null;


  let collapsed = $state<Record<string, boolean>>({});
  let busy = $state(false);

  const ai = createIntelligence({
    get busy() {
      return busy;
    },
    set busy(v) {
      busy = v;
    },
    isCollapsed,
    toggleCollapse,
  });

  function setSubtab(name: Subtab) {
    subtab = name;
    setString(KEYS.settingsSubtab, name);
  }

  function isCollapsed(key: string, defaultCollapsed = false) {
    if (key in collapsed) return collapsed[key];
    return getString(settingsCollapseKey(key), defaultCollapsed ? '1' : '0') === '1';
  }

  function toggleCollapse(key: string) {
    const next = !isCollapsed(key);
    collapsed = { ...collapsed, [key]: next };
    setString(settingsCollapseKey(key), next ? '1' : '0');
  }

  async function loadSettings() {
    try {
      const j = await api<{ settings?: SettingSpec[] }>('/settings');
      settings = j.settings || [];
      const next: Record<string, string | number> = {};
      for (const s of settings) {
        next[s.key] = (s.value ?? s.default ?? '') as string | number;
      }
      values = next;
    } catch (err) {
      settingsMsg = err instanceof Error ? err.message : 'Failed to load settings';
    }
  }

  onMount(() => {
    loadSettings();
    ai.load();
    if (keepAwake) requestWake();
  });

  async function saveSettings(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    settingsMsg = '';
    try {
      const body: Record<string, number> = {};
      for (const [k, v] of Object.entries(values)) {
        const n = typeof v === 'number' ? v : parseFloat(String(v));
        if (Number.isFinite(n)) body[k] = n;
      }
      await apiPost('/settings', body);
      settingsMsg = 'Saved.';
      await loadSettings();
    } catch (err) {
      settingsMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  function setTemp(unit: TempUnit) {
    tempUnit = unit;
    writeTempUnit(unit);
  }

  async function requestWake() {
    keepAwakeStatus = '';
    try {
      if (!('wakeLock' in navigator)) {
        keepAwakeStatus = 'Wake Lock not supported in this browser.';
        return;
      }
      wakeLock = await navigator.wakeLock.request('screen');
      wakeLock.addEventListener('release', () => {
        keepAwakeStatus = 'Wake lock released.';
      });
      keepAwakeStatus = 'Screen stay-awake active.';
    } catch (err) {
      keepAwakeStatus = err instanceof Error ? err.message : 'Wake lock failed';
    }
  }

  async function onKeepAwakeChange() {
    setKeepAwake(keepAwake);
    if (keepAwake) await requestWake();
    else {
      try {
        await wakeLock?.release();
      } catch {
        /* ignore */
      }
      wakeLock = null;
      keepAwakeStatus = '';
    }
  }

</script>

<section class="tab-panel">
  <div class="settings-subtabs" role="tablist" aria-label="Settings sections">
    {#each ['general', 'intelligence', 'rates', 'tesla', 'backup'] as name (name)}
      <button
        class="settings-subtab"
        class:on={subtab === name}
        type="button"
        role="tab"
        onclick={() => setSubtab(name as Subtab)}
      >
        {name[0].toUpperCase() + name.slice(1)}
      </button>
    {/each}
  </div>

  {#if subtab === 'general'}
    <section
      class="card device-card collapsible"
      class:collapsed={isCollapsed('runtime')}
      data-settings-collapse-key="runtime"
    >
      <div
        class="card-header collapsible-header"
        role="button"
        tabindex="0"
        onclick={() => toggleCollapse('runtime')}
        onkeydown={(e) => e.key === 'Enter' && toggleCollapse('runtime')}
      >
        <h2>Runtime settings</h2>
        {#if settingsMsg}<span class="hint">{settingsMsg}</span>{/if}
        <span class="collapsible-chevron" aria-hidden="true">▾</span>
      </div>
      {#if !isCollapsed('runtime')}
        <p class="hint" style="margin:6px 0 16px">
          Changes persist to <code>/data/settings.json</code> and apply on the next poll cycle.
        </p>
        <form onsubmit={saveSettings}>
          <div class="settings-fields">
            {#if !settings.length}<p class="hint">{settingsMsg || 'Loading settings…'}</p>{/if}
            {#each settings as s (s.key)}
              <div class="settings-row">
                <label class="settings-label" for={`set-${s.key}`}>
                  <span class="settings-label-text">{s.label || s.key}</span>
                  {#if s.hint}<span class="settings-hint">{s.hint}</span>{/if}
                </label>
                <div class="settings-control">
                  <input
                    id={`set-${s.key}`}
                    type="number"
                    min={s.min}
                    max={s.max}
                    step={s.step ?? 'any'}
                    bind:value={values[s.key]}
                  />
                </div>
              </div>
            {/each}
          </div>
          <div style="margin-top:16px; display:flex; gap:8px; align-items:center">
            <button class="btn btn-primary" type="submit" disabled={busy}>Save</button>
            <button class="btn btn-ghost" type="button" disabled={busy} onclick={loadSettings}>
              Reload
            </button>
          </div>
        </form>
      {/if}
    </section>

    <section
      class="card device-card collapsible"
      class:collapsed={isCollapsed('display', true)}
      data-settings-collapse-key="display"
    >
      <div
        class="card-header collapsible-header"
        role="button"
        tabindex="0"
        onclick={() => toggleCollapse('display')}
        onkeydown={(e) => e.key === 'Enter' && toggleCollapse('display')}
      >
        <h2>Display</h2>
        <span class="hint">
          {tempUnit === 'F' ? '°F' : '°C'} · {userPrefersMode.current ?? 'system'}
        </span>
        <span class="collapsible-chevron" aria-hidden="true">▾</span>
      </div>
      {#if !isCollapsed('display', true)}
        <label class="keep-awake-row">
          <input type="checkbox" bind:checked={keepAwake} onchange={onKeepAwakeChange} />
          <span>Keep screen on</span>
          <span class="hint">{keepAwakeStatus}</span>
        </label>
        <div class="temp-unit-row" style="margin-top:14px">
          <span>Temperature</span>
          <div class="temp-unit-pills" role="radiogroup" aria-label="Temperature unit">
            <button
              class="temp-pill"
              class:on={tempUnit === 'C'}
              type="button"
              role="radio"
              aria-checked={tempUnit === 'C'}
              onclick={() => setTemp('C')}
            >
              °C
            </button>
            <button
              class="temp-pill"
              class:on={tempUnit === 'F'}
              type="button"
              role="radio"
              aria-checked={tempUnit === 'F'}
              onclick={() => setTemp('F')}
            >
              °F
            </button>
          </div>
        </div>
        <div class="temp-unit-row" style="margin-top:14px">
          <span>Theme</span>
          <ToggleGroup.Root
            type="single"
            value={userPrefersMode.current ?? 'system'}
            onValueChange={(v) => {
              if (v === 'light' || v === 'dark' || v === 'system') setMode(v);
            }}
            variant="outline"
            size="sm"
            aria-label="Color theme"
          >
            <ToggleGroup.Item value="light" aria-label="Light">Light</ToggleGroup.Item>
            <ToggleGroup.Item value="dark" aria-label="Dark">Dark</ToggleGroup.Item>
            <ToggleGroup.Item value="system" aria-label="System">System</ToggleGroup.Item>
          </ToggleGroup.Root>
        </div>
      {/if}
    </section>
  {/if}

  {#if subtab === 'intelligence'}
    <IntelligenceSettings {ai} />
  {/if}

  {#if subtab === 'rates'}
    <ElectricityRatesSettings
      collapsed={isCollapsed('cost')}
      onToggleCollapse={() => toggleCollapse('cost')}
    />
  {/if}

  {#if subtab === 'tesla'}
    <TeslaSettings />
  {/if}

  {#if subtab === 'backup'}
    <LocalBackups />
    <RawCaptureSettings />
  {/if}
</section>
