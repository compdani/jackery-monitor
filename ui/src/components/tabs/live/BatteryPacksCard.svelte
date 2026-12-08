<script lang="ts">
  import { live } from '$lib/stores/live.svelte';
  import { KEYS, getString, readTempUnit, setString } from '$lib/prefs';
  import { buildPacksView } from './packs';

  const tempUnit = readTempUnit();
  // Default collapsed unless the user explicitly expanded (vanilla stores '0' = expanded).
  let packsCollapsed = $state(getString(KEYS.packsCollapse) !== '0');
  const packsView = $derived(buildPacksView(live.status, tempUnit));

  function togglePacksCollapsed() {
    packsCollapsed = !packsCollapsed;
    setString(KEYS.packsCollapse, packsCollapsed ? '1' : '0');
  }
</script>

{#if packsView.show}
  <section class="card collapsible" class:collapsed={packsCollapsed} id="battery-packs-card">
    <div
      class="card-header collapsible-header"
      id="battery-packs-toggle"
      role="button"
      tabindex="0"
      aria-expanded={!packsCollapsed}
      aria-controls="battery-packs-list"
      onclick={togglePacksCollapsed}
      onkeydown={(e) => {
        if (e.key === 'Enter' || e.key === ' ') {
          e.preventDefault();
          togglePacksCollapsed();
        }
      }}
    >
      <h2>Battery packs</h2>
      <span class="hint">{packsView.summary}</span>
      <span class="collapsible-chevron" aria-hidden="true">▾</span>
    </div>
    <div id="battery-packs-list" class="battery-packs-list">
      {#each packsView.rows as r (r.key)}
        <div class="pack-row" class:pack-row-main={r.isMain}>
          <span class="pack-idx">{r.idx}</span>
          <span class="pack-bar">
            <span
              class="pack-bar-fill"
              style="width:{Math.max(0, Math.min(100, r.soc || 0))}%"
            ></span>
          </span>
          <span class="pack-soc">{r.soc != null ? Math.round(r.soc) : '—'}<small>%</small></span>
          <span class="pack-flow {r.flowClass}">{r.flow}</span>
          <span class="pack-temp">
            {#if r.temp?.fault}
              <span class="pack-temp-fault" title={r.temp.title}>{r.temp.text}</span>
            {:else if r.temp}
              {r.temp.text}
            {/if}
          </span>
          <span class="pack-sn" title={r.snTitle}>
            {r.label}
            {#if r.needUpgrade}
              <span
                class="pack-fw"
                title="Firmware update available in the Jackery app"
                style="color:#EAF044;font:600 9px/1 'Space Mono',monospace;letter-spacing:.5px;border:1px solid #EAF044;border-radius:3px;padding:1px 3px;vertical-align:middle"
                >UPD</span
              >
            {/if}
          </span>
        </div>
      {/each}
    </div>
  </section>
{/if}
