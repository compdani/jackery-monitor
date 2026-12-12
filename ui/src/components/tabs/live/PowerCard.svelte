<script lang="ts">
  import { onMount } from 'svelte';
  import { apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { createKasaPlugToggle } from '$lib/kasaToggle.svelte';

  // Mounted for every device so the Kasa plug state keeps refreshing in the
  // background; the card itself only shows for non-Siseli devices.
  let { show }: { show: boolean } = $props();

  const acCharge = createKasaPlugToggle({
    controllerName: 'smart-charge',
    configPath: '/smart_charge/config',
    revertWindow: '5 min',
  });
  const solarCharge = createKasaPlugToggle({
    controllerName: 'solar-charge',
    configPath: '/solar_charge/config',
    revertWindow: '30s',
  });

  const ports = ['ac', 'dc', 'usb', 'car'] as const;
  const wd = $derived(live.status?.inverter_watchdog);

  function portLabel(port: string): string {
    const on = live.portState(port);
    if (on === true) return 'ON';
    if (on === false) return 'OFF';
    return '—';
  }

  async function togglePort(port: string) {
    const cur = live.portState(port);
    if (cur == null) return;
    // Watchdog error dismiss on AC click
    if (port === 'ac' && wd?.error_message) {
      try {
        await apiPost('/inverter_watchdog/dismiss');
      } catch {
        /* ignore */
      }
    }
    await live.setOutput(port, !cur);
  }

  onMount(() => {
    void acCharge.refresh();
    void solarCharge.refresh();
    const kasaTimer = setInterval(() => {
      void acCharge.refresh();
      void solarCharge.refresh();
    }, 30_000);
    const unsub = live.onDeviceChange(() => {
      void acCharge.refresh();
      void solarCharge.refresh();
    });
    return () => {
      clearInterval(kasaTimer);
      unsub();
    };
  });
</script>

{#if show}
<section class="card" id="power-card">
  <div class="card-header">
    <h2>Power</h2>
    <span class="hint">Tap to switch on or off</span>
  </div>
  <div class="switches">
    {#each ports as port (port)}
      {@const on = live.portState(port)}
      <button
        class="switch"
        class:on={on === true}
        class:pending={live.pendingOutputs.has(port)}
        class:wd-warn={port === 'ac' && !!wd && (wd.consecutive_attempts ?? 0) > 0 && !wd.error_message}
        class:wd-err={port === 'ac' && !!wd?.error_message}
        data-port={port}
        type="button"
        title={port === 'ac' && wd?.error_message
          ? `${wd.error_message}\n\nClick AC to dismiss this error.`
          : port === 'ac' && wd && (wd.consecutive_attempts ?? 0) > 0
            ? `Inverter recovery in progress: cycle ${wd.consecutive_attempts}/2.`
            : ''}
        onclick={() => togglePort(port)}
      >
        <span class="sw-label">{port.toUpperCase()}</span>
        <span class="sw-state">{portLabel(port)}</span>
      </button>
    {/each}
    {#if !acCharge.hidden}
      <button
        class="switch"
        class:on={acCharge.isOn}
        class:pending={acCharge.pending}
        class:warn={acCharge.warn}
        type="button"
        title={acCharge.title}
        onclick={() => acCharge.toggle()}
      >
        <span class="sw-label">AC CHARGE</span>
        <span class="sw-state">{acCharge.stateLabel}</span>
      </button>
    {/if}
    {#if !solarCharge.hidden}
      <button
        class="switch"
        class:on={solarCharge.isOn}
        class:pending={solarCharge.pending}
        class:warn={solarCharge.warn}
        type="button"
        title={solarCharge.title}
        onclick={() => solarCharge.toggle()}
      >
        <span class="sw-label">DIVERT</span>
        <span class="sw-state">{solarCharge.stateLabel}</span>
      </button>
    {/if}
  </div>
</section>
{/if}
