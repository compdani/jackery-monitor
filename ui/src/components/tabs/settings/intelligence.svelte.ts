// Settings → Intelligence (AI provider, Anthropic, OpenAI-compatible) state and
// actions. Created by SettingsTab so drafts survive subtab switches and the
// initial loads still run when the tab mounts.
import { api, apiPost } from '$lib/api';

/** Shared with the rest of SettingsTab: one busy flag and the collapse prefs. */
export type SettingsUi = {
  busy: boolean;
  isCollapsed: (key: string, defaultCollapsed?: boolean) => boolean;
  toggleCollapse: (key: string) => void;
};

type AiModel = { id: string; display_name?: string; supports_1m?: boolean };
const ANTHROPIC_1M_SUFFIX = '@1m';

export function createIntelligence(ui: SettingsUi) {
  let aiProvider = $state('anthropic');
  let aiMsg = $state('');

  let anthropicLine = $state('—');
  let anthropicChip = $state('');
  let anthropicKey = $state('');
  let anthropicMsg = $state('');
  let anthropicModels = $state.raw<AiModel[]>([]);
  let anthropicModelsMsg = $state('');
  let akAdvisorModel = $state('');
  let akNarratorModel = $state('');
  let akAdvisorEffort = $state('high');

  let openaiLine = $state('—');
  let openaiChip = $state('');
  let openaiKey = $state('');
  let openaiMsg = $state('');
  let openaiModels = $state.raw<AiModel[]>([]);
  let openaiModelsMsg = $state('');
  let oaAdvisorModel = $state('');
  let oaNarratorModel = $state('');
  let oaAdvisorEffort = $state('high');
  type CompatPreset = { id: string; label: string; base_url: string; hint: string };
  let oaCompatPresets = $state.raw<CompatPreset[]>([]);
  let oaCompatPreset = $state('openai');
  let oaBaseUrl = $state('');
  let oaResolvedBaseUrl = $state('');

  async function loadAiProvider() {
    try {
      const j = await api<{ provider?: string }>('/ai/provider');
      aiProvider = j.provider || 'anthropic';
    } catch {
      /* ignore */
    }
  }

  async function loadAnthropic() {
    try {
      const ak = await api<{ has_key?: boolean; source?: string; masked?: string }>('/anthropic/key');
      anthropicChip = ak.has_key ? 'connected' : 'not configured';
      anthropicLine = ak.has_key
        ? ak.source === 'env'
          ? 'Configured via env var on the server — UI changes here only affect the on-disk key.'
          : 'API key saved. Advisor + AI narration unlock when Anthropic is active.'
        : 'No key saved. Enter one below to use Anthropic as the active provider.';
    } catch {
      anthropicChip = 'unavailable';
      anthropicLine = 'Status unavailable.';
    }
    try {
      const [modelsJ, prefsJ] = await Promise.all([
        api<{ models?: AiModel[]; source?: string; error?: string }>('/anthropic/models'),
        api<{
          advisor_model?: string;
          advisor_1m_context?: boolean;
          advisor_thinking_effort?: string;
          narrator_model?: string;
        }>('/anthropic/prefs'),
      ]);
      anthropicModels = modelsJ.models || [];
      const adv = prefsJ.advisor_model || '';
      akAdvisorModel = adv
        ? prefsJ.advisor_1m_context
          ? `${adv}${ANTHROPIC_1M_SUFFIX}`
          : adv
        : '';
      akNarratorModel = prefsJ.narrator_model || '';
      akAdvisorEffort = prefsJ.advisor_thinking_effort || 'high';
      anthropicModelsMsg = sourceLabel(modelsJ.source, 'Anthropic', modelsJ.error);
    } catch (err) {
      anthropicModelsMsg = err instanceof Error ? err.message : 'Failed to load models';
    }
  }

  async function loadOpenAI() {
    try {
      const oa = await api<{ has_key?: boolean; source?: string }>('/openai/key');
      openaiChip = oa.has_key ? 'connected' : 'not configured';
      openaiLine = oa.has_key
        ? oa.source === 'env'
          ? 'Configured via env var — UI changes here only affect the on-disk key.'
          : 'API key saved.'
        : 'No key saved. Enter one below to use the OpenAI-compatible provider.';
    } catch {
      openaiChip = 'unavailable';
      openaiLine = 'Status unavailable.';
    }
    try {
      const [modelsJ, prefsJ, compatJ] = await Promise.all([
        api<{ models?: AiModel[]; source?: string; error?: string; base_url?: string }>(
          '/openai/models',
        ),
        api<{
          openai_advisor_model?: string;
          openai_narrator_model?: string;
          openai_advisor_effort?: string;
          openai_compat_preset?: string;
          openai_base_url?: string;
        }>('/anthropic/prefs'),
        api<{
          presets?: CompatPreset[];
          preset?: string;
          base_url?: string;
          resolved_base_url?: string;
        }>('/openai/compat'),
      ]);
      openaiModels = modelsJ.models || [];
      oaAdvisorModel = prefsJ.openai_advisor_model || '';
      oaNarratorModel = prefsJ.openai_narrator_model || '';
      oaAdvisorEffort = prefsJ.openai_advisor_effort || 'high';
      oaCompatPresets = compatJ.presets || [];
      oaCompatPreset = prefsJ.openai_compat_preset || compatJ.preset || 'openai';
      oaResolvedBaseUrl = compatJ.resolved_base_url || modelsJ.base_url || '';
      const savedUrl = prefsJ.openai_base_url || '';
      const presetMeta = oaCompatPresets.find((p) => p.id === oaCompatPreset);
      oaBaseUrl =
        savedUrl ||
        oaResolvedBaseUrl ||
        presetMeta?.base_url ||
        '';
      const vendor =
        oaCompatPresets.find((p) => p.id === oaCompatPreset)?.label || 'OpenAI-compatible';
      openaiModelsMsg = sourceLabel(modelsJ.source, vendor, modelsJ.error);
    } catch (err) {
      openaiModelsMsg = err instanceof Error ? err.message : 'Failed to load models';
    }
  }

  /** Presets where the Base URL field is editable (local / custom). */
  function compatUrlEditable(preset: string) {
    return preset === 'custom' || preset === 'ollama';
  }

  async function saveOpenaiCompat() {
    const preset = oaCompatPresets.find((p) => p.id === oaCompatPreset);
    const body: Record<string, unknown> = { openai_compat_preset: oaCompatPreset };
    if (compatUrlEditable(oaCompatPreset)) {
      // Persist typed URL; empty ollama → fall back to preset default at resolve time.
      body.openai_base_url = oaBaseUrl.trim();
    } else {
      // Cloud presets: always use catalog default (clear override).
      body.openai_base_url = '';
      oaBaseUrl = preset?.base_url || '';
    }
    openaiModelsMsg = 'Saving endpoint…';
    try {
      await apiPost('/anthropic/prefs', body);
      await loadOpenAI();
      openaiModelsMsg = 'Saved. Endpoint applies on the next AI call.';
    } catch (err) {
      openaiModelsMsg = err instanceof Error ? err.message : 'Save failed';
    }
  }

  function onCompatPresetChange() {
    const preset = oaCompatPresets.find((p) => p.id === oaCompatPreset);
    if (!compatUrlEditable(oaCompatPreset)) {
      oaBaseUrl = preset?.base_url || '';
    } else if (!oaBaseUrl.trim() && preset?.base_url) {
      oaBaseUrl = preset.base_url;
    }
    void saveOpenaiCompat();
  }

  function sourceLabel(source: string | undefined, vendor: string, err?: string) {
    const map: Record<string, string> = {
      live: `Live list from ${vendor}.`,
      cache: 'Live list (cached).',
      fallback_no_key: 'No API key saved — showing fallback model list.',
      fallback_no_sdk: `${vendor} SDK not in this image — showing fallback list.`,
      fallback_fetch_failed: `Couldn't reach ${vendor} — showing fallback. ${err || ''}`,
      fallback_empty: `${vendor} returned an empty list — showing fallback.`,
    };
    return map[source || ''] || `Source: ${source || 'unknown'}.`;
  }

  function anthropicAdvisorOptions(): { id: string; label: string }[] {
    const opts: { id: string; label: string }[] = [];
    const seen: Record<string, true> = {};
    for (const m of anthropicModels) {
      if (!seen[m.id]) {
        seen[m.id] = true;
        opts.push({ id: m.id, label: m.display_name || m.id });
      }
      if (m.supports_1m) {
        const id1m = `${m.id}${ANTHROPIC_1M_SUFFIX}`;
        if (!seen[id1m]) {
          seen[id1m] = true;
          opts.push({ id: id1m, label: `${m.display_name || m.id} (1M context)` });
        }
      }
    }
    if (akAdvisorModel && !seen[akAdvisorModel]) {
      opts.push({ id: akAdvisorModel, label: `${akAdvisorModel} (saved)` });
    }
    return opts;
  }

  function modelOptions(models: AiModel[], current: string) {
    const opts = models.map((m) => ({ id: m.id, label: m.display_name || m.id }));
    if (current && !opts.some((o) => o.id === current)) {
      opts.push({ id: current, label: `${current} (saved)` });
    }
    return opts;
  }

  async function saveAiProvider() {
    ui.busy = true;
    aiMsg = '';
    try {
      await apiPost('/ai/provider', { provider: aiProvider });
      aiMsg = 'Provider updated.';
    } catch (err) {
      aiMsg = err instanceof Error ? err.message : 'Failed';
    } finally {
      ui.busy = false;
    }
  }

  async function saveAnthropicKey(e: SubmitEvent) {
    e.preventDefault();
    const key = anthropicKey.trim();
    if (!key) return;
    ui.busy = true;
    anthropicMsg = 'Validating with Anthropic…';
    try {
      await apiPost('/anthropic/key', { api_key: key });
      anthropicKey = '';
      anthropicMsg = 'Saved. Test call succeeded.';
      await loadAnthropic();
    } catch (err) {
      anthropicMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      ui.busy = false;
    }
  }

  async function clearAnthropicKey() {
    if (!confirm('Forget the saved Anthropic API key?')) return;
    ui.busy = true;
    try {
      await api('/anthropic/key', { method: 'DELETE' });
      anthropicMsg = 'Forgotten.';
      await loadAnthropic();
    } catch (err) {
      anthropicMsg = err instanceof Error ? err.message : 'Clear failed';
    } finally {
      ui.busy = false;
    }
  }

  async function saveAiPrefs(body: Record<string, unknown>, label: string, target: 'ak' | 'oa') {
    const setMsg = (m: string) => {
      if (target === 'ak') anthropicModelsMsg = m;
      else openaiModelsMsg = m;
    };
    setMsg(`Saving ${label}…`);
    try {
      await apiPost('/anthropic/prefs', body);
      setMsg(`Saved. ${label} applies on the next advisor/narrator call.`);
    } catch (err) {
      setMsg(err instanceof Error ? err.message : 'Save failed');
    }
  }

  function onAkAdvisorChange() {
    const raw = akAdvisorModel;
    const has1m = raw.endsWith(ANTHROPIC_1M_SUFFIX);
    const model = has1m ? raw.slice(0, -ANTHROPIC_1M_SUFFIX.length) : raw;
    saveAiPrefs(
      { advisor_model: model, advisor_1m_context: has1m },
      `advisor model${has1m ? ' (1M)' : ''}`,
      'ak',
    );
  }

  async function saveOpenAIKey(e: SubmitEvent) {
    e.preventDefault();
    const key = openaiKey.trim();
    if (!key) return;
    ui.busy = true;
    openaiMsg = 'Validating with endpoint…';
    try {
      await apiPost('/openai/key', { api_key: key });
      openaiKey = '';
      openaiMsg = 'Saved. Test call succeeded.';
      await loadOpenAI();
    } catch (err) {
      openaiMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      ui.busy = false;
    }
  }

  async function clearOpenAIKey() {
    if (!confirm('Forget the saved OpenAI API key?')) return;
    ui.busy = true;
    try {
      await api('/openai/key', { method: 'DELETE' });
      openaiMsg = 'Forgotten.';
      await loadOpenAI();
    } catch (err) {
      openaiMsg = err instanceof Error ? err.message : 'Clear failed';
    } finally {
      ui.busy = false;
    }
  }

  /** Initial loads, previously in SettingsTab's onMount. */
  function load() {
    loadAiProvider();
    loadAnthropic();
    loadOpenAI();
  }

  return {
    get aiProvider() {
      return aiProvider;
    },
    set aiProvider(v) {
      aiProvider = v;
    },
    get aiMsg() {
      return aiMsg;
    },
    set aiMsg(v) {
      aiMsg = v;
    },
    get anthropicLine() {
      return anthropicLine;
    },
    set anthropicLine(v) {
      anthropicLine = v;
    },
    get anthropicChip() {
      return anthropicChip;
    },
    set anthropicChip(v) {
      anthropicChip = v;
    },
    get anthropicKey() {
      return anthropicKey;
    },
    set anthropicKey(v) {
      anthropicKey = v;
    },
    get anthropicMsg() {
      return anthropicMsg;
    },
    set anthropicMsg(v) {
      anthropicMsg = v;
    },
    get anthropicModels() {
      return anthropicModels;
    },
    set anthropicModels(v) {
      anthropicModels = v;
    },
    get anthropicModelsMsg() {
      return anthropicModelsMsg;
    },
    set anthropicModelsMsg(v) {
      anthropicModelsMsg = v;
    },
    get akAdvisorModel() {
      return akAdvisorModel;
    },
    set akAdvisorModel(v) {
      akAdvisorModel = v;
    },
    get akNarratorModel() {
      return akNarratorModel;
    },
    set akNarratorModel(v) {
      akNarratorModel = v;
    },
    get akAdvisorEffort() {
      return akAdvisorEffort;
    },
    set akAdvisorEffort(v) {
      akAdvisorEffort = v;
    },
    get openaiLine() {
      return openaiLine;
    },
    set openaiLine(v) {
      openaiLine = v;
    },
    get openaiChip() {
      return openaiChip;
    },
    set openaiChip(v) {
      openaiChip = v;
    },
    get openaiKey() {
      return openaiKey;
    },
    set openaiKey(v) {
      openaiKey = v;
    },
    get openaiMsg() {
      return openaiMsg;
    },
    set openaiMsg(v) {
      openaiMsg = v;
    },
    get openaiModels() {
      return openaiModels;
    },
    set openaiModels(v) {
      openaiModels = v;
    },
    get openaiModelsMsg() {
      return openaiModelsMsg;
    },
    set openaiModelsMsg(v) {
      openaiModelsMsg = v;
    },
    get oaAdvisorModel() {
      return oaAdvisorModel;
    },
    set oaAdvisorModel(v) {
      oaAdvisorModel = v;
    },
    get oaNarratorModel() {
      return oaNarratorModel;
    },
    set oaNarratorModel(v) {
      oaNarratorModel = v;
    },
    get oaAdvisorEffort() {
      return oaAdvisorEffort;
    },
    set oaAdvisorEffort(v) {
      oaAdvisorEffort = v;
    },
    get oaCompatPresets() {
      return oaCompatPresets;
    },
    set oaCompatPresets(v) {
      oaCompatPresets = v;
    },
    get oaCompatPreset() {
      return oaCompatPreset;
    },
    set oaCompatPreset(v) {
      oaCompatPreset = v;
    },
    get oaBaseUrl() {
      return oaBaseUrl;
    },
    set oaBaseUrl(v) {
      oaBaseUrl = v;
    },
    get oaResolvedBaseUrl() {
      return oaResolvedBaseUrl;
    },
    set oaResolvedBaseUrl(v) {
      oaResolvedBaseUrl = v;
    },
    get busy() {
      return ui.busy;
    },
    isCollapsed: ui.isCollapsed,
    toggleCollapse: ui.toggleCollapse,
    loadAiProvider,
    loadAnthropic,
    loadOpenAI,
    compatUrlEditable,
    saveOpenaiCompat,
    onCompatPresetChange,
    sourceLabel,
    anthropicAdvisorOptions,
    modelOptions,
    saveAiProvider,
    saveAnthropicKey,
    clearAnthropicKey,
    saveAiPrefs,
    onAkAdvisorChange,
    saveOpenAIKey,
    clearOpenAIKey,
    load,
  };
}

export type Intelligence = ReturnType<typeof createIntelligence>;
