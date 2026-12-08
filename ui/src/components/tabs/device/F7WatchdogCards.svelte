<script lang="ts">
  import { api, apiPost, ApiError } from '$lib/api';
  import { collapsible } from '$lib/actions/collapsible';

  let {
    activeSn,
    isJackery,
  }: {
    activeSn: string;
    isJackery: boolean;
  } = $props();

  let busy = $state(false);
  let f7Enabled = $state(false);
  let f7Cooldown = $state(30);
  let f7Pulse = $state(5);
  let f7Msg = $state('');
  let f7Daylight = $state(false);

  let watchdogEnabled = $state(false);
  let watchdogStatus = $state('');
  let watchdogBusy = $state(false);
  let watchdogApplicable = $state(false);

  function snQ() {
    return activeSn ? `?device_sn=${encodeURIComponent(activeSn)}` : '';
  }

  function watchdogStatusText(source?: string) {
    return source === 'user' ? 'Saved for this device' : 'Default for this model';
  }

  async function loadF7() {
    try {
      const j = await api<{
        config?: { enabled?: boolean; cooldown_min?: number; pulse_s?: number };
        in_daylight?: boolean;
      }>(`/f7_ac_reset/config${snQ()}`);
      const cfg = j.config || {};
      f7Enabled = !!cfg.enabled;
      f7Cooldown = Number(cfg.cooldown_min ?? 30);
      f7Pulse = Number(cfg.pulse_s ?? 5);
      f7Daylight = !!j.in_daylight;
    } catch (err) {
      f7Msg = err instanceof Error ? err.message : 'F7 load failed';
    }
  }

  async function loadWatchdogConfig() {
    try {
      const j = await api<{
        enabled?: boolean;
        source?: 'user' | 'default';
      }>(`/inverter_watchdog/config${snQ()}`);
      watchdogApplicable = true;
      watchdogEnabled = !!j.enabled;
      watchdogStatus = watchdogStatusText(j.source);
    } catch (err) {
      const status = err instanceof ApiError ? err.status : 0;
      const msg = err instanceof Error ? err.message : '';
      if (
        status === 400 ||
        status === 404 ||
        /Jackery devices only|AC auto recovery|no active device/i.test(msg)
      ) {
        watchdogApplicable = false;
        watchdogEnabled = false;
        watchdogStatus = '';
        return;
      }
      watchdogApplicable = false;
      watchdogEnabled = false;
      watchdogStatus = msg || 'Watchdog load failed';
    }
  }

  // Reload whenever the viewed device (activeSn) changes, including first mount.
  $effect(() => {
    void activeSn;
    void Promise.all([loadF7(), loadWatchdogConfig()]);
  });

  async function saveF7(e: SubmitEvent) {
    e.preventDefault();
    if (!activeSn) {
      f7Msg = 'No active device.';
      return;
    }
    busy = true;
    f7Msg = 'Saving…';
    try {
      await apiPost(`/f7_ac_reset/config?device_sn=${encodeURIComponent(activeSn)}`, {
        device_sn: activeSn,
        enabled: f7Enabled,
        cooldown_min: f7Cooldown,
        pulse_s: f7Pulse,
      });
      f7Msg = 'F7 AC reset saved.';
      await loadF7();
    } catch (err) {
      f7Msg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function saveWatchdogConfig() {
    if (!activeSn) {
      watchdogStatus = 'No active device.';
      return;
    }
    watchdogBusy = true;
    try {
      const j = await api<{
        enabled?: boolean;
        source?: 'user' | 'default';
      }>('/inverter_watchdog/config', {
        method: 'PUT',
        body: JSON.stringify({ device_sn: activeSn, enabled: watchdogEnabled }),
      });
      watchdogEnabled = !!j.enabled;
      watchdogStatus = watchdogStatusText(j.source);
    } catch (err) {
      watchdogStatus = err instanceof Error ? err.message : 'Save failed';
      await loadWatchdogConfig();
    } finally {
      watchdogBusy = false;
    }
  }
</script>

{#if isJackery}
  <section class="card device-card" use:collapsible={{ key: 'f7-ac-reset' }}>
    <div class="card-header">
      <h2>F7 AC reset</h2>
      <span class="hint">{f7Daylight ? 'daylight' : 'night'} · {f7Enabled ? 'on' : 'off'}</span>
    </div>
    <p class="hint" style="margin:6px 0 12px">
      Pulse AC off briefly when F7 error is stuck during daylight.
    </p>
    <form onsubmit={saveF7}>
      <div class="settings-row">
        <label class="settings-label" for="f7-en">
          <span class="settings-label-text">Enabled</span>
        </label>
        <div class="settings-control">
          <input id="f7-en" type="checkbox" bind:checked={f7Enabled} />
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="f7-cd">
          <span class="settings-label-text">Cooldown (min)</span>
        </label>
        <div class="settings-control">
          <input
            id="f7-cd"
            class="forecast-input"
            type="number"
            min="1"
            max="1440"
            bind:value={f7Cooldown}
          />
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="f7-pulse">
          <span class="settings-label-text">Pulse (s)</span>
        </label>
        <div class="settings-control">
          <input
            id="f7-pulse"
            class="forecast-input"
            type="number"
            min="1"
            max="60"
            bind:value={f7Pulse}
          />
        </div>
      </div>
      <button class="btn btn-primary" type="submit" style="margin-top:8px" disabled={busy}>
        Save F7 config
      </button>
    </form>
    {#if f7Msg}
      <p class="hint" style="margin-top:10px" role="status">{f7Msg}</p>
    {/if}
  </section>
{/if}

{#if watchdogApplicable}
  <section class="card device-card" use:collapsible={{ key: 'ac-auto-recovery' }}>
    <div class="card-header">
      <h2>AC auto recovery</h2>
      <span class="hint">{watchdogEnabled ? 'on' : 'off'}</span>
    </div>
    <p class="hint" style="margin:6px 0 12px">
      When AC output collapses while the port still claims ON (hardware trip), briefly cycle AC
      off/on to recover. Defaults on for Explorer 5000 Plus; off for other Jackery models.
    </p>
    <div class="settings-row">
      <label class="settings-label" for="wd-keep-ac">
        <span class="settings-label-text">Keep AC output on</span>
      </label>
      <div class="settings-control">
        <input
          id="wd-keep-ac"
          type="checkbox"
          bind:checked={watchdogEnabled}
          disabled={watchdogBusy}
          onchange={saveWatchdogConfig}
        />
      </div>
    </div>
    {#if watchdogStatus}
      <p class="hint" style="margin-top:10px" role="status">{watchdogStatus}</p>
    {/if}
  </section>
{/if}
