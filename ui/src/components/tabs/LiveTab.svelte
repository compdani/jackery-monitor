<script lang="ts">
  import { live } from '$lib/stores/live.svelte';
  import { attachCanvasChart, drawLiveChart } from '$lib/charts/canvas';
  import BatteryPacksCard from './live/BatteryPacksCard.svelte';
  import FleetStrip from './live/FleetStrip.svelte';
  import HeroGrid from './live/HeroGrid.svelte';
  import LinkedEcoflowCard from './live/LinkedEcoflowCard.svelte';
  import PinnedSiseliControls from './live/PinnedSiseliControls.svelte';
  import PollingCard from './live/PollingCard.svelte';
  import PowerCard from './live/PowerCard.svelte';
  import SiseliPanelsCard from './live/SiseliPanelsCard.svelte';
  import TeslaSessionCard from './automation/TeslaSessionCard.svelte';
  import ChartLegend from '../shared/ChartLegend.svelte';
  import { viewingSiseli } from '$lib/siseli';

  // Each card owns its state, timers and device-change resets; see ./live/.
  const t = $derived(live.status?.telemetry ?? null);
  const history = $derived(live.status?.history ?? t?.history ?? []);
  // ---- Siseli / JJN chrome (mirrors vanilla applySiseliChrome) ----
  const isSiseli = $derived(viewingSiseli(live.status));

  const chartInput = $derived(
    live.status
      ? {
          ...live.status,
          history,
          deviceKey: live.selectedDeviceId ?? live.activeDeviceSn() ?? '',
        }
      : null,
  );

  const renderLiveChart = (data: typeof chartInput, canvas: HTMLCanvasElement) => {
    if (data) drawLiveChart(data, canvas);
  };
</script>

<section class="tab-panel">
  <FleetStrip />

  <HeroGrid />

  {#if isSiseli}
    <SiseliPanelsCard />
  {/if}

  <PowerCard show={!isSiseli} />

  <PinnedSiseliControls />

  <TeslaSessionCard compact />

  <BatteryPacksCard />

  <LinkedEcoflowCard />

  <section class="card">
    <div class="card-header"><h2>Power last 6 hours</h2></div>
    <ChartLegend
      chart="live"
      items={[
        { key: 'output', label: 'Output', swatch: 'lg-out' },
        { key: 'input', label: 'Input', swatch: 'lg-in' },
        { key: 'battery', label: 'Battery %', swatch: 'lg-bat' },
      ]}
    />
    <canvas id="chart-live" class="chart" {@attach attachCanvasChart(renderLiveChart, chartInput)}></canvas>
  </section>

  <PollingCard />
</section>
