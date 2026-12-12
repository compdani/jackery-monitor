// Device choices for rules and controllers: every fleet device (Jackery,
// Siseli, EcoFlow) with a readable name.
import { live } from '$lib/stores/live.svelte';

export type DeviceChoice = { sn: string; name: string; kind: 'jackery' | 'siseli' | 'ecoflow' };

export function deviceKind(sn: string): DeviceChoice['kind'] {
  if (sn.startsWith('siseli:')) return 'siseli';
  if (sn.startsWith('ecoflow:')) return 'ecoflow';
  return 'jackery';
}

export function fleetChoices(): DeviceChoice[] {
  const seen = new Set<string>();
  const out: DeviceChoice[] = [];
  const add = (sn: string | undefined, name: string | undefined) => {
    if (!sn || seen.has(sn)) return;
    seen.add(sn);
    out.push({ sn, name: name || sn, kind: deviceKind(sn) });
  };
  for (const d of live.fleet || []) add(d.device_sn || d.device_id, d.name || d.model_name);
  for (const d of live.devices || []) add(d.device_sn, d.name || d.model_name);
  return out.sort((a, b) => a.name.localeCompare(b.name));
}

export function deviceName(sn: string | undefined): string {
  if (!sn) return 'active device';
  return fleetChoices().find((d) => d.sn === sn)?.name || sn;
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
