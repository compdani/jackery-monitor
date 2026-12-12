// Automation tab state and actions. The tab's four sub-panels share this one
// instance so drafts, lists and the shared busy flag survive subtab switches.
import { api, apiPost } from '$lib/api';
import { live } from '$lib/stores/live.svelte';
import { getString, setString, KEYS } from '$lib/prefs';
import type { DecisionRow, KasaDevice, Rule, RuleFiring, Subtab, Suggestion } from './types';

export function createAutomation() {
  let subtab = $state<Subtab>(
    (getString(KEYS.automationSubtab, 'controllers') as Subtab) || 'controllers',
  );
  let rules = $state.raw<Rule[]>([]);
  let kasa = $state.raw<KasaDevice[]>([]);
  let msg = $state('');
  let busy = $state(false);

  // Smart charge
  let scMode = $state('off');
  let scKasaHost = $state('');
  let scTargetSoc = $state(25);
  let scMaxChargeW = $state(800);
  let scStatus = $state.raw<Record<string, unknown> | null>(null);
  let scHistory = $state.raw<DecisionRow[]>([]);
  let scMsg = $state('');
  let scConflicts = $state.raw<Rule[]>([]);
  let scConflictsDismissed = $state(false);
  let scConflictsBusy = $state(false);

  const showScConflicts = $derived(
    scMode === 'active' && scConflicts.length > 0 && !scConflictsDismissed,
  );

  const scConflictHint = $derived(
    scConflicts.length === 1
      ? '1 enabled battery rule controls the same Kasa plug as smart-charge. It will fire on SOC thresholds and can undo charging decisions.'
      : `${scConflicts.length} enabled battery rules control the same Kasa plug as smart-charge. They will fire on SOC thresholds and can undo charging decisions.`,
  );

  // Solar charge
  let solMode = $state('off');
  let solKasaHost = $state('');
  let solStatus = $state.raw<Record<string, unknown> | null>(null);
  let solHistory = $state.raw<DecisionRow[]>([]);
  let solMsg = $state('');

  // Kasa credentials
  let kasaEmail = $state('');
  let kasaPassword = $state('');
  let kasaCredMsg = $state('');
  let kasaHasCreds = $state(false);

  // Rules form
  let ruleName = $state('');
  let ruleHost = $state('');
  let ruleSn = $state('');
  let ruleThreshold = $state(20);
  let ruleDirection = $state<'below' | 'above'>('below');
  let ruleAction = $state<'on' | 'off'>('on');
  let ruleMsg = $state('');
  let historyRuleId = $state<string | null>(null);
  let ruleFirings = $state.raw<RuleFiring[]>([]);
  let historyLoading = $state(false);

  // Insights
  let insights = $state.raw<{
    pending?: number;
    suggestions?: Suggestion[];
    status?: string;
  } | null>(null);

  const deviceSn = $derived(live.activeDeviceSn());
  const jackeryDevices = $derived(live.devices || []);

  function setSubtab(name: Subtab) {
    subtab = name;
    setString(KEYS.automationSubtab, name);
  }

  function snQ(sn?: string) {
    const s = sn || deviceSn;
    return s ? `?device_sn=${encodeURIComponent(s)}` : '';
  }

  async function loadRules() {
    try {
      const j = await api<{ rules?: Rule[] }>('/automation/rules');
      rules = j.rules || [];
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Failed to load rules';
    }
  }

  async function loadKasa() {
    try {
      const sn = deviceSn;
      const q = sn ? `?jackery_sn=${encodeURIComponent(sn)}` : '';
      const j = await api<{ devices?: KasaDevice[] }>(`/kasa/saved${q}`);
      kasa = j.devices || [];
    } catch {
      try {
        const j = await api<{ devices?: KasaDevice[] }>('/kasa/saved');
        kasa = j.devices || [];
      } catch {
        kasa = [];
      }
    }
  }

  async function loadKasaCreds() {
    try {
      const j = await api<{ has_credentials?: boolean; email?: string }>(
        '/kasa/credentials',
      );
      kasaHasCreds = !!j.has_credentials;
      if (j.email) kasaEmail = j.email;
    } catch {
      kasaHasCreds = false;
    }
  }

  async function loadSmart() {
    const sn = deviceSn;
    if (!sn) {
      scStatus = null;
      scHistory = [];
      scConflicts = [];
      scConflictsDismissed = false;
      return;
    }
    try {
      const q = snQ(sn);
      const [cfgPayload, st] = await Promise.all([
        api<{
          config?: Record<string, unknown>;
          conflicting_rules?: Rule[];
        }>(`/smart_charge/config${q}`),
        api<Record<string, unknown>>(`/smart_charge/status${q}`).catch(() => null),
      ]);
      const cfg = cfgPayload.config || {};
      scMode = String(cfg.mode ?? 'off');
      scKasaHost = String(cfg.kasa_device_host ?? '');
      scTargetSoc = Number(cfg.target_sunrise_soc_pct ?? cfg.target_soc_pct ?? 25);
      scMaxChargeW = Number(
        cfg.max_charge_w ?? st?.observed_max_charge_w ?? 800,
      );
      scStatus = st;
      scHistory = Array.isArray(st?.history)
        ? (st.history as DecisionRow[]).slice(0, 12)
        : Array.isArray(st?.recent_decisions)
          ? (st.recent_decisions as DecisionRow[]).slice(0, 12)
          : [];
      const conflicts = Array.isArray(cfgPayload.conflicting_rules)
        ? cfgPayload.conflicting_rules
        : [];
      scConflicts = conflicts;
      if (!conflicts.length) scConflictsDismissed = false;
    } catch (err) {
      scMsg = err instanceof Error ? err.message : 'Smart charge load failed';
    }
  }

  async function loadSolar() {
    const sn = deviceSn;
    if (!sn) {
      solStatus = null;
      solHistory = [];
      return;
    }
    try {
      const q = snQ(sn);
      const [cfgPayload, st] = await Promise.all([
        api<{ config?: Record<string, unknown> }>(`/solar_charge/config${q}`),
        api<Record<string, unknown>>(`/solar_charge/status${q}`).catch(() => null),
      ]);
      const cfg = (cfgPayload.config || st?.config || {}) as Record<string, unknown>;
      solMode = String(cfg.mode ?? 'off');
      solKasaHost = String(cfg.kasa_device_host ?? '');
      solStatus = st;
      solHistory = Array.isArray(st?.recent_decisions)
        ? (st.recent_decisions as DecisionRow[]).slice(0, 12)
        : [];
    } catch (err) {
      solMsg = err instanceof Error ? err.message : 'Solar charge load failed';
    }
  }

  async function loadInsights() {
    try {
      const sn = deviceSn;
      const qs = new URLSearchParams({ status: 'pending' });
      if (sn) qs.set('device_sn', sn);
      const j = await api<{
        pending?: number;
        suggestions?: Suggestion[];
        status?: string;
      }>(`/algorithm/suggestions?${qs}`);
      insights = j;
    } catch {
      insights = { status: 'Advisor unavailable', suggestions: [] };
    }
  }

  // Loads don't set `busy`: it disables every button, and the slowest of
  // these (the advisor's suggestions) can take a long time on the Pi.
  async function refreshAll() {
    msg = '';
    await Promise.all([
      loadRules(),
      loadKasa(),
      loadKasaCreds(),
      loadSmart(),
      loadSolar(),
      loadInsights(),
    ]);
  }

  /** Initial load + listeners; returns the cleanup. Call from the tab's onMount. */
  function mount() {
    void refreshAll();
    const onKasa = () => void loadKasa();
    window.addEventListener('monitor-kasa-updated', onKasa);
    const offDevice = live.onDeviceChange(() => {
      scConflictsDismissed = false;
      void loadSmart();
      void loadSolar();
      void loadKasa();
      void loadInsights();
      if (!ruleSn) ruleSn = live.activeDeviceSn() || '';
    });
    return () => { offDevice(); window.removeEventListener('monitor-kasa-updated', onKasa); };
  }

  async function saveSmart(e: SubmitEvent) {
    e.preventDefault();
    const sn = deviceSn;
    if (!sn) {
      scMsg = 'No active device.';
      return;
    }
    busy = true;
    scMsg = 'Saving…';
    try {
      const saved = await apiPost<{
        config?: Record<string, unknown>;
        conflicting_rules?: Rule[];
      }>(`/smart_charge/config${snQ(sn)}`, {
        mode: scMode,
        kasa_device_host: scKasaHost || null,
        target_sunrise_soc_pct: scTargetSoc,
        max_charge_w: scMaxChargeW,
      });
      scMsg = 'Saved.';
      if (Array.isArray(saved.conflicting_rules)) {
        scConflicts = saved.conflicting_rules;
        if (!saved.conflicting_rules.length) scConflictsDismissed = false;
        if (saved.config?.mode != null) scMode = String(saved.config.mode);
      } else {
        await loadSmart();
      }
    } catch (err) {
      scMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function disableScConflicts() {
    const ids = scConflicts.map((r) => r.id).filter(Boolean);
    if (!ids.length) return;
    scConflictsBusy = true;
    try {
      await apiPost('/automation/rules/disable', { rule_ids: ids });
      await Promise.all([loadSmart(), loadRules()]);
      scMsg = 'Conflicting rules disabled.';
    } catch (err) {
      scMsg =
        err instanceof Error
          ? `Disable failed: ${err.message}`
          : 'Disable failed';
    } finally {
      scConflictsBusy = false;
    }
  }

  function ignoreScConflicts() {
    scConflictsDismissed = true;
  }

  async function evaluateSmart() {
    busy = true;
    scMsg = 'Evaluating…';
    try {
      const j = await apiPost<{ plan?: Record<string, unknown>; narration?: string }>(
        `/smart_charge/evaluate_now${snQ()}`,
      );
      scMsg = j.narration
        ? String(j.narration)
        : j.plan
          ? `Plan: ${String(j.plan.action ?? '—')} — ${String(j.plan.reason ?? '')}`
          : 'No plan (controller off or no device).';
      await loadSmart();
    } catch (err) {
      scMsg = err instanceof Error ? err.message : 'Evaluate failed';
    } finally {
      busy = false;
    }
  }

  async function saveSolar(e: SubmitEvent) {
    e.preventDefault();
    const sn = deviceSn;
    if (!sn) {
      solMsg = 'No active device.';
      return;
    }
    busy = true;
    solMsg = 'Saving…';
    try {
      await apiPost(`/solar_charge/config${snQ(sn)}`, {
        mode: solMode,
        kasa_device_host: solKasaHost || null,
      });
      solMsg = 'Saved.';
      await loadSolar();
    } catch (err) {
      solMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function evaluateSolar() {
    busy = true;
    solMsg = 'Evaluating…';
    try {
      const j = await apiPost<{ plan?: Record<string, unknown>; reason?: string }>(
        `/solar_charge/evaluate_now${snQ()}`,
      );
      solMsg = j.plan
        ? `Plan: ${String(j.plan.action ?? '—')} — ${String(j.plan.reason ?? '')}`
        : j.reason || 'No plan.';
      await loadSolar();
    } catch (err) {
      solMsg = err instanceof Error ? err.message : 'Evaluate failed';
    } finally {
      busy = false;
    }
  }

  async function toggleKasa(d: KasaDevice) {
    busy = true;
    try {
      await apiPost('/kasa/test', { host: d.host, on: !d.is_on });
      await loadKasa();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Toggle failed';
    } finally {
      busy = false;
    }
  }

  async function saveKasaCreds(e: SubmitEvent) {
    e.preventDefault();
    busy = true;
    kasaCredMsg = 'Saving…';
    try {
      await apiPost('/kasa/credentials', {
        email: kasaEmail.trim(),
        password: kasaPassword,
      });
      kasaPassword = '';
      kasaCredMsg = 'Credentials saved.';
      await loadKasaCreds();
    } catch (err) {
      kasaCredMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  async function toggleRule(rule: Rule) {
    busy = true;
    try {
      await apiPost('/automation/rules', { ...rule, enabled: !rule.enabled });
      await loadRules();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Update failed';
    } finally {
      busy = false;
    }
  }

  async function createRule(e: SubmitEvent) {
    e.preventDefault();
    if (!ruleHost) {
      ruleMsg = 'Pick a Kasa host.';
      return;
    }
    if (!ruleSn) {
      ruleMsg = 'Pick a device SN.';
      return;
    }
    busy = true;
    ruleMsg = 'Saving…';
    try {
      const kasaDev = kasa.find((d) => d.host === ruleHost);
      const jdev = jackeryDevices.find((d) => d.device_sn === ruleSn);
      await apiPost('/automation/rules', {
        name: ruleName.trim() || `SOC ${ruleDirection} ${ruleThreshold}%`,
        operator: ruleDirection === 'below' ? '<' : '>',
        value: ruleThreshold,
        action: ruleAction,
        kasa_host: ruleHost,
        kasa_alias: kasaDev?.alias || ruleHost,
        jackery_device_sn: ruleSn,
        jackery_device_name: jdev?.name || jdev?.model_name || ruleSn,
        enabled: true,
        trigger: 'battery_percent',
      });
      ruleMsg = 'Rule created.';
      ruleName = '';
      await loadRules();
    } catch (err) {
      ruleMsg = err instanceof Error ? err.message : 'Create failed';
    } finally {
      busy = false;
    }
  }

  async function deleteRule(rule: Rule) {
    if (!confirm(`Delete rule “${rule.name || rule.id}”?`)) return;
    busy = true;
    try {
      await api(`/automation/rules/${encodeURIComponent(rule.id)}`, {
        method: 'DELETE',
      });
      if (historyRuleId === rule.id) {
        historyRuleId = null;
        ruleFirings = [];
      }
      await loadRules();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Delete failed';
    } finally {
      busy = false;
    }
  }

  async function showRuleHistory(rule: Rule) {
    historyRuleId = rule.id;
    historyLoading = true;
    try {
      const j = await api<{
        firings?: RuleFiring[];
      }>(`/automation/rules/${encodeURIComponent(rule.id)}/history?days=30`);
      ruleFirings = j.firings || [];
    } catch (err) {
      ruleFirings = [];
      msg = err instanceof Error ? err.message : 'History failed';
    } finally {
      historyLoading = false;
    }
  }

  async function applySuggestion(s: Suggestion) {
    if (!s.id) return;
    busy = true;
    try {
      await apiPost(`/algorithm/suggestions/${encodeURIComponent(s.id)}/apply`);
      await loadInsights();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Apply failed';
    } finally {
      busy = false;
    }
  }

  async function dismissSuggestion(s: Suggestion) {
    if (!s.id) return;
    busy = true;
    try {
      await apiPost(`/algorithm/suggestions/${encodeURIComponent(s.id)}/dismiss`);
      await loadInsights();
    } catch (err) {
      msg = err instanceof Error ? err.message : 'Dismiss failed';
    } finally {
      busy = false;
    }
  }

  function fmtFired(ts?: number | null) {
    if (ts == null) return 'never';
    return new Date(ts * 1000).toLocaleString([], {
      month: 'short',
      day: 'numeric',
      hour: 'numeric',
      minute: '2-digit',
    });
  }

  function statusLine(st: Record<string, unknown> | null): string {
    if (!st) return '—';
    const hist = st.history as DecisionRow[] | undefined;
    const recent = st.recent_decisions as DecisionRow[] | undefined;
    const latest = hist?.[0] || recent?.[0];
    if (latest) {
      return `${latest.action || '—'} · ${latest.reason || ''}`.trim();
    }
    return String(st.state ?? st.reason ?? '—');
  }

  return {
    get subtab() {
      return subtab;
    },
    set subtab(v) {
      subtab = v;
    },
    get rules() {
      return rules;
    },
    set rules(v) {
      rules = v;
    },
    get kasa() {
      return kasa;
    },
    set kasa(v) {
      kasa = v;
    },
    get msg() {
      return msg;
    },
    set msg(v) {
      msg = v;
    },
    get busy() {
      return busy;
    },
    set busy(v) {
      busy = v;
    },
    get scMode() {
      return scMode;
    },
    set scMode(v) {
      scMode = v;
    },
    get scKasaHost() {
      return scKasaHost;
    },
    set scKasaHost(v) {
      scKasaHost = v;
    },
    get scTargetSoc() {
      return scTargetSoc;
    },
    set scTargetSoc(v) {
      scTargetSoc = v;
    },
    get scMaxChargeW() {
      return scMaxChargeW;
    },
    set scMaxChargeW(v) {
      scMaxChargeW = v;
    },
    get scStatus() {
      return scStatus;
    },
    set scStatus(v) {
      scStatus = v;
    },
    get scHistory() {
      return scHistory;
    },
    set scHistory(v) {
      scHistory = v;
    },
    get scMsg() {
      return scMsg;
    },
    set scMsg(v) {
      scMsg = v;
    },
    get scConflicts() {
      return scConflicts;
    },
    set scConflicts(v) {
      scConflicts = v;
    },
    get scConflictsDismissed() {
      return scConflictsDismissed;
    },
    set scConflictsDismissed(v) {
      scConflictsDismissed = v;
    },
    get scConflictsBusy() {
      return scConflictsBusy;
    },
    set scConflictsBusy(v) {
      scConflictsBusy = v;
    },
    get solMode() {
      return solMode;
    },
    set solMode(v) {
      solMode = v;
    },
    get solKasaHost() {
      return solKasaHost;
    },
    set solKasaHost(v) {
      solKasaHost = v;
    },
    get solStatus() {
      return solStatus;
    },
    set solStatus(v) {
      solStatus = v;
    },
    get solHistory() {
      return solHistory;
    },
    set solHistory(v) {
      solHistory = v;
    },
    get solMsg() {
      return solMsg;
    },
    set solMsg(v) {
      solMsg = v;
    },
    get kasaEmail() {
      return kasaEmail;
    },
    set kasaEmail(v) {
      kasaEmail = v;
    },
    get kasaPassword() {
      return kasaPassword;
    },
    set kasaPassword(v) {
      kasaPassword = v;
    },
    get kasaCredMsg() {
      return kasaCredMsg;
    },
    set kasaCredMsg(v) {
      kasaCredMsg = v;
    },
    get kasaHasCreds() {
      return kasaHasCreds;
    },
    set kasaHasCreds(v) {
      kasaHasCreds = v;
    },
    get ruleName() {
      return ruleName;
    },
    set ruleName(v) {
      ruleName = v;
    },
    get ruleHost() {
      return ruleHost;
    },
    set ruleHost(v) {
      ruleHost = v;
    },
    get ruleSn() {
      return ruleSn;
    },
    set ruleSn(v) {
      ruleSn = v;
    },
    get ruleThreshold() {
      return ruleThreshold;
    },
    set ruleThreshold(v) {
      ruleThreshold = v;
    },
    get ruleDirection() {
      return ruleDirection;
    },
    set ruleDirection(v) {
      ruleDirection = v;
    },
    get ruleAction() {
      return ruleAction;
    },
    set ruleAction(v) {
      ruleAction = v;
    },
    get ruleMsg() {
      return ruleMsg;
    },
    set ruleMsg(v) {
      ruleMsg = v;
    },
    get historyRuleId() {
      return historyRuleId;
    },
    set historyRuleId(v) {
      historyRuleId = v;
    },
    get historyLoading() {
      return historyLoading;
    },
    get ruleFirings() {
      return ruleFirings;
    },
    set ruleFirings(v) {
      ruleFirings = v;
    },
    get insights() {
      return insights;
    },
    set insights(v) {
      insights = v;
    },
    get showScConflicts() {
      return showScConflicts;
    },
    get scConflictHint() {
      return scConflictHint;
    },
    get deviceSn() {
      return deviceSn;
    },
    get jackeryDevices() {
      return jackeryDevices;
    },
    setSubtab,
    snQ,
    loadRules,
    loadKasa,
    loadKasaCreds,
    loadSmart,
    loadSolar,
    loadInsights,
    refreshAll,
    mount,
    saveSmart,
    disableScConflicts,
    ignoreScConflicts,
    evaluateSmart,
    saveSolar,
    evaluateSolar,
    toggleKasa,
    saveKasaCreds,
    toggleRule,
    reloadRules: loadRules,
    createRule,
    deleteRule,
    showRuleHistory,
    applySuggestion,
    dismissSuggestion,
    fmtFired,
    statusLine,
  };
}

export type Automation = ReturnType<typeof createAutomation>;
