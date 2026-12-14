export type SiseliControlOption = { value: number | string; label: string };

/** Normalized inverter setting from `status.siseli_controls` (server `normalize_controls`). */
export type SiseliControl = {
  canonical: string;
  name?: string;
  unit?: string;
  hint?: string;
  kind?: 'number' | 'select' | 'switch' | string;
  value?: number | string | boolean | null;
  min?: number;
  max?: number;
  step?: number;
  options?: SiseliControlOption[];
  on_value?: number;
  off_value?: number;
  dynamic?: boolean;
};

export type LinkedEcoflow = {
  sn?: string;
  alias?: string;
  roles?: string[];
  fresh?: boolean;
  telemetry?: {
    battery_percent?: number | null;
    battery_temp_c?: number | null;
    battery_status?: number | null;
    solar_input_w?: number | null;
    output_power_w?: number | null;
    input_power_w?: number | null;
    ac_input_w?: number | null;
    ac_on?: boolean | null;
    dc_on?: boolean | null;
    /** Open: the rest of the EcoFlow telemetry map (vendor-specific keys). */
    [key: string]: unknown;
  };
  /** Open: raw EcoFlow quota fields; only the PV inputs are read here. */
  detail?: { pow_get_pv?: number | null; pow_get_pv2?: number | null; [key: string]: unknown };
};

/** One row of `status.battery_packs` (Jackery expansion or Siseli BMS pack). */
export type BatteryPack = {
  sn?: string;
  deviceSn?: string;
  alias?: string;
  deviceOrder?: number;
  /** State of charge, percent. */
  rb?: number | null;
  /** Input / output watts. */
  ip?: number;
  op?: number;
  /** Pack temperature, °C (999 = unknown). */
  it?: number | null;
  temp?: number;
  voltage_v?: number | null;
  source?: string;
  error?: string;
  needUpgrade?: boolean;
};

export type Telemetry = {
  battery_percent?: number | null;
  system_soc_pct?: number | null;
  main_soc_pct?: number | null;
  capacity_wh?: number | null;
  main_capacity_wh?: number | null;
  pack_capacity_wh?: number | null;
  battery_temp_c?: number | null;
  input_power_w?: number | null;
  output_power_w?: number | null;
  solar_input_w?: number | null;
  ac_input_w?: number | null;
  car_input_w?: number | null;
  ac_on?: boolean | null;
  dc_on?: boolean | null;
  usb_on?: boolean | null;
  car_on?: boolean | null;
  time_remaining_h?: number | null;
  time_to_full_h?: number | null;
  ac_output_v?: number | null;
  ac_output_v_l1?: number | null;
  ac_output_hz?: number | null;
  ups_on?: boolean | null;
  super_charge_on?: boolean | null;
  error_code?: unknown;
  /** Pre-merge Siseli inverter PV watts (solar_input_w may include linked EcoFlow). */
  siseli_solar_w?: number | null;
  pv_voltage_v?: number | null;
  pv_current_a?: number | null;
  inverter_soc_pct?: number | null;
  bms_source?: boolean | string | null;
  ignore_inverter_soc?: boolean | null;
  linked_ecoflow?: LinkedEcoflow[];
  solar_inputs?: { id?: string; device_sn?: string; source?: string; label?: string; watts?: number }[];
  load_inputs?: { id?: string; label?: string; watts?: number }[];
  history?: (Telemetry & { ts: number })[];
  /**
   * Open on purpose: telemetry is a vendor map on the server too
   * (StatusSnapshot.Telemetry map[string]any in internal/server/status_types.go);
   * Jackery, Siseli, EcoFlow and BLE BMS each add their own keys.
   */
  [key: string]: unknown;
};

export type FleetDevice = {
  device_id: string;
  device_sn?: string;
  name?: string;
  model_name?: string;
  soc_pct?: number | null;
  solar_w?: number | null;
  ac_input_w?: number | null;
  feed_in_w?: number | null;
  output_w?: number | null;
  pack_count?: number;
  battery_status?: number;
  source?: string;
  age_s?: number | null;
};

export type CloudDevice = {
  device_id: string;
  device_sn?: string;
  name?: string;
  model_name?: string;
  model_code?: number | string;
  source?: string;
};

/** Fleet poller health. Mirrors Go `RuntimeHealth` (internal/server/status_types.go). */
export type RuntimeHealth = {
  state: string;
  error: unknown;
  last_poll_ts: unknown;
};

/**
 * `/api/status` document (also streamed over /ws).
 *
 * Wire contract: mirrors `StatusSnapshot` in internal/server/status_types.go.
 * The top-level key set is closed and pinned by
 * internal/server/testdata/wire_contract.json (Go TestWireContractKeys and
 * tests/wire_contract.test.mjs fail on drift). Nested vendor objects stay open.
 */
export type StatusSnapshot = {
  connection_status?: string;
  connection_error?: string | null;
  source?: string;
  backend?: string;
  last_update_ts?: number | null;
  low_battery_threshold?: number | null;
  mock_mode?: boolean;
  device?: {
    name?: string;
    device_id?: string;
    source?: string;
    device_sn?: string;
    portal_name?: string;
    model_code?: number | string;
  } | null;
  telemetry?: Telemetry | null;
  history?: (Telemetry & { ts?: number | null })[];
  battery_packs?: BatteryPack[];
  siseli_controls?: SiseliControl[];
  energy?: {
    today?: {
      output_wh?: number;
      input_wh?: number;
      solar_wh?: number;
      ac_input_wh?: number;
      solar_charge_diverted_wh?: number;
    };
    today_savings?: unknown;
    cost_plan?: { currency?: string };
  };
  cloud?: {
    devices?: CloudDevice[];
    devices_overview?: FleetDevice[];
    /** EcoFlow units that are part of a Siseli inverter (kept out of the fleet). */
    linked_devices?: { sn: string; name?: string; parent_sn?: string }[];
    selected_device_id?: string;
    pause_until?: number | null;
    contested_until?: number | null;
    pause_remaining_s?: number | null;
    contested_remaining_s?: number | null;
    mqtt_connected?: boolean;
    mqtt_error?: string;
    age_s?: number | null;
    http_age_s?: number | null;
  };
  device_prefs?: {
    alias?: string;
    solar_flow_unified?: boolean;
    load_sources?: string[];
    /** Canonical Siseli control keys pinned to the Live tab. */
    live_controls?: string[];
    ignore_inverter_soc?: boolean;
    calc_grid?: boolean;
  };
  siseli?: RuntimeHealth;
  ecoflow?: RuntimeHealth;
  inverter_watchdog?: WatchdogSummary;
};

/** AC auto-recovery state. Mirrors Go `WatchdogSummary` (internal/server/status_types.go). */
export type WatchdogSummary = {
  consecutive_attempts?: number;
  error_message?: string | null;
  last_attempt_ts?: number;
  hw_trip_active?: boolean;
};

export type TabName =
  | 'live'
  | 'energy'
  | 'forecast'
  | 'device'
  | 'automation'
  | 'logs'
  | 'settings'
  | 'ble';

export const VALID_TABS: ReadonlySet<TabName> = new Set([
  'live',
  'energy',
  'forecast',
  'device',
  'automation',
  'logs',
  'settings',
  'ble',
]);

// ---- Device tab API rows (shared by tabs/device/* cards) ----

/** A Siseli inverter the user can link a pack / EcoFlow unit to (subset of CloudDevice). */
export type InverterOption = { device_id: string; device_sn?: string; name?: string };

/** `/api/ecoflow/credentials` devices[] row. */
export type EcoflowDevice = {
  sn?: string;
  raw_sn?: string;
  alias?: string;
  device_type?: string;
  capacity_wh?: number | null;
  siseli_device_sn?: string | null;
  roles?: string[] | null;
};

/** `/api/bms/saved` row: live values live under `reading` (no top-level `online`). */
export type BmsPack = {
  mac?: string;
  alias?: string;
  capacity_wh?: number | null;
  siseli_device_sn?: string | null;
  error?: string | null;
  last_seen_ts?: number | null;
  reading?: { soc_pct?: number | null; error?: string | null; ts?: number | null };
};

/** `/api/devices/params` row. */
export type DeviceParam = {
  key: string;
  value?: number | null;
  source?: string;
  unit?: string;
  label?: string;
  n_samples?: number;
  note?: string;
};

// ---- Wire-contract mirrors of Go structs ----
// Each type below mirrors a Go struct field-for-field (JSON keys). The key
// sets are pinned by internal/server/testdata/wire_contract.json; Go
// TestWireContractKeys and tests/wire_contract.test.mjs fail on drift.

/** One `/api/forecast` `forecast[]` hour. Mirrors Go `forecast.HourRow` (internal/forecast/hour_row.go). */
export type ForecastHour = {
  ts: number;
  duration_h: number;
  solar_w: number;
  ghi_w_m2: number;
  solar_w_raw: number;
  solar_shade_factor: number;
  solar_w_uncapped: number;
  solar_capped: boolean;
  solar_source: string;
  load_w: number;
  cloud_cover_pct: number;
  predicted_soc: number;
  extra_load_w_applied: number;
};

/** `/api/smart_charge/config` `config`. Mirrors Go `automation.SmartSettings` (internal/automation/smart_supervisor.go). */
export type SmartChargeConfig = {
  mode: 'off' | 'test' | 'active';
  target_sunrise_soc_pct: number;
  max_charge_w: number;
  kasa_device_host: string;
  max_on_duration_minutes: number;
  claude_enabled: boolean;
};

/** `/api/solar_charge/config` `config`. Mirrors Go `automation.SolarSettings` (internal/automation/solar_settings.go). */
export type SolarChargeConfig = {
  mode: 'off' | 'test' | 'active';
  kasa_device_host: string | null;
  car_load_w: number;
  comfort_high_pct: number;
  comfort_low_pct: number;
  min_hold_s: number;
  surplus_buffer_w: number;
  on_hysteresis_pp: number;
  safety_margin_pp: number;
  no_load_verify_delay_s: number;
  no_load_threshold_w: number;
  no_load_cooldown_s: number;
  inverter_protect_load_w: number;
  inverter_protect_cooldown_s: number;
  max_system_load_w: number;
  balance_every_days: number;
  balance_target_main_pct: number;
  balance_spread_trigger_pp: number;
  balance_max_window_days: number;
};

/** Solar-charge controller state. Mirrors Go `automation.SolarState` (internal/automation/solar_supervisor.go). */
export type SolarChargeState = {
  plug_is_on: boolean;
  last_toggle_ts: number;
  last_overload_ts: number;
  verify_pre_output_w: number | null;
  verify_deadline_ts: number;
  learned_load_w: number | null;
  plug_power_w: number | null;
  plug_power_ts: number;
  no_load_cooldown_until: number;
  balance_opened_ts: number | null;
  pending: boolean;
  last_error: string;
};
