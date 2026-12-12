<script lang="ts">
  // Clickable chart legend: each item shows or hides its series.
  import { isSeriesVisible, toggleSeries, type SeriesVisible } from '$lib/charts/canvas';

  type Item = { key: keyof SeriesVisible; label: string; swatch: 'lg-bat' | 'lg-out' | 'lg-in' };
  let { chart, items }: { chart: 'live' | 'energy' | 'forecast'; items: Item[] } = $props();

  // Visibility lives in the chart module; this mirrors it for the buttons.
  const readAll = () => Object.fromEntries(items.map((it) => [it.key, isSeriesVisible(chart, it.key)]));
  let shown = $state(readAll());
</script>

<div class="legend" role="group" aria-label="Chart series">
  {#each items as it (it.key)}
    <button
      class="legend-item"
      class:off={!shown[it.key]}
      type="button"
      aria-pressed={shown[it.key]}
      title="Show or hide {it.label.toLowerCase()}"
      onclick={() => {
        toggleSeries(chart, it.key);
        shown = readAll();
      }}
    >
      <i class={it.swatch}></i>
      {it.label}
    </button>
  {/each}
</div>
