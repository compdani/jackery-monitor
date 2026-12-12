<script lang="ts">
  // Multi-condition, multi-step rule editor. Steps run in order with waits
  // between them, e.g. stop Tesla charging → wait 30s → Explorer AC off.
  import { apiPost } from '$lib/api';
  import type { KasaDevice, Rule, RuleAction, RuleCondition } from './types';
  import { fleetChoices, portsFor, deviceKind } from './fleet';

  let {
    kasa,
    editing = null,
    onsaved,
    oncancel,
  }: {
    kasa: KasaDevice[];
    editing?: Rule | null;
    onsaved: () => void;
    oncancel?: () => void;
  } = $props();

  const devices = $derived(fleetChoices());
  const firstSn = () => devices[0]?.sn || '';

  function blankCondition(): RuleCondition {
    return { source: 'device', device_sn: firstSn(), metric: 'battery_percent', operator: '<=', value: 5 };
  }

  let name = $state('');
  let match = $state<'all' | 'any'>('any');
  let cooldown = $state(0);
  let once = $state(false);
  let conditions = $state<RuleCondition[]>([blankCondition()]);
  let actions = $state<RuleAction[]>([{ kind: 'tesla', command: 'charge_stop' }]);
  let msg = $state('');
  let busy = $state(false);
  let ruleId = $state<string | undefined>(undefined);

  $effect(() => {
    if (editing) {
      ruleId = editing.id;
      name = editing.name || '';
      match = editing.match || 'all';
      cooldown = editing.cooldown_s || 0;
      once = !!editing.once;
      conditions = editing.conditions?.length
        ? editing.conditions.map((c) => ({ ...c }))
        : [{ source: 'device', device_sn: editing.jackery_device_sn || '', metric: 'battery_percent', operator: (editing.operator as RuleCondition['operator']) || '<', value: editing.value ?? 20 }];
      actions = editing.actions?.length
        ? editing.actions.map((a) => ({ ...a }))
        : [{ kind: 'kasa', kasa_host: editing.kasa_host, on: editing.action === 'on' }];
    }
  });

  const metrics: Record<string, { label: string; unit: string }> = {
    battery_percent: { label: 'battery %', unit: '%' },
    solar_input_w: { label: 'solar input', unit: 'W' },
    output_power_w: { label: 'output', unit: 'W' },
    ac_input_w: { label: 'AC input', unit: 'W' },
    input_power_w: { label: 'total input', unit: 'W' },
    battery_level: { label: 'Tesla battery %', unit: '%' },
    charging: { label: 'Tesla charging (1/0)', unit: '' },
    plugged_in: { label: 'Tesla plugged in (1/0)', unit: '' },
  };
  const deviceMetricKeys = ['battery_percent', 'solar_input_w', 'output_power_w', 'ac_input_w', 'input_power_w'];
  const teslaMetricKeys = ['battery_level', 'charging', 'plugged_in'];

  function setSource(c: RuleCondition, source: 'device' | 'tesla') {
    c.source = source;
    if (source === 'tesla') {
      c.metric = 'charging';
      c.operator = '=';
      c.value = 1;
      delete c.device_sn;
    } else {
      c.metric = 'battery_percent';
      c.device_sn = firstSn();
    }
  }

  function addAction(kind: RuleAction['kind']) {
    const sn = firstSn();
    const step: RuleAction =
      kind === 'wait'
        ? { kind, seconds: 30 }
        : kind === 'tesla'
          ? { kind, command: 'charge_stop' }
          : kind === 'kasa'
            ? { kind, kasa_host: kasa[0]?.host || '', on: false }
            : { kind: 'output', device_sn: sn, port: portsFor(sn)[0], on: false };
    actions = [...actions, step];
  }

  function move(i: number, d: number) {
    const j = i + d;
    if (j < 0 || j >= actions.length) return;
    const next = [...actions];
    [next[i], next[j]] = [next[j], next[i]];
    actions = next;
  }

  function onDeviceChange(a: RuleAction) {
    const ports = portsFor(a.device_sn || '');
    if (!ports.includes(a.port || '')) a.port = ports[0];
  }

  /** Normalize output steps on Siseli to the load port. */
  function payloadActions(): RuleAction[] {
    return actions.map((a) => {
      if (a.kind === 'output' && deviceKind(a.device_sn || '') === 'siseli') {
        return { kind: 'siseli_load', device_sn: a.device_sn, on: a.on };
      }
      return a;
    });
  }

  function preset(which: 'stop5' | 'jjnfloor') {
    const explorer = devices.find((d) => d.kind === 'jackery' && /2000/i.test(d.name)) || devices.find((d) => d.kind === 'jackery');
    const jjn = devices.find((d) => d.kind === 'siseli');
    const delta = devices.find((d) => d.kind === 'ecoflow');
    if (which === 'stop5') {
      name = 'Stop Tesla when any battery hits 5%';
      match = 'any';
      conditions = [explorer, jjn, delta]
        .filter((d) => !!d)
        .map((d) => ({ source: 'device' as const, device_sn: d!.sn, metric: 'battery_percent', operator: '<=' as const, value: 5 }));
      actions = [
        { kind: 'tesla', command: 'charge_stop' },
        { kind: 'wait', seconds: 30 },
        ...(explorer ? [{ kind: 'output' as const, device_sn: explorer.sn, port: 'ac', on: false }] : []),
      ];
    } else {
      name = 'Stop JJN feed at 40%';
      match = 'all';
      conditions = jjn ? [{ source: 'device', device_sn: jjn.sn, metric: 'battery_percent', operator: '<=', value: 40 }] : [];
      actions = jjn ? [{ kind: 'siseli_load', device_sn: jjn.sn, on: false }] : [];
    }
  }

  async function save(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    msg = 'Saving…';
    try {
      await apiPost('/automation/rules', {
        ...(ruleId ? { id: ruleId } : {}),
        name: name.trim() || undefined,
        enabled: editing ? editing.enabled !== false : true,
        match,
        cooldown_s: Number(cooldown) || 0,
        once,
        conditions,
        actions: payloadActions(),
      });
      msg = editing ? 'Rule updated.' : 'Rule created.';
      if (!editing) {
        name = '';
        conditions = [blankCondition()];
        actions = [{ kind: 'tesla', command: 'charge_stop' }];
      }
      onsaved();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }
</script>

<section class="card device-card rule-builder">
  <div class="card-header">
    <h2>{editing ? `Edit rule · ${editing.name || editing.id}` : 'Create rule'}</h2>
    {#if !editing}
      <div class="rb-presets">
        <span class="hint">Presets</span>
        <button class="btn btn-ghost btn-tiny" type="button" onclick={() => preset('stop5')}>Stop Tesla at 5%</button>
        <button class="btn btn-ghost btn-tiny" type="button" onclick={() => preset('jjnfloor')}>JJN feed floor</button>
      </div>
    {/if}
  </div>
  <form onsubmit={save}>
    <label class="auto-field">
      <span class="auto-label">Name</span>
      <input type="text" bind:value={name} placeholder="Optional" />
    </label>

    <div class="rb-block">
      <div class="rb-head">
        <span class="auto-label">When</span>
        <select bind:value={match} aria-label="Match">
          <option value="any">any condition is true</option>
          <option value="all">all conditions are true</option>
        </select>
      </div>
      {#each conditions as c, i (i)}
        <div class="rb-row rb-cond">
          <select value={c.source} onchange={(e) => setSource(c, (e.currentTarget as HTMLSelectElement).value as 'device' | 'tesla')} aria-label="Source">
            <option value="device">device</option>
            <option value="tesla">Tesla</option>
          </select>
          {#if c.source === 'device'}
            <select bind:value={c.device_sn} aria-label="Device">
              {#each devices as d (d.sn)}
                <option value={d.sn}>{d.name}</option>
              {/each}
            </select>
          {/if}
          <select bind:value={c.metric} aria-label="Metric">
            {#each c.source === 'device' ? deviceMetricKeys : teslaMetricKeys as m (m)}
              <option value={m}>{metrics[m].label}</option>
            {/each}
          </select>
          <select bind:value={c.operator} class="rb-op" aria-label="Operator">
            {#each ['<', '<=', '=', '>=', '>'] as op (op)}
              <option value={op}>{op}</option>
            {/each}
          </select>
          <span class="rb-val">
            <input type="number" step="any" bind:value={c.value} class="rb-num" aria-label="Value" />
            <span class="hint">{metrics[c.metric]?.unit}</span>
          </span>
          <button class="btn btn-ghost btn-tiny" type="button" disabled={conditions.length === 1} onclick={() => (conditions = conditions.filter((_, j) => j !== i))} aria-label="Remove condition">✕</button>
        </div>
      {/each}
      <button class="btn btn-ghost btn-tiny" type="button" onclick={() => (conditions = [...conditions, blankCondition()])}>+ condition</button>
      <p class="hint">Readings older than 15 minutes never count as true.</p>
    </div>

    <div class="rb-block">
      <span class="auto-label">Then, in order</span>
      <ol class="rb-steps">
        {#each actions as a, i (i)}
          <li class="rb-row">
            <span class="rb-n">{i + 1}</span>
            {#if a.kind === 'tesla'}
              <span>Tesla</span>
              <select bind:value={a.command} aria-label="Tesla command">
                <option value="charge_stop">stop charging</option>
                <option value="charge_start">start charging</option>
                <option value="set_charge_limit">set charge limit</option>
              </select>
              {#if a.command === 'set_charge_limit'}
                <input type="number" min="50" max="100" bind:value={a.percent} class="rb-num" aria-label="Limit %" /><span class="hint">%</span>
              {/if}
            {:else if a.kind === 'wait'}
              <span>Wait</span>
              <input type="number" min="1" max="1800" bind:value={a.seconds} class="rb-num" aria-label="Seconds" /><span class="hint">seconds</span>
            {:else if a.kind === 'kasa'}
              <span>Plug</span>
              <select bind:value={a.kasa_host} aria-label="Kasa plug">
                {#each kasa as d (d.host)}
                  <option value={d.host}>{d.alias || d.host}</option>
                {/each}
              </select>
              <select bind:value={a.on} aria-label="On or off">
                <option value={true}>on</option>
                <option value={false}>off</option>
              </select>
            {:else}
              <select bind:value={a.device_sn} onchange={() => onDeviceChange(a)} aria-label="Device">
                {#each devices as d (d.sn)}
                  <option value={d.sn}>{d.name}</option>
                {/each}
              </select>
              {#if a.kind === 'siseli_load'}
                <span>load</span>
              {:else}
                <select bind:value={a.port} aria-label="Port">
                  {#each portsFor(a.device_sn || '') as p (p)}
                    <option value={p}>{p.toUpperCase()}</option>
                  {/each}
                </select>
              {/if}
              <select bind:value={a.on} aria-label="On or off">
                <option value={true}>on</option>
                <option value={false}>off</option>
              </select>
            {/if}
            <span class="rb-tools">
              <button class="btn btn-ghost btn-tiny" type="button" disabled={i === 0} onclick={() => move(i, -1)} aria-label="Move up">↑</button>
              <button class="btn btn-ghost btn-tiny" type="button" disabled={i === actions.length - 1} onclick={() => move(i, 1)} aria-label="Move down">↓</button>
              <button class="btn btn-ghost btn-tiny" type="button" disabled={actions.length === 1} onclick={() => (actions = actions.filter((_, j) => j !== i))} aria-label="Remove step">✕</button>
            </span>
          </li>
        {/each}
      </ol>
      <div class="rb-add">
        <button class="btn btn-ghost btn-tiny" type="button" onclick={() => addAction('tesla')}>+ Tesla</button>
        <button class="btn btn-ghost btn-tiny" type="button" onclick={() => addAction('output')}>+ port / load</button>
        <button class="btn btn-ghost btn-tiny" type="button" onclick={() => addAction('wait')}>+ wait</button>
        {#if kasa.length}
          <button class="btn btn-ghost btn-tiny" type="button" onclick={() => addAction('kasa')}>+ Kasa plug</button>
        {/if}
      </div>
    </div>

    <label class="rb-once">
      <input type="checkbox" bind:checked={once} />
      <span>One-time: when it fires, disarm it (press <em>Arm</em> to watch again, or arm it from a Tesla session)</span>
    </label>

    <label class="auto-field rb-cooldown">
      <span class="auto-label">Cooldown (seconds, optional)</span>
      <input type="number" min="0" bind:value={cooldown} />
    </label>

    <div class="rb-actions">
      <button class="btn btn-primary" type="submit" disabled={busy}>{editing ? 'Save rule' : 'Create rule'}</button>
      {#if editing && oncancel}
        <button class="btn btn-ghost" type="button" onclick={oncancel}>Cancel</button>
      {/if}
    </div>
  </form>
  {#if msg}
    <p class="hint" style="margin-top:10px" role="status">{msg}</p>
  {/if}
</section>

<style>
  .rule-builder form { display: flex; flex-direction: column; gap: 16px; }
  .rb-presets { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; }
  .rb-block { display: flex; flex-direction: column; gap: 8px; }
  .rb-head { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
  .rb-row { display: flex; gap: 6px; align-items: center; flex-wrap: wrap; }
  .rb-row select, .rb-row input, .rb-head select {
    background-color: var(--bg); border: 1px solid var(--border); border-radius: var(--radius-sm);
    color: var(--text); padding-top: 6px; padding-bottom: 6px; font: inherit; font-size: 14px; min-width: 0; max-width: 100%;
  }
  .rb-block > .btn { align-self: flex-start; }
  .rb-num { width: 84px; text-align: right; }
  .rb-op { width: 72px; }
  .rb-steps { list-style: none; margin: 0; padding: 0; display: flex; flex-direction: column; gap: 6px; }
  .rb-steps li { padding: 6px 8px; border: 1px solid var(--border-soft); border-radius: var(--radius-sm); }
  .rb-n { font-variant-numeric: tabular-nums; color: var(--text-dim); width: 1.5em; }
  .rb-val { display: inline-flex; align-items: center; gap: 6px; }
  /* Phones: source and device, then metric and operator, then the value with
     its unit and the remove button at the end of the line. */
  @media (max-width: 720px) {
    .rb-cond { padding: 10px; border: 1px solid var(--border-soft); border-radius: var(--radius-sm); }
    .rb-cond > select { flex: 1 1 50%; }
    .rb-cond > select:first-child { flex: 0 1 104px; }
    .rb-cond > .rb-op { flex: 0 0 76px; }
    .rb-cond > .btn { margin-left: auto; }
  }
  .rb-tools { margin-left: auto; display: flex; gap: 4px; }
  .rb-add { display: flex; gap: 6px; flex-wrap: wrap; }
  .rb-cooldown { max-width: 240px; }
  .rb-once { display: flex; gap: 8px; align-items: flex-start; font-size: 14px; }
  .rb-once input { margin-top: 2px; }
  .rb-actions { display: flex; gap: 8px; }
</style>
