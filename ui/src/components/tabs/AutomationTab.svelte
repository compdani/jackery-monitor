<script lang="ts">
  import { onMount } from 'svelte';
  import ControllersPanel from './automation/ControllersPanel.svelte';
  import DevicesPanel from './automation/DevicesPanel.svelte';
  import InsightsPanel from './automation/InsightsPanel.svelte';
  import RulesPanel from './automation/RulesPanel.svelte';
  import { createAutomation } from './automation/state.svelte';
  import type { Subtab } from './automation/types';

  const a = createAutomation();
  onMount(a.mount);
</script>

<section class="tab-panel" data-active-group={a.subtab}>
  <div class="automation-subtabs" role="tablist" aria-label="Automation sections">
    {#each ['controllers', 'devices', 'rules', 'insights'] as name (name)}
      <button
        class="automation-subtab"
        class:on={a.subtab === name}
        type="button"
        role="tab"
        onclick={() => a.setSubtab(name as Subtab)}
      >
        {name[0].toUpperCase() + name.slice(1)}
      </button>
    {/each}
  </div>

  {#if a.msg}
    <p class="hint" role="status">{a.msg}</p>
  {/if}
  {#if a.subtab === 'controllers'}
    <ControllersPanel {a} />
  {/if}

  {#if a.subtab === 'devices'}
    <DevicesPanel {a} />
  {/if}

  {#if a.subtab === 'rules'}
    <RulesPanel {a} />
  {/if}

  {#if a.subtab === 'insights'}
    <InsightsPanel {a} />
  {/if}
</section>
