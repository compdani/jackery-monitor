<script lang="ts">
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
      <div class="settings-control" style="display:flex; gap:8px; align-items:center; flex-wrap:wrap">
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
        <div class="table-scroll" style="max-height:280px">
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
        <div class="table-scroll" style="max-height:240px; margin-bottom:10px">
          <table class="data-table">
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
                    <input class="forecast-input lw-field" type="text" bind:value={w.label} style="width:100px" />
                  </td>
                  <td><input class="forecast-input lw-field" type="time" bind:value={w.start} /></td>
                  <td><input class="forecast-input lw-field" type="time" bind:value={w.end} /></td>
                  <td>
                    <input
                      class="forecast-input lw-field"
                      type="number"
                      min="0"
                      bind:value={w.watts}
                      style="width:72px"
                    />
                  </td>
                  <td><span class="hint">{eventBadge(w)}</span></td>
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
            <input
              class="forecast-input"
              type="text"
              placeholder="Label"
              bind:value={draftLabel}
              style="min-width:8em"
            />
            <input class="forecast-input" type="time" bind:value={draftStart} aria-label="Start" />
            <input class="forecast-input" type="time" bind:value={draftEnd} aria-label="End" />
            <input
              class="forecast-input"
              type="number"
              min="0"
              bind:value={draftWatts}
              aria-label="Watts"
              style="width:5.5em"
            />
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
