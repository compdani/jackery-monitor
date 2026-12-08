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
