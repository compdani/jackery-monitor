// Battery-pack rows for the Live tab (mirrors vanilla renderBatteryPacks).
import { formatTemp } from '$lib/format';
import type { readTempUnit } from '$lib/prefs';
import type { BatteryPack, StatusSnapshot, Telemetry } from '$lib/types';

type TempUnit = ReturnType<typeof readTempUnit>;

// ---- Battery packs (mirrors vanilla renderBatteryPacks) ----
export type PackRowView = {
  key: string;
  idx: string | number;
  soc: number | null | undefined;
  flow: string;
  flowClass: 'flow-in' | 'flow-out' | 'flow-idle';
  temp: { text: string; fault: boolean; title: string } | null;
  label: string;
  snTitle: string;
  isMain: boolean;
  needUpgrade: boolean;
};

const PACK_TEMP_PLAUSIBLE_C = { min: -20, max: 80 };
const MAIN_DEFAULT_WH = 5040;

export function packTemp(celsius: number | null | undefined, tempUnit: TempUnit) {
  if (celsius == null || celsius === 999 || Number.isNaN(Number(celsius))) return null;
  const c = Number(celsius);
  const text = formatTemp(c, tempUnit);
  if (c < PACK_TEMP_PLAUSIBLE_C.min || c > PACK_TEMP_PLAUSIBLE_C.max) {
    return {
      text,
      fault: true,
      title:
        `Reported value ${c}°C is outside the plausible Li-ion operating range ` +
        `(${PACK_TEMP_PLAUSIBLE_C.min} to ${PACK_TEMP_PLAUSIBLE_C.max}°C). ` +
        `Probably a BMS fault code or sensor glitch on this pack — not a real temperature ` +
        `reading (display-only; not used).`,
    };
  }
  return { text, fault: false, title: '' };
}

function systemSocOf(t: Telemetry | null, packs: BatteryPack[]): number | null {
  if (t?.system_soc_pct != null) return Number(t.system_soc_pct);
  const isBms = !!(t?.bms_source || packs.some((p) => p.source === 'bms'));
  if (isBms) return t?.battery_percent != null ? Number(t.battery_percent) : null;
  const mainPct = t?.battery_percent;
  const mainWh = Number(t?.main_capacity_wh) || MAIN_DEFAULT_WH;
  if (mainPct == null || !packs.length || !mainWh) return null;
  const packWh = Number(t?.pack_capacity_wh) || mainWh;
  let stored = (Number(mainPct) * mainWh) / 100;
  for (const p of packs) if (p.rb != null) stored += (p.rb * packWh) / 100;
  const pct = (stored / (mainWh + packs.length * packWh)) * 100;
  return Number.isFinite(pct) ? Math.max(0, Math.min(100, pct)) : null;
}

export function buildPacksView(status: StatusSnapshot | null, tempUnit: TempUnit) {
  const t = status?.telemetry ?? null;
  const packs = status?.battery_packs ?? [];
  const efBattery = (Array.isArray(t?.linked_ecoflow) ? t!.linked_ecoflow! : []).filter(
    (u) => (u.roles || []).includes('battery') && (u.fresh || u.telemetry?.battery_percent != null),
  );
  const systemSoc = systemSocOf(t, packs);
  const empty = { show: false, summary: '—', rows: [] as PackRowView[] };
  if (!packs.length && !efBattery.length) return empty;

  const isBms = !!(t?.bms_source || packs.some((p) => p.source === 'bms'));
  const mainPct = t?.battery_percent ?? null;
  const sysTxt = systemSoc != null ? ` · system ${Math.round(systemSoc)}%` : '';
  const withSoc = packs.filter((p) => p.rb != null);
  const avgPack = withSoc.length
    ? withSoc.reduce((s, p) => s + (p.rb || 0), 0) / withSoc.length
    : 0;
  const totalIn = packs.reduce((s, p) => s + (p.ip || 0), 0);
  const upgrades = packs.filter((p) => p.needUpgrade).length;
  const upgTxt = upgrades ? ` · ⬆ ${upgrades} update${upgrades > 1 ? 's' : ''}` : '';
  const offline = packs.filter((p) => p.error).length;
  const errTxt = offline ? ` · ${offline} offline` : '';

  let summary = isBms
    ? `${packs.length} BMS pack${packs.length === 1 ? '' : 's'} · avg ${Math.round(avgPack)}%${sysTxt}${errTxt}`
    : `${packs.length} packs · avg ${Math.round(avgPack)}%${sysTxt} · ${Number(totalIn).toLocaleString()} W in${upgTxt}`;

  const rows: PackRowView[] = [];
  if (isBms) {
    const inv = t?.inverter_soc_pct ?? t?.main_soc_pct ?? null;
    const ignoreInv = !!(t?.ignore_inverter_soc || status?.device_prefs?.ignore_inverter_soc);
    if (inv != null && !ignoreInv) {
      rows.push({
        key: 'main',
        idx: '★',
        soc: inv,
        flow: 'portal',
        flowClass: 'flow-idle',
        temp: null,
        label: 'Inverter (portal)',
        snTitle: 'Siseli cloud-reported SOC',
        isMain: true,
        needUpgrade: false,
      });
    }
  } else if (mainPct != null) {
    rows.push({
      key: 'main',
      idx: '★',
      soc: mainPct,
      flow: '',
      flowClass: 'flow-idle',
      temp: packTemp(t?.battery_temp_c, tempUnit),
      label: 'Main',
      snTitle: 'Host unit (cloud-reported SOC)',
      isMain: true,
      needUpgrade: false,
    });
  }

  packs.forEach((p, i) => {
    const sn = String(p.deviceSn || p.sn || '');
    const ip = p.ip != null ? Math.round(p.ip) : 0;
    const op = p.op != null ? Math.round(p.op) : 0;
    const order = typeof p.deviceOrder === 'number' ? p.deviceOrder : i;
    const label = p.alias || (sn ? `…${sn.slice(-6)}` : isBms ? 'BMS' : 'pack');
    const volts = p.voltage_v != null ? `${Number(p.voltage_v).toFixed(1)}V` : '';
    const flow = p.error
      ? String(p.error).slice(0, 18)
      : ip > 0
        ? `+${ip}W`
        : op > 0
          ? `−${op}W`
          : volts || 'idle';
    rows.push({
      key: `pack:${sn || i}`,
      idx: order + 1,
      soc: p.rb,
      flow,
      flowClass: p.error ? 'flow-idle' : ip > 0 ? 'flow-in' : op > 0 ? 'flow-out' : 'flow-idle',
      temp: packTemp(p.it, tempUnit),
      label,
      snTitle: [sn, volts, p.error].filter(Boolean).join(' · '),
      isMain: false,
      needUpgrade: !!p.needUpgrade,
    });
  });

  // Linked EcoFlow battery-role units appear as pack rows too.
  let efIdx = packs.length;
  const allLinked = Array.isArray(t?.linked_ecoflow) ? t!.linked_ecoflow! : [];
  allLinked.forEach((u, ui) => {
    if (!(u.roles || []).includes('battery')) return;
    const et = u.telemetry || {};
    const soc = et.battery_percent;
    if (soc == null && !u.fresh) return;
    efIdx += 1;
    const solarW = Math.round(Number(et.solar_input_w) || 0);
    const outW = Math.round(Number(et.output_power_w) || 0);
    const flow = !u.fresh ? 'stale' : solarW > 0 ? `+${solarW}W` : outW > 0 ? `−${outW}W` : 'idle';
    rows.push({
      key: `ef:${u.sn || ui}`,
      idx: efIdx,
      soc: soc != null ? Math.round(soc) : null,
      flow,
      flowClass: !u.fresh ? 'flow-idle' : solarW > 0 ? 'flow-in' : outW > 0 ? 'flow-out' : 'flow-idle',
      temp: packTemp(et.battery_temp_c, tempUnit),
      label: u.alias || 'EcoFlow',
      snTitle: [u.sn, u.fresh ? '' : 'stale'].filter(Boolean).join(' · '),
      isMain: false,
      needUpgrade: false,
    });
  });

  if (!rows.length) return empty;

  if (efBattery.length && !packs.length) {
    const efWithSoc = efBattery.filter((u) => u.telemetry?.battery_percent != null);
    const avg = efWithSoc.length
      ? efWithSoc.reduce((s, u) => s + Number(u.telemetry!.battery_percent), 0) / efWithSoc.length
      : 0;
    summary = `${efBattery.length} EcoFlow · avg ${Math.round(avg)}%${sysTxt}`;
  } else if (efBattery.length && packs.length) {
    summary = `${summary} · ${efBattery.length} EcoFlow`;
  }
  return { show: true, summary, rows };
}
