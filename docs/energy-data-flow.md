# Dashboard energy data flow

Raw observations and imported minute aggregates remain in `samples`. Siseli
reported production is stored there with a stable device/interval key and
`_energy_kind=portal_solar`. Repeating a request replaces that interval; a downward
revision does not add energy a second time. Reported solar overrides estimated
solar only; consumption and grid energy remain independent.

The portal only knows the inverter's own panels. A linked EcoFlow's PV is part of
the inverter's live `solar_input_w`, and each reading also carries it separately
as `additional_solar_w` (left out while it is 0). In a reported half-hour, solar is
the portal value plus the integrated `additional_solar_w`. Thinning averages that
field like the other power fields, counting a missing value as 0.

To apply a calculation change to existing minutes without a "building" period,
a migration writes `energy_refresh:<serial>` ({cursor, until}). `EnergyLoop`
rebuilds one UTC day of it per pass with `RefreshEnergyRollups`, while reads keep
using the current minutes. Deleting `energy_ready:<serial>` instead sends every
caller that cannot answer "building" (forecast, advisor, solar charge, Live chart)
to raw readings until the rebuild finishes.

Those raw fallbacks go through `EnergyMinutesFallback`: it decodes raw readings
one UTC day at a time, and one caller at a time, so a multi-day lookback over a
5-second device never holds more than a day of decoded readings. Solar balance
evidence while building uses `LastRawSOCAtLeast`, which SQLite answers directly.

A Siseli inverter's charged energy (`input_wh`) is its solar production: the
portal's interval totals where reported, else the live solar estimate. Its
`input_power_w` (solar + grid at the inverter) is not integrated, because PV that
passes straight through to the load never reaches its battery. The Jackery and
EcoFlow devices it feeds report the true downstream input.

`EnergyMinutes` reconstructs a requested window. It integrates raw observations
across minute boundaries, respects imported authoritative minutes, and uses the
expected source cadence to avoid treating an ordinary Siseli poll as an outage.
Siseli production has half-hour precision; its uniform minute distribution is an
allocation for charting, not a claim of measured minute-level production.

`energy_minutes` is a rebuildable, numeric materialization used for statistics,
Energy history and the six-hour Live chart. History buckets use indexed SQL
aggregation with exact `since` filtering, integer timestamp alignment, nullable
SOC and averages that ignore missing telemetry. Hourly forecast history shares
that query. AI sample, totals and daily tools, charge-decision details and
solar-charge balance evidence also read numeric minutes. Solar-charge control
falls back to raw samples while rollups are building, preserving plug decisions.
Sample writes atomically mark their affected range dirty in `settings`, including
neighboring raw observations even when polls are more than half an hour apart. The next
reconciliation rebuilds that range and clears its marker in the same transaction.
The first reconciliation advances a persisted cursor by at most one UTC day per
transaction. Reads return HTTP 202 while history is being prepared, and the
lifecycle worker advances chunks without holding the writer for the full build.
Subsequent dirty-range work is also limited to a day per transaction. Sample
writes and corrections keep the original observations available for rebuilding.
Direct administrative SQL edits to samples bypass these markers and require a
rebuild (remove the device's `energy_ready:<serial>` settings record).

`energy_daily_stats` is a locked PocketBase view collection over those numeric
minutes, for administrative use. It exposes UTC-day sums, peaks and SOC bounds. Local-day API queries
aggregate the numeric tables into quarter-hour summaries and apply the
configured timezone at each timestamp, including historical DST rules. Totals and
TOU savings use indexed SQL aggregation with exact window cutoffs; Go receives
small numeric summaries rather than full telemetry payloads. The view is not itself materialized.

`EnergyLoop` runs after the server starts and warms device-specific totals.
REST requests share its response cache and coalesce identical concurrent requests.
Responses stay fresh for 30 seconds, then serve the last successful value while
one background refresh runs. HTTP reads wait on a cold cache or when the last
success is older than five minutes. Refreshes use a separate, two-minute context
and stop at server shutdown; request cancellation only stops that request waiting.
Corrections invalidate both energy and live-history caches, and obsolete
in-flight results cannot repopulate them or publish old totals.
The SSE publisher reads available query results and schedules missing/expired work
without waiting, even on cold caches. The six-hour history cache also refreshes
per device in the background without holding its mutex during SQL or raw fallback
reads. Completion wakes the publisher. Failed refreshes back off before retrying.
Energy-tab refreshes retain request-generation guards and existing chart series;
HTTP 202 displays “Preparing history” and retries shortly. In comparisons, a
preparing device retains its own previous series while other devices update.

`pack_minutes` stores each minute's last snapshot timestamp, summed reported pack
SOC and count of packs reporting SOC. Its locked collection has unique
`(device_sn, minute)` and timestamp lookup indexes. Battery-pack writes recompute
that minute in the same transaction from all rows at the snapshot timestamp, so
legacy per-pack imports merge correctly and repeat imports do not add twice.
`PackMinutesLoop` backfills existing packs in resumable six-hour transactions, including
devices with pack history but no metadata record, without delaying energy totals. Writes during backfill use the
same recomputation, including writes before the saved cursor. Until a device's
backfill is complete, chart SOC weighting reads raw pack snapshots. Afterwards it
reads numeric snapshots, using the nearest within 30 minutes, capacity weighting
and a 0–100 clamp. The pack API, AI pack query, pack count and solar balancing all
share an indexed latest-snapshot query that merges legacy rows at the newest ts.

## Archived months

`energy_archived_until:<serial>` is a device's archive cutoff. Before it, reads use
permanent hourly rows in `energy_hours`; from it on, `energy_minutes`.
`Store.energyRows` joins the two, so every total, chart, savings and report query
covers each moment once. Hourly rows carry the number of minutes behind each
average. A range that starts or ends inside an archived hour takes that share of
the hour, and charts reaching archived months use whole-hour buckets.
`energy_daily` adds one row per local day with the battery temperature range and
error codes.

`jackery archive-energy` is a dry run: it computes each month older than last month,
checks it against the minute table and lists the detail behind it. With `--apply`
it also saves the summaries and moves the cutoff, in one transaction per device
and month that re-checks the totals. It refuses a month whose minutes are still
building or have pending changes, and refuses to run without a configured
timezone. **Nothing is deleted yet**, and nothing runs it automatically.

In the same transaction it saves two results that need minute detail: each Tesla
charge entry's battery output, and the battery % at each smart-charge decision's
sunrise. Archived hours also keep the output above the Tesla detection threshold,
so later threshold changes don't affect them.

Rebuilds never touch minutes before the cutoff. Readings and pack snapshots from
archived months are ignored, output corrections there are rejected, and a legacy
import reports them as `skipped_archived`.

The rollup migration creates empty collections and their indexes. It does not
reindex the historical samples table or build rollups during migration. Initial
materialization happens in resumable daily chunks in the background or on stats
requests, so its
cost depends on existing history and storage speed. Benchmarks in
`internal/server/energy_latency_test.go` exercise 100,000 observations; deployment
hardware latency still needs measurement.


## Internal transfers (JJN → Explorer)

JJN's Load output feeds the Explorer 2000 Plus through the Explorer's solar
input. Without a correction, energy that came from JJN's battery would be
counted again as Explorer solar.

When the topology's feed link is on (`explorer_sn` fed by `feeder_sn`) and
the feeder's Load is on, `persistObservation` handles the Explorer's samples
like this:

- It stores `transfer_in_w = min(Explorer solar_input_w, JJN siseli_output_w)`.
- It subtracts that amount from the sample's `solar_input_w` and `solar_w`.
- It leaves `input_power_w` unchanged, because the energy really did charge
  the Explorer.

"Load on" means one of two things:
- a Load write made in the last 10 minutes, or
- otherwise, the cached portal setting.

`energy_minutes.transfer_in_wh` integrates the transfer. Savings ignore it,
so it counts as neither solar nor grid. Only samples written after this
change are split: older history keeps its original classification.

## Calendar months and reports

`GET /api/energy/totals?months=N` (1–36) adds `months`: one entry per local
calendar month, newest first. Each has totals, `transfer_in_wh` and savings.
Months are opt-in because the tab polls totals.

`POST /api/reports/generate` takes either `{month: "YYYY-MM"}`, `{year}` or
`{from, to}`, plus `devices` and `sections` (energy, tesla, automations). It
builds the report on demand, and `?format=csv` returns CSV. Presets are
stored in `settings: report_presets`.

## Realtime transport

PocketBase's native SSE broker sends dashboard payloads to authenticated users.
Updated Svelte web, legacy web and React Native clients subscribe to `monitor.data`
with a per-connection `view` in PocketBase subscription options. The server sends
an initial snapshot marked `snapshot: true` (replaces prior view state), then only changed top-level status fields (telemetry, fleet,
energy totals, preferences or history). Clients merge the patch into local state.
An empty view resolves from that browser's saved device cookie; explicit subscription views take precedence.
Committed changes and subscription updates wake the publisher with a 250 ms coalescing window; a two-second
server tick retries missed sends and catches time-dependent changes. It shares snapshot construction
between clients viewing the same device. This replaces the former WebSocket
snapshot delivery without adding an HTTP fetch for each notification.

Energy screens register the exact totals, history, daily and comparison queries
that they read as `monitor.query.<encoded-path>` subscriptions. Results are bundled
into `monitor.data` only when changed. The shared API adapters serve pushed results
locally; existing screen loaders do not issue another GET after a payload arrives.
Range changes replace old queries for the same endpoint/device, and leaving the
energy screen clears its queries. At most 16 allowlisted energy queries and one
view are accepted per connection. Client-side overflow uses HTTP without evicting
active subscriptions; invalid parameters are never subscribed. Adding queries
resends their initial results without resending unchanged status/history. The server uses the same coalesced HTTP response
cache internally, including its 30-second freshness window and background refresh.

`monitor.events` carries sanitized automation-firing, alert and Kasa-update events.
Older invalidation clients can still use `monitor.fleet` and
`monitor.device.<serial>`; older installed WebSocket clients retain `/ws`.

The dependency-free protocol in `web/realtime.js` is shared across the frontends;
mobile supplies a React Native EventSource implementation. Subscription POSTs use
the existing bearer token or web session cookie, never credentials in stream URLs.
Guest monitor subscriptions are rejected. Every payload send checks the broker's
attached authenticated user record and active view subscription. PocketBase's
native auth-clearing hooks handle revocation; this is not fresh token validation
on each send. Queries cannot access arbitrary API routes.

Only a successfully queued payload advances that connection's baseline. A slow
subscriber cannot block polling or persistence: a missed send is retried on the
next server tick. A small heartbeat after ten idle seconds tracks stream health;
status recovery polling runs every 30 seconds only while that stream is unhealthy.
Heartbeats do not re-apply status. Parse/apply failures mark the stream unhealthy
and reconnect for a full snapshot.
Initial reads, user actions, newly selected energy queries and recovery can still
use HTTP. Reconnects clear cached query values and establish a fresh snapshot;
old streams and late HTTP responses cannot overwrite a newer view.

Tests exercise the real PocketBase HTTP SSE writer (GET, cookie-authenticated
subscription POST and streamed payload), query allowlisting, auth, device filtering,
rollback, transport lifecycle and consuming pushed energy without follow-up GETs.
Browser and native-device runtime validation remains separate from these tests.
