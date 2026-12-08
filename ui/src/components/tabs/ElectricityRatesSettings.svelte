<script lang="ts">
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';

  type TouSlot = {
    start_hour: number;
    end_hour: number;
    rate: number;
    label?: string;
    months?: number[];
  };
  type CostPlan = {
    type?: 'flat' | 'tou' | string;
    name?: string;
    currency?: string;
    rate_per_kwh?: number;
    tou_rates?: TouSlot[];
    slots?: TouSlot[];
  };
  type CostPreset = { id: string; label?: string; name?: string; plan?: CostPlan };

  let {
    collapsed,
    onToggleCollapse,
  }: {
    collapsed: boolean;
    onToggleCollapse: () => void;
  } = $props();

  let costPlan = $state<CostPlan | null>(null);
  let costPresets = $state.raw<CostPreset[]>([]);
  let costPresetId = $state('__custom_flat__');
  let costFlatRate = $state(0.3);
  let costTouSlots = $state<TouSlot[]>([]);
  let costMsg = $state('');
  let costChip = $state('—');
  let busy = $state(false);

  const showFlat = $derived(
    costPresetId === '__custom_flat__' ||
      costPresets.find((p) => p.id === costPresetId)?.plan?.type === 'flat' ||
      (costPlan?.type === 'flat' && costPresetId !== '__custom_tou__'),
  );
  const showTou = $derived(
    costPresetId === '__custom_tou__' ||
      costPresets.find((p) => p.id === costPresetId)?.plan?.type === 'tou' ||
      costPlan?.type === 'tou',
  );

  function deepEqualPlan(a?: CostPlan | null, b?: CostPlan | null) {
    if (!a || !b || a.type !== b.type) return false;
    if (a.type === 'flat') return a.rate_per_kwh === b.rate_per_kwh;
    if (a.type === 'tou') {
      const sa = a.tou_rates || a.slots || [];
      const sb = b.tou_rates || b.slots || [];
      if (sa.length !== sb.length) return false;
      for (let i = 0; i < sa.length; i++) {
        if (sa[i].start_hour !== sb[i].start_hour) return false;
        if (sa[i].end_hour !== sb[i].end_hour) return false;
        if (Math.abs(sa[i].rate - sb[i].rate) > 1e-6) return false;
      }
      return true;
    }
    return false;
  }

  function applyCostPlanToForm(plan: CostPlan | null | undefined) {
    if (!plan) {
      costPlan = null;
      costPresetId = '__custom_flat__';
      costFlatRate = 0.3;
      costTouSlots = [];
      costChip = '—';
      return;
    }
    costPlan = { ...plan };
    const cur = plan.currency || 'USD';
    if (plan.type === 'flat') {
      costFlatRate = Number(plan.rate_per_kwh ?? 0.3);
      costTouSlots = [];
      const rate =
        plan.rate_per_kwh != null
          ? `${cur === 'USD' ? '$' : ''}${Number(plan.rate_per_kwh).toFixed(2)}/kWh`
          : '';
      costChip = ['Flat', rate, cur === 'USD' ? null : cur].filter(Boolean).join(' · ');
    } else {
      const slots = plan.tou_rates || plan.slots || [];
      costTouSlots = slots.map((s) => ({ ...s }));
      costChip = `TOU · ${slots.length} slot${slots.length === 1 ? '' : 's'} · ${cur}`;
    }
    const match = costPresets.find((p) => deepEqualPlan(p.plan, plan));
    if (match) costPresetId = match.id;
    else if (plan.type === 'tou') costPresetId = '__custom_tou__';
    else costPresetId = '__custom_flat__';
  }

  async function loadCost() {
    try {
      const j = await api<{ plan?: CostPlan; presets?: CostPreset[] }>('/cost/plan');
      costPresets = j.presets || [];
      applyCostPlanToForm(j.plan || null);
    } catch {
      costPlan = null;
      costChip = '—';
    }
  }

  function onCostPresetChange() {
    if (costPresetId === '__custom_flat__') {
      costPlan = { type: 'flat', currency: costPlan?.currency || 'USD', rate_per_kwh: costFlatRate };
      costTouSlots = [];
      return;
    }
    if (costPresetId === '__custom_tou__') {
      if (!costTouSlots.length) {
        costTouSlots = [
          { start_hour: 0, end_hour: 7, rate: 0.15, label: 'Off-peak' },
          { start_hour: 7, end_hour: 24, rate: 0.3, label: 'Peak' },
        ];
      }
      costPlan = {
        type: 'tou',
        currency: costPlan?.currency || 'USD',
        tou_rates: costTouSlots,
      };
      return;
    }
    const preset = costPresets.find((p) => p.id === costPresetId);
    if (!preset?.plan) return;
    applyCostPlanToForm(JSON.parse(JSON.stringify(preset.plan)) as CostPlan);
    costPresetId = preset.id;
  }

  function addTouSlot() {
    costTouSlots = [...costTouSlots, { start_hour: 0, end_hour: 24, rate: 0.2, label: '' }];
    costPresetId = '__custom_tou__';
  }

  function removeTouSlot(i: number) {
    costTouSlots = costTouSlots.filter((_, idx) => idx !== i);
    costPresetId = '__custom_tou__';
  }

  function updateTouSlot(i: number, patch: Partial<TouSlot>) {
    costTouSlots = costTouSlots.map((s, idx) => (idx === i ? { ...s, ...patch } : s));
    costPresetId = '__custom_tou__';
  }

  function mapTouSlots(): TouSlot[] {
    return costTouSlots.map((s) => {
      const out: TouSlot = {
        start_hour: Number(s.start_hour),
        end_hour: Number(s.end_hour),
        rate: Number(s.rate),
        label: s.label || '',
      };
      if (s.months?.length) out.months = [...s.months];
      return out;
    });
  }

  async function saveCost(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    costMsg = '';
    try {
      const currency = costPlan?.currency || 'USD';
      const name = costPlan?.name;
      let plan: CostPlan;
      const preset = costPresets.find((p) => p.id === costPresetId);
      const wantTou =
        costPresetId === '__custom_tou__' ||
        preset?.plan?.type === 'tou' ||
        (costPlan?.type === 'tou' && costPresetId !== '__custom_flat__');
      if (wantTou) {
        plan = { type: 'tou', currency, name, tou_rates: mapTouSlots() };
      } else {
        plan = { type: 'flat', rate_per_kwh: costFlatRate, currency, name };
      }
      const j = await apiPost<{ plan?: CostPlan }>('/cost/plan', plan);
      applyCostPlanToForm(j.plan || plan);
      costMsg = 'Plan saved.';
    } catch (err) {
      costMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  function monthsLabel(months?: number[]) {
    if (!months?.length) return '';
    const NAMES = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];
    return months.map((m) => NAMES[m - 1] || String(m)).join(',');
  }

  onMount(() => {
    void loadCost();
  });
</script>

<section class="card device-card collapsible" class:collapsed data-settings-collapse-key="cost">
  <div
    class="card-header collapsible-header"
    role="button"
    tabindex="0"
    onclick={onToggleCollapse}
    onkeydown={(e) => e.key === 'Enter' && onToggleCollapse()}
  >
    <h2>Electricity rates</h2>
    <span class="hint">{costChip}</span>
    <span class="collapsible-chevron" aria-hidden="true">▾</span>
  </div>
  {#if !collapsed}
    <p class="hint" style="margin:6px 0 16px">
      Used to convert kWh into dollar savings on the dashboard. Pick a preset or enter a flat /
      TOU plan.
    </p>
    {#if costMsg}<p class="hint" role="status">{costMsg}</p>{/if}
    <form onsubmit={saveCost}>
      <div class="settings-row">
        <label class="settings-label" for="cost-name">
          <span class="settings-label-text">Name</span>
        </label>
        <div class="settings-control">
          <input
            id="cost-name"
            class="device-select"
            value={costPlan?.name ?? ''}
            oninput={(e) => {
              costPlan = { ...(costPlan || {}), name: e.currentTarget.value };
            }}
          />
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="cost-currency">
          <span class="settings-label-text">Currency</span>
        </label>
        <div class="settings-control">
          <input
            id="cost-currency"
            class="device-select"
            value={costPlan?.currency ?? 'USD'}
            oninput={(e) => {
              costPlan = { ...(costPlan || {}), currency: e.currentTarget.value };
            }}
          />
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="cost-preset">
          <span class="settings-label-text">Plan</span>
          <span class="settings-hint">Pick a built-in preset, or Custom flat / Custom TOU.</span>
        </label>
        <div class="settings-control">
          <select
            id="cost-preset"
            class="device-select"
            bind:value={costPresetId}
            onchange={onCostPresetChange}
          >
            {#each costPresets as p (p.id)}
              <option value={p.id}>{p.label || p.name || p.id}</option>
            {/each}
            <option value="__custom_flat__">Custom flat rate</option>
            <option value="__custom_tou__">Custom TOU</option>
          </select>
        </div>
      </div>

      {#if showFlat && !showTou}
        <div class="settings-row">
          <label class="settings-label" for="cost-flat-rate">
            <span class="settings-label-text">$/kWh (flat)</span>
          </label>
          <div class="settings-control">
            <input
              id="cost-flat-rate"
              type="number"
              step="0.01"
              min="0"
              max="5"
              bind:value={costFlatRate}
            />
          </div>
        </div>
      {/if}

      {#if showTou}
        <div class="settings-row">
          <div class="settings-label">
            <span class="settings-label-text">TOU slots</span>
            <span class="settings-hint">Hours are 0–24. Rates in currency/kWh.</span>
          </div>
          <div class="settings-control" style="flex-direction:column; align-items:stretch; gap:8px">
            {#each costTouSlots as slot, i (i)}
              <div
                class="cost-tou-slot"
                style="display:flex; gap:8px; flex-wrap:wrap; align-items:center"
              >
                <input
                  id={i === 0 ? 'cost-tou-start-0' : undefined}
                  type="number"
                  min="0"
                  max="24"
                  step="1"
                  title="Start hour"
                  aria-label={`Slot ${i + 1} start hour`}
                  style="width:64px"
                  value={slot.start_hour}
                  oninput={(e) =>
                    updateTouSlot(i, { start_hour: Number(e.currentTarget.value) })}
                />
                <span class="hint">–</span>
                <input
                  type="number"
                  min="0"
                  max="24"
                  step="1"
                  title="End hour"
                  style="width:64px"
                  value={slot.end_hour}
                  oninput={(e) => updateTouSlot(i, { end_hour: Number(e.currentTarget.value) })}
                />
                <input
                  type="number"
                  step="0.001"
                  min="0"
                  max="5"
                  title="Rate"
                  style="width:90px"
                  value={slot.rate}
                  oninput={(e) => updateTouSlot(i, { rate: Number(e.currentTarget.value) })}
                />
                <span class="hint">/kWh</span>
                <input
                  type="text"
                  placeholder="label"
                  style="min-width:100px"
                  value={slot.label || ''}
                  oninput={(e) => updateTouSlot(i, { label: e.currentTarget.value })}
                />
                {#if slot.months?.length}
                  <span class="hint">{monthsLabel(slot.months)}</span>
                {/if}
                <button class="btn btn-ghost" type="button" onclick={() => removeTouSlot(i)}>
                  Remove
                </button>
              </div>
            {/each}
            <button class="btn btn-ghost" type="button" onclick={addTouSlot}>Add slot</button>
          </div>
        </div>
      {/if}

      <div style="margin-top:16px; display:flex; gap:8px; align-items:center">
        <button class="btn btn-primary" type="submit" disabled={busy}>Save</button>
        <button class="btn btn-ghost" type="button" disabled={busy} onclick={loadCost}>
          Reload
        </button>
      </div>
    </form>
  {/if}
</section>
