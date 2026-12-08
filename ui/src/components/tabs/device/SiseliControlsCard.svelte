<script lang="ts">
  import { apiPost } from '$lib/api';
  import type { SiseliControl } from '$lib/types';
  import SiseliControlField from '../../shared/SiseliControlField.svelte';
  import { collapsible } from '$lib/actions/collapsible';

  let {
    deviceId,
    controls,
    liveControlsPref,
    onControlsUpdate,
    onRefreshStatus,
  }: {
    deviceId: string;
    controls: SiseliControl[];
    liveControlsPref?: string[] | null;
    onControlsUpdate: (next: SiseliControl[]) => void;
    onRefreshStatus: () => Promise<void>;
  } = $props();

  let controlsMsg = $state('');
  let controlsBusy = $state(false);
  /** Optimistic pin set while a save is in flight; null = use device_prefs. */
  let pinDraft = $state<string[] | null>(null);
  let controlsFilter = $state('');
  let collapsedGroups = $state<Record<string, boolean>>({});

  const pins = $derived(
    new Set(pinDraft ?? liveControlsPref ?? controls.map((c) => c.canonical)),
  );

  const CONTROL_GROUPS: [string, RegExp][] = [
    ['Temperature', /temp/i],
    ['Load & light control', /load|light/i],
    ['Discharge & protection', /discharg|over.?volt|low voltage|alarm/i],
    ['Charging', /charg|equaliz|float|boost|increase/i],
  ];

  /** Controls grouped by what they affect, so 30+ settings stay scannable. */
  const controlGroups = $derived.by(() => {
    const q = controlsFilter.trim().toLowerCase();
    const groups = new Map<string, SiseliControl[]>();
    for (const c of controls) {
      const name = c.name || c.canonical;
      if (q && !name.toLowerCase().includes(q)) continue;
      const group = CONTROL_GROUPS.find(([, re]) => re.test(name))?.[0] ?? 'General';
      groups.set(group, [...(groups.get(group) || []), c]);
    }
    const order = ['General', ...CONTROL_GROUPS.map(([n]) => n)];
    return order
      .filter((n) => groups.has(n))
      .map((name) => {
        const items = groups.get(name)!;
        return { name, items, pinned: items.filter((c) => pins.has(c.canonical)).length };
      });
  });

  async function savePins(next: string[]) {
    const did = String(deviceId || '');
    if (!did) return;
    pinDraft = next;
    controlsMsg = 'Saving…';
    try {
      await apiPost('/device_prefs', { device_id: did, live_controls: next });
      await onRefreshStatus();
      controlsMsg = `${next.length} on Live`;
    } catch (err) {
      controlsMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      pinDraft = null;
    }
  }

  function togglePin(key: string, on: boolean) {
    const next = controls.map((c) => c.canonical).filter((k) => (k === key ? on : pins.has(k)));
    void savePins(next);
  }

  async function writeControl(key: string, value: number) {
    const did = String(deviceId || '');
    if (!did || !Number.isFinite(value)) return;
    controlsBusy = true;
    controlsMsg = 'Writing…';
    try {
      const j = await apiPost<{ controls?: SiseliControl[] }>('/siseli/settings', {
        device_id: did,
        key,
        value,
      });
      if (Array.isArray(j?.controls)) onControlsUpdate(j.controls);
      controlsMsg = 'Saved to inverter.';
    } catch (err) {
      controlsMsg = err instanceof Error ? err.message : 'Write failed';
    } finally {
      controlsBusy = false;
    }
  }
</script>

<section class="card device-card" use:collapsible={{ key: 'controller-settings', collapsed: true }}>
  <div class="card-header">
    <h2>Inverter controls</h2>
    <span class="hint">{controlsMsg || `${pins.size} of ${controls.length} on Live`}</span>
  </div>
  <p class="hint" style="margin:6px 0 12px">
    Edit any setting here; writes go to the Siseli portal. “Show on Live” also puts a control on
    the Live tab.
  </p>
  <div class="controls-toolbar">
    <input
      class="controls-filter"
      type="search"
      placeholder="Filter controls…"
      aria-label="Filter inverter controls"
      bind:value={controlsFilter}
    />
    <button
      class="btn btn-ghost btn-tiny"
      type="button"
      onclick={() => savePins(controls.map((c) => c.canonical))}
    >
      Show all on Live
    </button>
    <button class="btn btn-ghost btn-tiny" type="button" onclick={() => savePins([])}>
      Hide all from Live
    </button>
  </div>
  {#each controlGroups as g (g.name)}
    <details
      class="controls-group"
      open={!!controlsFilter || !collapsedGroups[g.name]}
      ontoggle={(e) => {
        if (!controlsFilter) collapsedGroups[g.name] = !e.currentTarget.open;
      }}
    >
      <summary>
        <span>{g.name}</span>
        <span class="hint">{g.items.length} · {g.pinned} on Live</span>
      </summary>
      <div class="inverter-controls-grid">
        {#each g.items as c (c.canonical)}
          {@const pinned = pins.has(c.canonical)}
          <div class="inverter-control-row" class:pinned>
            <SiseliControlField control={c} disabled={controlsBusy} onwrite={writeControl} />
            <label class="pin-toggle" class:on={pinned} title="Show this control on the Live tab">
              <input
                type="checkbox"
                checked={pinned}
                onchange={(e) => togglePin(c.canonical, e.currentTarget.checked)}
              />
              {pinned ? 'On Live' : 'Show on Live'}
            </label>
          </div>
        {/each}
      </div>
    </details>
  {:else}
    <p class="hint">No controls match “{controlsFilter}”.</p>
  {/each}
</section>

<style>
  .controls-toolbar {
    display: flex;
    gap: 8px;
    flex-wrap: wrap;
    align-items: center;
    margin-bottom: 12px;
  }
  .controls-filter {
    flex: 1 1 200px;
    min-width: 0;
    padding: 6px 10px;
    background: var(--bg);
    border: 1px solid var(--border);
    border-radius: var(--radius-sm);
    color: var(--text);
    font: inherit;
    font-size: 14px;
  }
  .controls-filter:focus {
    outline: none;
    border-color: var(--pow-green);
  }
  .controls-group {
    border-top: 1px solid var(--border-soft);
    padding: 10px 0;
  }
  .controls-group summary {
    display: flex;
    justify-content: space-between;
    align-items: baseline;
    gap: 8px;
    cursor: pointer;
    font-weight: 600;
    font-size: 14px;
    padding: 4px 0;
  }
  .controls-group summary .hint {
    font-weight: 400;
  }
  .controls-group[open] summary {
    margin-bottom: 10px;
  }
  .inverter-controls-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
    align-items: stretch;
    gap: 10px;
  }
  .inverter-control-row {
    display: flex;
    flex-direction: column;
    justify-content: space-between;
    gap: 8px;
    padding: 10px;
    border: 1px solid var(--border-soft);
    border-radius: 10px;
  }
  .inverter-control-row.pinned {
    border-color: var(--pow-green);
    box-shadow: inset 3px 0 0 var(--pow-green);
    background: color-mix(in srgb, var(--pow-green) 6%, transparent);
  }
  .pin-toggle {
    align-self: flex-start;
    display: inline-flex;
    align-items: center;
    gap: 6px;
    padding: 3px 10px 3px 6px;
    border: 1px solid var(--border);
    border-radius: 999px;
    font-size: 12px;
    color: var(--text-dim, inherit);
    cursor: pointer;
    user-select: none;
  }
  .pin-toggle input {
    accent-color: var(--pow-green);
  }
  .pin-toggle.on {
    border-color: var(--pow-green);
    color: var(--pow-green);
    font-weight: 600;
  }
</style>
