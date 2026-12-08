import { live } from '$lib/stores/live.svelte';

/** `?device_sn=…` for the active device, or '' when none is selected. */
export function deviceQ() {
  const sn = live.activeDeviceSn();
  return sn ? `?device_sn=${encodeURIComponent(sn)}` : '';
}
