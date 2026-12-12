<script lang="ts">
  import { scrollFade } from '$lib/actions/scrollFade';
  import { onMount } from 'svelte';
  import { api, apiPost } from '$lib/api';
  import { live } from '$lib/stores/live.svelte';
  import { KEYS, getString, setString } from '$lib/prefs';
  import { deviceQ } from './deviceQuery';
  import {
    buildLearnedRows,
    eventBadge,
    eventsForDate,
    localDateStr,
    newWindowId,
    normalizeWindows,
    padHour,
    parseLocalDate,
    weekStrip,
  } from './schedule';
  import { WEEKDAY_LABELS, type LearnedHourRow, type LearnedSample, type LoadWindow } from './types';

  type Props = {
    busy?: boolean;
    /** Called after the schedule is saved so the forecast can reload. */
    onchanged: () => Promise<void>;
  };
  let { busy = $bindable(false), onchanged }: Props = $props();

  let loadCollapsed = $state(getString(KEYS.forecastLoadCollapse) !== '0');
  let loadMode = $state<'historical' | 'scheduled'>('scheduled');
  let loadWindows = $state<LoadWindow[]>([]);
  let learnedRows = $state.raw<LearnedHourRow[]>([]);
  let sleepStart = $state('00:00');
  let sleepEnd = $state('06:00');
  let scheduleMsg = $state('');
  let calFocusDate = $state(localDateStr(new Date()));
  let draftKind = $state<'once' | 'weekly'>('once');
  let draftLabel = $state('');
  let draftStart = $state('18:00');
  let draftEnd = $state('22:00');
  let draftWatts = $state(800);
  let draftWeekdays = $state<number[]>([0, 1, 2, 3, 4]);

  const loadSummary = $derived.by(() => {
    const mode = loadMode === 'scheduled' ? 'Calendar' : 'Historical';
    const sleep = sleepStart && sleepEnd ? ` · sleep ${sleepStart}–${sleepEnd}` : '';
    const n = loadWindows.length;
    const win = n ? ` · ${n} event${n === 1 ? '' : 's'}` : '';
    return mode + win + sleep;
  });
  const calWeekDays = $derived.by(() => weekStrip(calFocusDate));
  const dayEvents = $derived.by(() => eventsForDate(loadWindows, calFocusDate));

  async function loadSchedule() {
    try {
      const j = await api<{
        mode?: string;
        sleep_start?: string | null;
        sleep_end?: string | null;
        windows?: LoadWindow[];
        learned_profile?: LearnedSample[];
      }>(`/forecast/load_schedule${deviceQ()}`);
      loadMode = j.mode === 'historical' ? 'historical' : 'scheduled';
      sleepStart = j.sleep_start || '00:00';
      sleepEnd = j.sleep_end || '06:00';
      loadWindows = normalizeWindows(j.windows);
      learnedRows = buildLearnedRows(j.learned_profile);
    } catch (err) {
      scheduleMsg = err instanceof Error ? err.message : 'Schedule load failed';
    }
  }

  function toggleDraftWeekday(d: number) {
    if (draftWeekdays.includes(d)) {
      if (draftWeekdays.length <= 1) return;
      draftWeekdays = draftWeekdays.filter((x) => x !== d);
    } else {
      draftWeekdays = [...draftWeekdays, d].sort((a, b) => a - b);
    }
  }

  function shiftCalWeek(delta: number) {
    const d = parseLocalDate(calFocusDate);
    d.setDate(d.getDate() + delta * 7);
    calFocusDate = localDateStr(d);
  }

  function toggleLoadCollapsed() {
    loadCollapsed = !loadCollapsed;
    setString(KEYS.forecastLoadCollapse, loadCollapsed ? '1' : '0');
  }

  function addWindow() {
    const kind = draftKind;
    loadWindows.push({
      id: newWindowId(),
      label: draftLabel.trim(),
      start: draftStart || '18:00',
      end: draftEnd || '22:00',
      watts: Number(draftWatts) || 0,
      kind,
      date: kind === 'once' ? calFocusDate : null,
      weekdays: kind === 'weekly' ? [...draftWeekdays] : null,
    });
    draftLabel = '';
    scheduleMsg = 'Event added — Save load settings to persist.';
  }

  function removeWindow(i: number) {
    loadWindows.splice(i, 1);
  }

  async function copyLearned() {
    const sn = live.activeDeviceSn();
    if (!sn) {
      scheduleMsg = 'No device selected';
      return;
    }
    busy = true;
    scheduleMsg = 'Copying…';
    try {
      await apiPost('/forecast/load_schedule?copy_learned=1', {
        device_sn: sn,
        mode: 'scheduled',
        sleep_start: sleepStart || null,
        sleep_end: sleepEnd || null,
      });
      await loadSchedule();
      loadMode = 'scheduled';
      scheduleMsg = 'Copied learned hours into the calendar.';
      await onchanged();
    } catch (err) {
      scheduleMsg = err instanceof Error ? err.message : 'Copy failed';
    } finally {
      busy = false;
    }
  }

  async function saveSchedule() {
    const sn = live.activeDeviceSn();
    if (!sn) {
      scheduleMsg = 'No device selected';
      return;
    }
    busy = true;
    scheduleMsg = 'Saving…';
    try {
      await apiPost('/forecast/load_schedule', {
        device_sn: sn,
        mode: loadMode,
        sleep_start: sleepStart || null,
        sleep_end: sleepEnd || null,
        windows: loadWindows,
      });
      scheduleMsg = 'Saved';
      await onchanged();
    } catch (err) {
      scheduleMsg = err instanceof Error ? err.message : 'Save failed';
    } finally {
      busy = false;
    }
  }

  onMount(() => {
    void loadSchedule();
    return live.onDeviceChange(() => void loadSchedule());
  });
</script>

<section class="card collapsible" class:collapsed={loadCollapsed} id="forecast-load">
  <div
    class="card-header collapsible-header"
    role="button"
    tabindex="0"
    aria-expanded={!loadCollapsed}
    aria-controls="forecast-load-body"
    onclick={toggleLoadCollapsed}
    onkeydown={(e) => {
      if (e.key === 'Enter' || e.key === ' ') {
        e.preventDefault();
        toggleLoadCollapsed();
      }
    }}
  >
    <h2>Expected load</h2>
    <span class="hint">{loadSummary}</span>
    <span class="collapsible-chevron" aria-hidden="true">▾</span>
  </div>
  <div id="forecast-load-body">
    <div class="forecast-config-actions" style="margin-top:0">
      <div class="range-picker" role="tablist" aria-label="Load source">
        <button
          type="button"
          class="lmode-btn"
          class:on={loadMode === 'scheduled'}
          onclick={() => (loadMode = 'scheduled')}
        >
          Calendar
        </button>
        <button
          type="button"
          class="lmode-btn"
          class:on={loadMode === 'historical'}
          onclick={() => (loadMode = 'historical')}
        >
          Historical
        </button>
      </div>
    </div>
    <p class="hint" style="margin:8px 0 12px">
      {#if loadMode === 'scheduled'}
        Calendar mode: only scheduled events draw power — hours with no event are
        <strong>0 W</strong> (inverter off). Add one-off dates or weekly repeats below.
        Sleep zeros inverter idle even when a calendar event has watts.
      {:else}
        Historical uses the learned 14-day hour × weekday/weekend table.
        Sleep zeros inverter idle even when a calendar event has watts.
      {/if}
    </p>
    <div class="settings-row">
      <label class="settings-label" for="load-sleep-start">
        <span class="settings-label-text">Sleep window</span>
        <span class="settings-hint">
          Local time. Sleep zeros idle even when a calendar event has watts.
        </span>
      </label>
      <div class="settings-control sleep-window">
        <input id="load-sleep-start" class="forecast-input" type="time" bind:value={sleepStart} />
        <span class="hint">to</span>
        <input
          id="load-sleep-end"
          class="forecast-input"
          type="time"
          bind:value={sleepEnd}
          aria-label="Sleep end"
        />
      </div>
    </div>

    {#if loadMode === 'historical'}
      <div id="load-learned-wrap">
        <h3 class="settings-label-text" style="margin:12px 0 6px">Learned from history</h3>
        <div {@attach scrollFade} class="table-scroll" style="max-height:280px">
          <table class="data-table">
            <thead>
              <tr>
                <th>Hour</th>
                <th>Weekday W</th>
                <th>Weekend W</th>
              </tr>
            </thead>
            <tbody>
              {#each learnedRows as r (r.hour)}
                <tr>
                  <td>{padHour(r.hour)}</td>
                  <td>{r.weekday}</td>
                  <td>{r.weekend}</td>
                </tr>
              {:else}
                <tr>
                  <td colspan="3">No learned profile yet — keep the monitor running.</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        <button
          class="btn btn-ghost btn-small"
          type="button"
          disabled={busy}
          onclick={copyLearned}
          style="margin-top:8px"
        >
          Copy learned profile into calendar
        </button>
      </div>
    {:else}
      <div id="load-calendar-wrap" class="load-calendar">
        <div class="load-cal-nav">
          <button class="btn btn-ghost btn-tiny" type="button" onclick={() => shiftCalWeek(-1)}>‹</button>
          <span class="settings-label-text">Week of {calWeekDays[0]?.date}</span>
          <button class="btn btn-ghost btn-tiny" type="button" onclick={() => shiftCalWeek(1)}>›</button>
          <button
            class="btn btn-ghost btn-tiny"
            type="button"
            onclick={() => (calFocusDate = localDateStr(new Date()))}
          >
            Today
          </button>
        </div>
        <div class="load-cal-strip" role="tablist" aria-label="Week days">
          {#each calWeekDays as d (d.date)}
            <button
              type="button"
              class="load-cal-day"
              class:on={calFocusDate === d.date}
              onclick={() => (calFocusDate = d.date)}
            >
              <span class="lcd-dow">{d.dow}</span>
              <span class="lcd-num">{d.label}</span>
            </button>
          {/each}
        </div>

        <h3 class="settings-label-text" style="margin:14px 0 6px">
          Events on {calFocusDate}
        </h3>
        <div {@attach scrollFade} class="table-scroll events-scroll" style="max-height:420px; margin-bottom:10px">
          <table class="data-table events-table">
            <thead>
              <tr>
                <th>Label</th>
                <th>Start</th>
                <th>End</th>
                <th>W</th>
                <th>When</th>
                <th></th>
              </tr>
            </thead>
            <tbody>
              {#each dayEvents as { w, i } (`${w.id}-${i}`)}
                <tr>
                  <td>
                    <input class="forecast-input lw-field" type="text" bind:value={w.label} style="width:180px" />
                  </td>
                  <td data-label="Start"><input class="forecast-input lw-field" type="time" bind:value={w.start} /></td>
                  <td data-label="End"><input class="forecast-input lw-field" type="time" bind:value={w.end} /></td>
                  <td data-label="Watts">
                    <input
                      class="forecast-input lw-field"
                      type="number"
                      min="0"
                      bind:value={w.watts}
                      style="width:72px"
                    />
                  </td>
                  <td>
                    {#if w.kind === 'weekly'}
                      <span class="ev-days" aria-label="Repeats {eventBadge(w)}">
                        {#each WEEKDAY_LABELS as lab, d (lab)}
                          <span class:on={(w.weekdays || []).includes(d)} aria-hidden="true" title={lab}>{lab[0]}</span>
                        {/each}
                      </span>
                    {:else}
                      <span class="hint">{eventBadge(w)}</span>
                    {/if}
                  </td>
                  <td>
                    <button class="btn btn-ghost btn-tiny" type="button" onclick={() => removeWindow(i)}>
                      ×
                    </button>
                  </td>
                </tr>
              {:else}
                <tr>
                  <td colspan="6">No events this day — add one below.</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>

        <h3 class="settings-label-text" style="margin:8px 0 6px">Add event</h3>
        <div class="load-cal-draft">
          <div class="range-picker" role="tablist" aria-label="Event kind">
            <button
              type="button"
              class="lmode-btn"
              class:on={draftKind === 'once'}
              onclick={() => (draftKind = 'once')}
            >
              This date
            </button>
            <button
              type="button"
              class="lmode-btn"
              class:on={draftKind === 'weekly'}
              onclick={() => (draftKind = 'weekly')}
            >
              Repeats
            </button>
          </div>
          {#if draftKind === 'weekly'}
            <div class="load-weekday-chips" role="group" aria-label="Weekdays">
              {#each WEEKDAY_LABELS as lab, i (lab)}
                <button
                  type="button"
                  class="load-wd-chip"
                  class:on={draftWeekdays.includes(i)}
                  onclick={() => toggleDraftWeekday(i)}
                >
                  {lab}
                </button>
              {/each}
            </div>
          {:else}
            <p class="hint" style="margin:0">One-off on <strong>{calFocusDate}</strong></p>
          {/if}
          <div class="load-cal-draft-fields">
            <label class="auto-field wide">
              <span class="auto-label">Label</span>
              <input class="forecast-input" type="text" placeholder="e.g. Dishwasher" bind:value={draftLabel} />
            </label>
            <label class="auto-field">
              <span class="auto-label">Start</span>
              <input class="forecast-input" type="time" bind:value={draftStart} />
            </label>
            <label class="auto-field">
              <span class="auto-label">End</span>
              <input class="forecast-input" type="time" bind:value={draftEnd} />
            </label>
            <label class="auto-field">
              <span class="auto-label">Watts</span>
              <input class="forecast-input" type="number" min="0" bind:value={draftWatts} style="width:5.5em" />
            </label>
            <button class="btn btn-ghost" type="button" onclick={addWindow}>Add</button>
          </div>
        </div>

        {#if loadWindows.length}
          <p class="hint" style="margin-top:10px">
            {loadWindows.length} event{loadWindows.length === 1 ? '' : 's'} total in calendar
            ({loadWindows.filter((w) => w.kind === 'once').length} one-off ·
            {loadWindows.filter((w) => w.kind === 'weekly').length} weekly)
          </p>
        {/if}
      </div>
    {/if}

    <div class="forecast-config-actions">
      <button class="btn btn-primary" type="button" disabled={busy} onclick={saveSchedule}>
        Save load settings
      </button>
    </div>
    {#if scheduleMsg}
      <p class="hint" id="load-save-hint" role="status">{scheduleMsg}</p>
    {/if}
  </div>
</section>

<style>
  .settings-control.sleep-window {
    display: flex;
    flex-wrap: nowrap;
    gap: 8px;
    align-items: center;
  }
  .settings-control.sleep-window input.forecast-input {
    flex: 0 1 150px;
    padding-inline: 8px;
    font-size: 13px;
    width: auto;
    min-width: 0;
  }
  .ev-days { display: inline-flex; gap: 3px; }
  .ev-days span { width: 20px; height: 20px; display: grid; place-items: center; border-radius: 5px; font: 600 11px var(--font-sans); color: var(--text-mute); border: 1px solid var(--border-soft); }
  .ev-days .on { color: var(--pow-green); border-color: color-mix(in srgb, var(--pow-green) 50%, transparent); background: color-mix(in srgb, var(--pow-green) 14%, transparent); }
  .load-cal-draft-fields { align-items: flex-end; }
  /* Phones: label and remove, then the times, then watts and repeat days. */
  @media (max-width: 720px) {
    .events-table, .events-table tbody { display: block; }
    .events-table thead { display: none; }
    .events-table tr { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 8px; align-items: center; padding: 12px 0; border-bottom: 1px solid var(--border-soft); }
    .events-table tr:last-child { border-bottom: none; }
    .events-table tbody td { position: static; display: block; max-width: none; padding: 0; border: none; box-shadow: none; }
    .events-table tbody td[colspan] { grid-column: 1 / -1; }
    .events-table td:nth-child(1) { grid-area: 1 / 1 / 2 / -1; margin-right: 44px; }
    .events-table td:nth-child(6) { grid-area: 1 / 2; justify-self: end; }
    .events-table td:nth-child(5) { align-self: end; padding-bottom: 8px; white-space: normal; }
    .events-table td[data-label]::before { content: attr(data-label); display: block; margin-bottom: 4px; font: 500 11px var(--font-sans); color: var(--text-dim); }
    .load-cal-draft-fields { display: grid; grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); }
    .load-cal-draft-fields .wide { grid-column: 1 / -1; }
    .load-cal-draft-fields .btn { justify-self: start; padding: 10px 18px; }
    .load-cal-draft-fields input { width: 100% !important; min-width: 0 !important; padding: 8px; }
    .events-scroll { max-height: none !important; }
    .ev-days { gap: 2px; }
    .ev-days span { width: 18px; }
    .events-table input { width: 100% !important; min-width: 0 !important; font-size: 13px !important; padding: 8px 6px; }
  }
</style>
