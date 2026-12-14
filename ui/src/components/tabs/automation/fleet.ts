// Device choices for rules and controllers: every fleet device (Jackery,
// Siseli, EcoFlow) with a readable name, plus EcoFlow units linked into a
// Siseli inverter (hidden from the fleet, but still their own battery).
import { live } from '$lib/stores/live.svelte';

export type DeviceChoice = {
  sn: string;
  name: string;
  kind: 'jackery' | 'siseli' | 'ecoflow';
  /** Set for a linked EcoFlow: the Siseli inverter it belongs to. */
  parent?: string;
};

export function deviceKind(sn: string): DeviceChoice['kind'] {
  if (sn.startsWith('siseli:')) return 'siseli';
  if (sn.startsWith('ecoflow:')) return 'ecoflow';
  return 'jackery';
}

export function fleetChoices(): DeviceChoice[] {
  const seen = new Set<string>();
  const out: DeviceChoice[] = [];
  const add = (sn: string | undefined, name: string | undefined, parent?: string) => {
    if (!sn || seen.has(sn)) return;
    seen.add(sn);
    out.push({ sn, name: name || sn, kind: deviceKind(sn), ...(parent ? { parent } : {}) });
  };
  for (const d of live.fleet || []) add(d.device_sn || d.device_id, d.name || d.model_name);
  for (const d of live.devices || []) add(d.device_sn, d.name || d.model_name);
  for (const d of live.status?.cloud?.linked_devices || []) {
    const parent = out.find((p) => p.sn === d.parent_sn)?.name || d.parent_sn;
    add(d.sn, parent ? `${d.name || d.sn} (in ${parent})` : d.name, d.parent_sn);
  }
  return out.sort((a, b) => a.name.localeCompare(b.name));
}

export function deviceName(sn: string | undefined): string {
  if (!sn) return 'active device';
  return fleetChoices().find((d) => d.sn === sn)?.name || sn;
}

/** Whether a saved serial is missing from the picker's options. */
export function isUnlisted(sn: string | undefined, choices: DeviceChoice[]): boolean {
  return !!sn && !choices.some((d) => d.sn === sn);
}

/** Ports an output step can switch on this device. */
export function portsFor(sn: string): string[] {
  switch (deviceKind(sn)) {
    case 'siseli':
      return ['load'];
    case 'ecoflow':
      return ['ac', 'dc', 'usb'];
    default:
      return ['ac', 'dc', 'usb', 'car'];
  }
}

const metricLabel: Record<string, string> = {
  battery_percent: '%',
  solar_input_w: 'W solar',
  output_power_w: 'W output',
  ac_input_w: 'W AC in',
  input_power_w: 'W input',
};

/** Readable rule summary with device names instead of serials. */
export function ruleSummary(rule: {
  match?: string;
  conditions?: { source: string; device_sn?: string; metric: string; operator: string; value: number }[];
  actions?: { kind: string; device_sn?: string; port?: string; kasa_host?: string; on?: boolean; command?: string; percent?: number; seconds?: number }[];
}): string {
  const conds = (rule.conditions || []).map((c) => {
    if (c.source === 'tesla') {
      if (c.metric === 'battery_level') return `Tesla ${c.operator} ${c.value}%`;
      const what = c.metric === 'charging' ? 'charging' : 'plugged in';
      return c.value >= 1 ? `Tesla ${what}` : `Tesla not ${what}`;
    }
    const unit = metricLabel[c.metric] || c.metric;
    return unit === '%' ? `${deviceName(c.device_sn)} ${c.operator} ${c.value}%` : `${deviceName(c.device_sn)} ${c.operator} ${c.value} ${unit}`;
  });
  const steps = (rule.actions || []).map((a) => {
    const onOff = a.on ? 'on' : 'off';
    switch (a.kind) {
      case 'wait':
        return `wait ${a.seconds}s`;
      case 'tesla':
        return a.command === 'set_charge_limit' ? `Tesla limit ${a.percent}%` : a.command === 'charge_start' ? 'start Tesla charging' : 'stop Tesla charging';
      case 'kasa':
        return `plug ${a.kasa_host} ${onOff}`;
      case 'siseli_load':
        return `${deviceName(a.device_sn)} load ${onOff}`;
      default:
        return `${deviceName(a.device_sn)} ${(a.port || '').toUpperCase()} ${onOff}`;
    }
  });
  return `When ${conds.join(rule.match === 'any' ? ' or ' : ' and ')} → ${steps.join(' → ')}`;
}
