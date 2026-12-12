// Automation tab API row shapes.

export type Subtab = 'controllers' | 'devices' | 'rules' | 'insights';

export type Rule = {
  id: string;
  name?: string;
  enabled?: boolean;
  action?: string;
  operator?: string;
  value?: number;
  trigger?: string;
  kasa_alias?: string;
  kasa_host?: string;
  device_sn?: string;
  jackery_device_sn?: string;
  last_fired?: number | null;
  last_error?: string | null;
  match?: 'all' | 'any';
  conditions?: RuleCondition[];
  actions?: RuleAction[];
  cooldown_s?: number;
  once?: boolean;
  disarmed_at?: number;
  summary?: string;
};

export type RuleCondition = {
  source: 'device' | 'tesla';
  device_sn?: string;
  metric: string;
  operator: '<' | '<=' | '=' | '>=' | '>';
  value: number;
};

export type RuleAction = {
  kind: 'output' | 'kasa' | 'siseli_load' | 'tesla' | 'wait';
  device_sn?: string;
  port?: string;
  kasa_host?: string;
  on?: boolean;
  command?: string;
  percent?: number;
  seconds?: number;
};

export type TopologyConfig = {
  tesla_connection: 'none' | 'explorer' | 'delta';
  explorer_sn: string;
  explorer_port: string;
  feeder_sn: string;
  delta_sn: string;
  delta_port: string;
  feeder_floor_pct: number;
  explorer_floor_pct: number;
  delta_floor_pct: number;
  feed_start_explorer_pct: number;
  feed_stop_explorer_pct: number;
  stop_delay_s: number;
  hysteresis_pct: number;
  feed_link: boolean;
};

export type TopologyStatus = {
  config: TopologyConfig;
  state: {
    stopped?: boolean;
    feeding_by_controller?: boolean;
    last_reason?: string;
    last_decided_at?: number;
    last_error?: string;
  };
  running?: boolean;
  soc?: Record<string, number | null>;
  feeder_load_on?: boolean;
  tesla_plugged_in?: boolean;
};

export type KasaDevice = {
  host: string;
  alias?: string;
  online?: boolean;
  is_on?: boolean;
  error?: string | null;
};

export type Suggestion = {
  id?: string;
  title?: string;
  summary?: string;
  reasoning?: string;
  confidence?: string;
  severity?: string;
  kind?: string;
};

export type DecisionRow = {
  decided_at?: number;
  action?: string;
  reason?: string;
  mode?: string;
  executed?: boolean;
};

export type RuleFiring = {
  fired_at?: number;
  action?: string;
  soc_at_fire?: number;
  reason?: string;
  trigger?: string;
  step?: number;
  steps?: number;
  executed?: boolean;
  error?: string;
};
