# Energy storage plan: fast charts, one-month detail, permanent daily history

Status: **phases 1–3 running on the Pi; phase 4 written and checked on a copy of
the Pi's database, not yet deployed; phases 5–8 not started** (2026-12-13). The tables below describe the code before phase 1, plus
the reports and Tesla features merged since.

## Goals

1. Charts load from small numeric tables and never decode raw JSON.
2. Detailed data is kept for the current month plus the full month before it.
3. Before a month is deleted, each of its days is saved to a permanent daily
   summary, so history stays viewable.

## How retention works

A month is archived once **one full calendar month** has passed after it ends.
Months follow the configured local timezone.

| On this date | Full detail kept | Archived to daily |
|---|---|---|
| Dec 12, 2026 | Nov, Dec | Oct and older |
| Jan 1, 2027 | Dec, Jan | Nov |
| Mar 1, 2027 | Feb, Mar | Jan |

Detail ranges from **28 days** (on March 1) to about 62. Two features can look
back further than that: the 30-day view on March 1–2, and the optional 45-day
fits and AI queries. The daily summary therefore keeps hourly values, and those
features use them for the archived part.

| Table | What it holds | Size per month* | After archiving |
|---|---|---|---|
| `samples` | Every raw reading, as JSON | ~170 MB | Deleted |
| `battery_packs` | Every pack snapshot, as JSON | ~19 MB | Deleted, except each device's latest snapshot |
| `energy_minutes` | One numeric row per minute | ~5 MB | Deleted |
| `pack_minutes` (new) | Pack charge, one row per minute | not measured | Deleted |
| `predictions` | Hourly forecast snapshots | up to ~86,000 rows | Deleted |
| `automation_decisions`, solar-charge rows only | One decision every 30 s when on | up to ~86,000 rows | Deleted |
| `energy_daily` (new) | One row per device per day | ~30 rows | **Kept forever** |
| `energy_hours` (new) | One row per device per hour | ~720 rows | **Kept forever** |

Smart-charge decisions, automation rule history and rescue events share the
`automation_decisions` table and are **not** deleted.

\* One device, synthetic data, including indexes: a reading every 10 s and a
five-pack snapshot every 60 s. Live updates can arrive every 2–3 s, so real
`samples` may be several times larger.

**Measured on the Pi's database (December 13, 2026, 3.4 GB, four devices):** almost
all of it is `samples` (2.9 GB), and nearly all of that arrived since mid-November.
October and earlier hold only 74 MB of readings; November holds about 920 MB, mostly
from the Siseli inverter and the Delta, which save a reading every 6–10 seconds.
`predictions` is the next largest, at about 270 MB with indexes. The permanent
summaries take about 1 MB for three months.

## Review: everything that uses raw data

"Raw" means `samples` and `battery_packs`. `EnergyMinutes()` sounds like it reads
the minute table, but it rebuilds minutes from raw JSON on every call.

### Writers

| Where | Writes | Change |
|---|---|---|
| `server.go` `persistObservation` | `samples`, `battery_packs` on each new reading | Also write `pack_minutes`; ignore readings from archived months |
| `fleet_siseli.go:284` | Siseli portal solar (today and yesterday) | None; always recent |
| `energy.go` `CorrectOutput` | Corrected minutes back into `samples` | Reject archived dates with a clear error |
| `import.go` `ImportHistory` | Legacy `samples` and `battery_packs` | Skip archived months and report how many rows were skipped |

### Readers to move off raw data

| Where | Used for | Reads today | Change |
|---|---|---|---|
| `energy_history.go:108` | Energy chart | Whole range | SQL grouping on `energy_minutes`; archived hours from `energy_daily` |
| `status_details.go:33` | Live chart | 6 h | `energy_minutes` |
| `energy.go` `DecorateHistorySOCMulti` | Pack-weighted battery % | All packs in range | `pack_minutes` |
| `solar_charge.go:258` | Last full charge, every 30 s when solar-charge is on | Up to 366 days | `energy_minutes`, then `energy_daily` |
| `solar_charge.go:276` | Pack spread, every 30 s when solar-charge is on | **All pack history** | Latest snapshot only |
| `solar_charge.go:477` | Diverted today | Today | SQL sum |
| `packs.go:25` | Battery pack API | **All pack history** | Latest snapshot only |
| `advisor.go:161` | AI pack query | **All pack history** | Latest snapshot only |
| `advisor.go:82` | AI sample query | Up to 45 days | SQL grouping on `energy_minutes`; archived hours from `energy_daily` |
| `advisor.go:386` | AI 8-day totals | 8 days | SQL totals |
| `assistant_tools.go:133` | AI lifetime totals | **All samples** | `energy_daily` + `energy_minutes` |
| `assistant_tools.go:180` | AI daily energy | Up to 365 days | `energy_daily` + `energy_minutes` |
| `smart_live.go:368` | Charge decision details | Decision date to now | `energy_minutes`; say so if archived |
| `smart_live.go:430` | Smart-charge analytics | Up to 90 days | See [risk 6](#risks-this-plan-must-handle) |
| `advisor.go:135` | AI charge-decision query | Any age | See [risk 6](#risks-this-plan-must-handle) |
| `forecast_routes.go:528` | Pack diagnostics | 14 days | Leave; diagnostics only |

### Readers that can stay on raw data

All of these fit inside the 28-day minimum.

| Where | Why it can stay |
|---|---|
| `energy_rollups.go` `EnsureEnergyRollups` | Builds the minute table, so it needs raw data |
| `store.go` `Put`, `energy_neighbors.go` | Finds the readings either side of a new one |
| `predictions.go` `PredictionAccuracy` | 14 days, 77 ms in testing |
| `predictions.go` `BackfillDailyActuals` | 14 days |
| `smart_live.go:85` `energyInputs` | Last 10 minutes only; its longer history is covered below |
| `forecast_service.go:457`, `smart_live.go:91` | Fallback while the minute table is being built |
| `energy.go` `LatestPackCount` | Latest snapshot, which is always kept |

### Readers of predictions and solar-charge decisions

| Where | Reads today | Change |
|---|---|---|
| `predictions.go` `PredictionAccuracy` | 14 days | None |
| `smart_live.go` decision details | Was **all predictions** | Done: loads only the forecast made just before the decision. Still to do: say so if archived |
| `charge_controller.go` smart and solar history | Was **all decisions** | Done: filtered by controller and date in SQL |
| `rule_history.go` rule history | Was **all decisions** | Done: filtered by rule and date in SQL |
| `import.go` legacy import | n/a | Skip archived predictions and solar-charge decisions |

### Already using the minute table, but affected by deletion

These must add `energy_daily` for archived months **before** anything is deleted:

- `energy_totals.go`: lifetime totals and savings would drop. The 30-day total
  would also be short on March 1–2.
- `/api/energy/daily`: older days would disappear.
- `EnergyHourlyFromRollups`: supplies forecasts and parameter fits. The default
  14 days always fits, but 30- and 45-day lookbacks may not.
- `reports.go` `energyMonths`: the Monthly card covers 12 months (up to 36), so
  older months would become empty.
- `reports.go` `periodEnergy`: reports cover up to 3 years. A custom range can
  start mid-day, so it uses archived hours.
- `charge_entries.go` `chargeOverPeriod` and `detectTeslaOutput`: see
  [risk 10](#risks-this-plan-must-handle).
- `tesla_session.go` `teslaSessionStatus`: battery output for the last session,
  which may have ended long ago.

## New tables

### `energy_daily`: permanent, one row per device per local day

| Column | Purpose |
|---|---|
| `device_sn`, `day_start` | Unique key. Not `date`: moving to a timezone further west can give two partial days the same date |
| `date`, `timezone` | Local day and the timezone used |
| `input_wh`, `output_wh`, `solar_wh`, `ac_input_wh`, `solar_charge_diverted_wh`, `transfer_in_wh` | Unrounded energy totals |
| `peak_solar_w`, `peak_output_w` | Daily peaks |
| `min_soc`, `max_soc`, `avg_soc` | Main battery %; empty when there was no reading |
| `min_system_soc`, `max_system_soc` | Battery % including packs |
| `min_battery_temp_c`, `max_battery_temp_c` | Battery temperature range; empty when not reported |
| `error_codes` | Each distinct non-zero error code seen that day |
| `solar_coverage_s`, `minutes_recorded` | Shows how complete the day is |
| `high_output_min_w` | The Tesla detection threshold used |
| `archived_at`, `version` | When and how the row was made |

### `energy_hours`: permanent, one row per device per local hour

Built as a table instead of an `hourly` column, so one SQL query can join archived
hours to live minutes. Each row holds the six energy totals, coverage, peaks, the
lowest and highest battery %, averages with the number of minutes behind them, and
the output above the Tesla detection threshold.

**Why keep hours:** savings are calculated with your *current* rate plan, and
time-of-use rates change by hour. Daily totals alone couldn't be re-priced if you
edit your rates. It also fills the 30- and 45-day lookbacks, and allows an hourly
chart for old days. Daylight-saving days have 23 or 25 entries.

**Temperature and error codes** aren't in the minute table, so the archive step
reads them from `samples` before deleting. Only Jackery telemetry reports
`error_code` today. Months imported from the Python version never recorded
either, so those days stay empty.

### `pack_minutes`: one row per device per minute

`device_sn`, `ts`, `soc_sum`, `pack_count`. This is all the battery %
calculation needs. Backfilled in chunks from `battery_packs`.

### `energy_archived_until:<serial>`: a settings record

The cutoff for each device. Before it, use `energy_daily`; from it on, use
`energy_minutes`. Having one boundary prevents missed or double-counted days.

## Monthly cleanup job

Checked hourly, after the daily backup. For each device, oldest month first:

1. **Check it's safe.** Stop if the minute table is still building or has pending
   changes, or if there's no successful backup in the last 48 hours.
2. **Summarize and verify, in one transaction.** Write the daily rows, confirm
   their energy totals match the minute table, then move the cutoff. Temperature
   and error codes are read from `samples` in this step. Any mismatch
   rolls everything back and deletes nothing.
3. **Delete in small batches**, so live readings aren't blocked. If interrupted,
   the next run continues from the cutoff.
4. **Log the result:** month, days saved, rows deleted and any error.

Include devices that have data but are no longer on the account.

SQLite reuses freed space but doesn't shrink the file by itself. Offer a one-time
`VACUUM` after the first cleanup; it blocks writes and needs free disk space
roughly equal to the database size. Backups get smaller without it.

## Risks this plan must handle

1. **Rebuilds could erase history.** `EnsureEnergyRollups` deletes each range and
   rebuilds it from `samples`. If the samples are gone, so are the minutes. It
   must never work before the cutoff, including after an `EnergyRollupVersion`
   change.
2. **Energy at the month boundary.** The first interval after the cutoff needs the
   reading before it. Keep raw readings for an extra `MaxEnergyGapSeconds`
   (about 90 minutes) before the cutoff.
3. **Offline devices re-adding old readings.** A device that has been offline for
   months keeps its old timestamp. Once that sample is deleted, the duplicate
   check no longer matches and it could be saved again. Ignore readings from
   before the cutoff.
4. **Pack count for offline devices.** Capacity depends on the latest snapshot, so
   always keep every row with that device's newest timestamp.
5. **Solar-charge balancing.** `balance_every_days` can be up to 365. Without
   older data, a full charge 65 days ago would look like "never" and start a
   balance charge early. Use `energy_daily.max_soc` for archived days.
6. **Older smart-charge decisions.** The 90-day analytics and the AI decision query
   need the battery % at each sunrise.
   Save the actual value on the decision before archiving and use it when the
   detail is gone.
7. **Timezone changes.** Archived days keep the timezone they were saved with.
   Moving the cutoff must not skip or repeat hours.
8. **Lookbacks that cross the cutoff.** Charts, 30-day totals and fits must join
   archived hours to live minutes without a gap or overlap. Archived data is
   hourly, so a range starting mid-hour can differ slightly from today's result.
9. **No undo except a backup.** With the default 30 daily backups, deleted detail
   can be restored for about 30 days. Restoring replaces the whole database, so
   newer data would be lost.
10. **Tesla charge log.** Each entry's solar/wall split is recalculated from minute
    data on every view. With the minutes gone, detected battery output becomes 0
    and old charging would be shown as all from the wall, at a cost. Save each
    entry's battery output before archiving its month and use the saved value
    afterwards. Changing the detection threshold then can't affect archived
    entries, and a new entry for archived dates needs a battery chosen by hand.
    *Built:* archived hours also keep the detected output, so new entries can still
    detect the battery.
11. **Automation counts in reports.** These count solar-charge decisions that
    switched the plug, so deleting every solar-charge row in phase 6 would lower
    the counts for old months. Keep the few rows that switched the plug and delete
    only the rest.

## Build order

Each phase can ship by itself. Nothing is deleted until phase 5.

### Phase 1: charts read the minute table
- Add an SQL history query and use it for the Energy and Live charts.
- Move the other `EnergyMinutes()` readers listed above.
- Show "Preparing history" when the API returns 202. The Energy chart currently
  shows an empty chart.
- **Done when** results match today's for raw, imported, Siseli portal, gap,
  correction and multi-timezone data. The prototype was only compared on regular
  raw readings.

### Phase 2: fast battery packs
- Add and backfill `pack_minutes`; use it for battery % on charts.
- Replace the three all-history reads with a latest-snapshot query.
- **Done when** the 30-day chart, packs included, takes under 150 ms on this Mac
  with the 10-second benchmark data. Also record the time on the Pi.

### Phase 3: charts never block live updates
- Serve the last result and refresh in the background when the cache expires.
- Move chart queries out of the live-update loop.
- **Done when** a deliberately slow chart query doesn't delay live readings.

### Phase 4: daily summaries, no deletion
- Add `energy_daily`, the cutoff, the archive step and its verification.
- Combine both tables in totals, savings, charts, fits, daily API and AI tools.
- Add a dry run that lists the months, row counts and totals it would archive.
- Add the cutoff guards for risks 1–3 and the fallbacks for risks 5, 6, 8 and 10.
- **Done when** lifetime, daily, monthly, savings, report and Tesla charge log
  numbers are the same before and after archiving on a copy of the real database.
- **Result (December 13, 2026):** archiving September–November on a copy changed 2 of
  97,830 values, both by rounding: one day's solar by 0.01 kWh and one report's
  minute count by 1. Deleting the old detail and then forcing a rebuild changed
  nothing further.
- The dry run is `jackery archive-energy`; `--apply` saves the summaries. Nothing
  runs it automatically until phase 5.

### Phase 5: turn on cleanup
- Review the dry run on the Pi, take a backup, then enable deletion.
- **Done when** one month is archived and deleted, totals are unchanged, and a
  forced rebuild leaves archived history intact.

### Phase 6: clean up predictions and solar-charge decisions
- The three all-history reads already use filtered queries.
- Handle the report counts (risk 11).
- Delete both using the same cutoff and batches as phase 5.
- **Done when** old rows are gone, and forecast accuracy, smart-charge history and
  rule history are unchanged.

### Phase 7: view history
- Add **1 year** and **All** ranges to the Energy tab, using daily bars.
- Group the daily table by month with monthly totals; keep CSV export.
- Raise the 365-day limit in `energy_history.go`, `realtime_data.go` and
  `realtimeTransport.js` together.
- Add the same ranges to the mobile app.

### Phase 8: remaining speedups
- Load Energy data without waiting for the full status; remove the duplicate login
  check.
- Compress web files and cache the hashed ones long term.
- Calculate the four totals windows in one pass.

## Tests to add

- Month boundaries: year end, leap February, both daylight-saving changes, and
  timezones with half-hour offsets.
- On March 1, in leap and non-leap years: the 30-day chart, 30-day totals and a
  45-day fit still cover their full range.
- Interruption after summarizing, and halfway through deleting; then run twice.
- Verification mismatch, missing backup, and a minute table still being built:
  nothing is deleted.
- Forced rebuild, output correction, legacy re-import and an offline device's old
  reading, all before the cutoff.
- Temperature range and error codes match the raw readings, including days that
  never reported them.
- Prediction and solar-charge cleanup leaves smart-charge, rule and rescue rows alone.
- A rate-plan change re-prices archived days correctly.
- Days with no readings or no battery % stay empty rather than becoming 0.

## Decisions made (2026-12-12)

1. **Retention:** keep the current month and the month before it in full.
   Summarize and delete anything older.
2. **Minute data:** deleted with the raw data. Daily summaries keep hourly values.
3. **Extra daily fields:** save the battery temperature range and error codes.
   AC voltage and other raw-only fields are not kept.
4. **Other growing tables:** clean up forecast predictions and solar-charge
   decisions with the same retention, as a follow-up in phase 6.
