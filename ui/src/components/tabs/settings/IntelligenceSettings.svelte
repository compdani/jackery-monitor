<script lang="ts">
  import type { Intelligence } from './intelligence.svelte';

  let { ai }: { ai: Intelligence } = $props();
</script>

<section
  class="card device-card collapsible"
  class:collapsed={ai.isCollapsed('ai-provider')}
  data-settings-collapse-key="ai-provider"
>
  <div
    class="card-header collapsible-header"
    role="button"
    tabindex="0"
    onclick={() => ai.toggleCollapse('ai-provider')}
    onkeydown={(e) => e.key === 'Enter' && ai.toggleCollapse('ai-provider')}
  >
    <h2>AI provider</h2>
    {#if ai.aiMsg}<span class="hint">{ai.aiMsg}</span>{/if}
    <span class="collapsible-chevron" aria-hidden="true">▾</span>
  </div>
  {#if !ai.isCollapsed('ai-provider')}
    <div class="settings-row">
      <label class="settings-label" for="ai-provider-select">
        <span class="settings-label-text">Active provider</span>
        <span class="settings-hint"
          >Anthropic (Claude) or OpenAI-compatible (OpenAI, OpenRouter, Groq, Ollama, custom). Uses
          whichever is selected and has a saved key.</span
        >
      </label>
      <div class="settings-control">
        <select id="ai-provider-select" class="device-select" bind:value={ai.aiProvider}>
          <option value="anthropic">Anthropic (Claude)</option>
          <option value="openai">OpenAI-compatible</option>
        </select>
        <button class="btn btn-primary" type="button" disabled={ai.busy} onclick={ai.saveAiProvider}>
          Save
        </button>
      </div>
    </div>
  {/if}
</section>

<section
  class="card device-card collapsible"
  class:collapsed={ai.isCollapsed('anthropic')}
  data-settings-collapse-key="anthropic"
>
  <div
    class="card-header collapsible-header"
    role="button"
    tabindex="0"
    onclick={() => ai.toggleCollapse('anthropic')}
    onkeydown={(e) => e.key === 'Enter' && ai.toggleCollapse('anthropic')}
  >
    <h2>Anthropic API key</h2>
    <span class="hint">{ai.anthropicChip}</span>
    <span class="collapsible-chevron" aria-hidden="true">▾</span>
  </div>
  {#if !ai.isCollapsed('anthropic')}
    <p class="hint" style="margin:6px 0 12px">
      Optional. Powers the advisor + narration when Anthropic is the active provider. Stored
      encrypted; never sent except to api.anthropic.com.
    </p>
    <p class="hint" style="margin:6px 0 12px">{ai.anthropicLine}</p>
    <form
      style="display:flex; gap:8px; align-items:center; flex-wrap:wrap"
      onsubmit={ai.saveAnthropicKey}
    >
      <input
        type="password"
        autocomplete="off"
        placeholder="sk-ant-…"
        class="device-select"
        style="min-width:280px; flex:1"
        bind:value={ai.anthropicKey}
      />
      <button class="btn btn-primary" type="submit" disabled={ai.busy}>Save & test</button>
      <button class="btn btn-ghost" type="button" disabled={ai.busy} onclick={ai.clearAnthropicKey}>
        Forget
      </button>
    </form>
    {#if ai.anthropicMsg}<p class="hint" role="status">{ai.anthropicMsg}</p>{/if}

    <div style="margin-top:18px">
      <h3 style="margin:0 0 6px; font-size:13px; color:var(--text-dim); font-weight:500">
        Model selection
      </h3>
      <div class="settings-row">
        <label class="settings-label" for="ak-advisor-model">
          <span class="settings-label-text">Advisor model</span>
        </label>
        <div class="settings-control">
          <select
            id="ak-advisor-model"
            class="device-select"
            bind:value={ai.akAdvisorModel}
            onchange={ai.onAkAdvisorChange}
            disabled={!ai.anthropicModels.length && !ai.akAdvisorModel}
          >
            {#each ai.anthropicAdvisorOptions() as o (o.id)}
              <option value={o.id}>{o.label}</option>
            {/each}
          </select>
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="ak-advisor-effort">
          <span class="settings-label-text">Thinking effort</span>
        </label>
        <div class="settings-control">
          <select
            id="ak-advisor-effort"
            class="device-select"
            bind:value={ai.akAdvisorEffort}
            onchange={() =>
              ai.saveAiPrefs({ advisor_thinking_effort: ai.akAdvisorEffort }, 'thinking effort', 'ak')}
          >
            <option value="low">Low</option>
            <option value="medium">Medium</option>
            <option value="high">High</option>
          </select>
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="ak-narrator-model">
          <span class="settings-label-text">Narrator model</span>
        </label>
        <div class="settings-control">
          <select
            id="ak-narrator-model"
            class="device-select"
            bind:value={ai.akNarratorModel}
            onchange={() =>
              ai.saveAiPrefs({ narrator_model: ai.akNarratorModel }, 'narrator model', 'ak')}
            disabled={!ai.anthropicModels.length && !ai.akNarratorModel}
          >
            {#each ai.modelOptions(ai.anthropicModels, ai.akNarratorModel) as o (o.id)}
              <option value={o.id}>{o.label}</option>
            {/each}
          </select>
        </div>
      </div>
      {#if ai.anthropicModelsMsg}
        <div class="hint" style="margin-top:6px">{ai.anthropicModelsMsg}</div>
      {/if}
    </div>
  {/if}
</section>

<section
  class="card device-card collapsible"
  class:collapsed={ai.isCollapsed('openai')}
  data-settings-collapse-key="openai"
>
  <div
    class="card-header collapsible-header"
    role="button"
    tabindex="0"
    onclick={() => ai.toggleCollapse('openai')}
    onkeydown={(e) => e.key === 'Enter' && ai.toggleCollapse('openai')}
  >
    <h2>OpenAI-compatible</h2>
    <span class="hint">{ai.openaiChip}</span>
    <span class="collapsible-chevron" aria-hidden="true">▾</span>
  </div>
  {#if !ai.isCollapsed('openai')}
    <p class="hint" style="margin:6px 0 12px">
      Optional. Powers the advisor, narration, and AI Assistant when OpenAI-compatible is the
      active provider. Stored encrypted; sent only to the Base URL you configure.
    </p>
    <p class="hint" style="margin:6px 0 12px">{ai.openaiLine}</p>

    <div class="settings-row">
      <label class="settings-label" for="oa-compat-preset">
        <span class="settings-label-text">Endpoint</span>
        <span class="settings-hint"
          >{ai.oaCompatPresets.find((p) => p.id === ai.oaCompatPreset)?.hint ||
            'OpenAI Chat Completions–compatible API'}</span
        >
      </label>
      <div class="settings-control">
        <select
          id="oa-compat-preset"
          class="device-select"
          bind:value={ai.oaCompatPreset}
          onchange={ai.onCompatPresetChange}
        >
          {#each ai.oaCompatPresets as p (p.id)}
            <option value={p.id}>{p.label}</option>
          {:else}
            <option value="openai">OpenAI</option>
            <option value="openrouter">OpenRouter</option>
            <option value="groq">Groq</option>
            <option value="ollama">Ollama</option>
            <option value="custom">Custom</option>
          {/each}
        </select>
      </div>
    </div>
    <div class="settings-row">
      <label class="settings-label" for="oa-base-url">
        <span class="settings-label-text">Base URL</span>
        <span class="settings-hint"
          >Must end with <code>/v1</code> for most gateways. Leave blank for official OpenAI.
          {#if ai.oaResolvedBaseUrl && ai.oaCompatPreset !== 'custom'}
            Resolved: {ai.oaResolvedBaseUrl}
          {/if}
        </span>
      </label>
      <div class="settings-control" style="display:flex; gap:8px; flex-wrap:wrap; align-items:center">
        <input
          id="oa-base-url"
          type="url"
          class="device-select"
          style="min-width:280px; flex:1"
          placeholder={ai.oaCompatPreset === 'openai'
            ? '(default api.openai.com/v1)'
            : 'https://…/v1'}
          bind:value={ai.oaBaseUrl}
          disabled={!ai.compatUrlEditable(ai.oaCompatPreset)}
          onchange={() => {
            if (ai.compatUrlEditable(ai.oaCompatPreset)) void ai.saveOpenaiCompat();
          }}
        />
        {#if ai.compatUrlEditable(ai.oaCompatPreset)}
          <button class="btn btn-ghost" type="button" disabled={ai.busy} onclick={ai.saveOpenaiCompat}>
            Save URL
          </button>
        {/if}
      </div>
    </div>

    <form
      style="display:flex; gap:8px; align-items:center; flex-wrap:wrap; margin-top:8px"
      onsubmit={ai.saveOpenAIKey}
    >
      <input
        type="password"
        autocomplete="off"
        placeholder={ai.oaCompatPreset === 'openrouter'
          ? 'sk-or-…'
          : ai.oaCompatPreset === 'groq'
            ? 'gsk_…'
            : 'sk-…'}
        class="device-select"
        style="min-width:280px; flex:1"
        bind:value={ai.openaiKey}
      />
      <button class="btn btn-primary" type="submit" disabled={ai.busy}>Save & test</button>
      <button class="btn btn-ghost" type="button" disabled={ai.busy} onclick={ai.clearOpenAIKey}>
        Forget
      </button>
    </form>
    {#if ai.openaiMsg}<p class="hint" role="status">{ai.openaiMsg}</p>{/if}

    <div style="margin-top:18px">
      <h3 style="margin:0 0 6px; font-size:13px; color:var(--text-dim); font-weight:500">
        Model selection
      </h3>
      <div class="settings-row">
        <label class="settings-label" for="oa-advisor-model">
          <span class="settings-label-text">Advisor model</span>
        </label>
        <div class="settings-control">
          <select
            id="oa-advisor-model"
            class="device-select"
            bind:value={ai.oaAdvisorModel}
            onchange={() =>
              ai.saveAiPrefs({ openai_advisor_model: ai.oaAdvisorModel }, 'OpenAI advisor model', 'oa')}
            disabled={!ai.openaiModels.length && !ai.oaAdvisorModel}
          >
            {#each ai.modelOptions(ai.openaiModels, ai.oaAdvisorModel) as o (o.id)}
              <option value={o.id}>{o.label}</option>
            {/each}
          </select>
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="oa-advisor-effort">
          <span class="settings-label-text">Reasoning effort</span>
        </label>
        <div class="settings-control">
          <select
            id="oa-advisor-effort"
            class="device-select"
            bind:value={ai.oaAdvisorEffort}
            onchange={() =>
              ai.saveAiPrefs(
                { openai_advisor_effort: ai.oaAdvisorEffort },
                'OpenAI reasoning effort',
                'oa',
              )}
          >
            <option value="low">Low</option>
            <option value="medium">Medium</option>
            <option value="high">High</option>
          </select>
        </div>
      </div>
      <div class="settings-row">
        <label class="settings-label" for="oa-narrator-model">
          <span class="settings-label-text">Narrator model</span>
        </label>
        <div class="settings-control">
          <select
            id="oa-narrator-model"
            class="device-select"
            bind:value={ai.oaNarratorModel}
            onchange={() =>
              ai.saveAiPrefs(
                { openai_narrator_model: ai.oaNarratorModel },
                'OpenAI narrator model',
                'oa',
              )}
            disabled={!ai.openaiModels.length && !ai.oaNarratorModel}
          >
            {#each ai.modelOptions(ai.openaiModels, ai.oaNarratorModel) as o (o.id)}
              <option value={o.id}>{o.label}</option>
            {/each}
          </select>
        </div>
      </div>
      {#if ai.openaiModelsMsg}
        <div class="hint" style="margin-top:6px">{ai.openaiModelsMsg}</div>
      {/if}
    </div>
  {/if}
</section>
