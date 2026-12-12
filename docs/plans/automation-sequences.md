# Plan: multi-step automations, Tesla charge control, and charging topologies

Status: implemented on `feature/automation-sequences`, 2026-12-11.
Differences from this draft: JJN → Explorer arrives as Explorer *solar*
input, so the transfer is taken out of solar (see Findings). Explorer
`input_power_w` is kept, because that energy really did charge it.
Calendar months are opt-in (`?months=N`), so the 30-second totals poll
stays light.

## Goals

1. Add a **Tesla stop-charging** action (also start charging and set the charge limit).
2. Support **command stacking**: one rule runs an ordered list of actions with
   waits between them. Example: *any battery < 5% → Tesla stop charging →
   wait 30 s → Explorer AC off*.
3. Make every action work with **Jackery** (cloud `set_output`), as well as
   EcoFlow (MQTT), Siseli (portal settings) and Kasa.
4. Model **JJN → Explorer** charging, which is controlled through JJN's
   **Load** switch (`LoadSwitchSetting`). Count that energy as an
   **internal transfer**, not as Explorer solar or grid input.
5. Provide two **Tesla charging topologies** with floors on each battery:
   - **A. Tesla on the Explorer, with JJN feeding the Explorer.**
   - **B. Tesla on the Delta linked to JJN.** The Delta's AC output is the
     only cut-off.
6. Let the user **log Tesla charging over a period**. The report shows
   charged total, charged from solar and charged from the wall, using the
   entered kWh as raw numbers with no loss correction.
7. Show **calendar months** on the Energy tab, not just the last 30 days.
8. Add a **Reports** page that generates energy, Tesla and automation
   reports, with CSV and print output.

## Where things stand

| Area | Current state | File |
| --- | --- | --- |
| Rules | One SOC condition on one device, one Kasa on/off action, fires once per crossing (`last_state`). | `internal/server/automation.go`, `internal/automation/rules.go` |
| Rule evaluation | Runs in `persistObservation` for Jackery, Siseli and EcoFlow telemetry. A rule without a device applies only to the active device. | `internal/server/server.go:741` |
| Plug governance | `governedSwitch` arbitrates plugs between the rescue, smart-charge, solar-charge and rule controllers. | `internal/server/arbitration.go` |
| Jackery ports | `s.Cloud.Call("set_output", {device_sn, port, on})`. AC off goes through `watchdogUserOff`. | `server.go:390-421` |
| EcoFlow ports | `s.ecoflowSetOutput(sn, port, on)` (AC, DC, USB). | `fleet_ecoflow.go:81` |
| Siseli load | `client.SetDeviceSetting(pid, "LoadSwitchSetting", "1"/"0", raw)`, only through the HTTP handler. | `fleet_siseli.go:458` |
| Tesla | Signed infotainment session, command log, `vehicle_charging_cmds` scope already requested. Only navigation commands exist. The charge-state poller reads `ChargeSample` (state, level, plugged in). | `internal/tesla/client.go`, `teslasvc/poll.go` |
| Energy accounting | `Savings` treats `ac_input_wh` as grid energy that costs money. Siseli and Jackery each count their own solar. | `internal/automation/cost.go`, `energy_totals.go` |

## Design

### 1. Shared device actions (`internal/server/actions.go`, new)

A single function used by rules, topologies, the assistant and the HTTP
handlers:

```go
type Action struct {
    Kind     string  `json:"kind"`      // output | kasa | siseli_load | tesla | wait
    DeviceSN string  `json:"device_sn,omitempty"`
    Port     string  `json:"port,omitempty"`   // ac|dc|usb|car (output)
    Host     string  `json:"kasa_host,omitempty"`
    On       *bool   `json:"on,omitempty"`
    Command  string  `json:"command,omitempty"` // charge_stop|charge_start|set_charge_limit
    Value    float64 `json:"value,omitempty"`   // charge limit %
    Seconds  float64 `json:"seconds,omitempty"` // wait
}
func (s *Server) runAction(ctx context.Context, owner string, a Action) error
```

How each kind is routed:

- **output**:
  - `ecoflow:*` devices → `ecoflowSetOutput`.
  - `siseli:*` devices with port `load` (or the `siseli_load` kind) → `siseliSetLoad`.
  - Anything else is a Jackery device → `Cloud.Call("set_output")`. AC off is
    wrapped in `watchdogUserOff` so the inverter watchdog doesn't turn AC back on.
- **kasa** → `governedSwitch{owner}.SetPower` (existing behavior).
- **siseli_load** → a new `siseliSetLoad(ctx, sn, on)`, pulled out of the HTTP
  handler so the handler and automations share one write path (same cache
  refresh and revision bump).
- **tesla** → a new `teslasvc.Service.Charge(ctx, cmd, value)`.
- **wait** → `select` on `ctx.Done()` / a timer, capped at 30 minutes.

The existing `/api/set_output` and assistant `set_output` paths are refactored
to call `runAction`, so all three behave the same way.

### 2. Tesla charge commands (`internal/tesla/client.go`)

- Add `ChargeStop`, `ChargeStart` and `SetChargeLimit(pct)`.
- Signed transport: build a `carserver.Action` with
  `ChargingStartStopAction{Stop|Start}` or `ChargingSetLimitAction{Percent}`,
  send it through `withInfotainment` (same session cache and command log as
  navigation), and add encoders next to `EncodeGPSAction`.
- REST transport: `charge_stop`, `charge_start`, `set_charge_limit`.
- The car must be awake. `Service.Charge` does wake-then-send, with a 75 s
  budget like `/wake`.
- "Already stopped" or "not charging" replies count as **success**, so a
  sequence doesn't fail on a no-op.
- After a charge command, `Kick()` the poller so the charge state refreshes
  quickly.
- New route: `POST /api/tesla/charge {command, value}`, for manual use and the UI.
- Assistant tool `tesla_charge` (optional, small).

### 3. Rules v2: several conditions and action sequences

Rules stay in the same `automation_rules` collection. New optional fields:

```json
{
  "match": "all",                       // all | any
  "conditions": [
    {"source": "device", "device_sn": "siseli:JJN", "metric": "battery_percent", "operator": "<=", "value": 5},
    {"source": "device", "device_sn": "JACKERY_SN", "metric": "battery_percent", "operator": "<=", "value": 5},
    {"source": "tesla", "metric": "charging", "operator": "=", "value": 1}
  ],
  "actions": [
    {"kind": "tesla", "command": "charge_stop"},
    {"kind": "wait", "seconds": 30},
    {"kind": "output", "device_sn": "JACKERY_SN", "port": "ac", "on": false}
  ],
  "cooldown_s": 300
}
```

- **Compatibility:** a rule without `conditions`/`actions` is read as one
  condition (`jackery_device_sn` SOC operator value) plus one `kasa` action.
  Existing rows don't change and the old POST body is still accepted.
- **Metrics:**
  - device: `battery_percent`, `solar_input_w`, `output_power_w`, `ac_input_w`.
  - tesla: `battery_level`, `charging` (0/1), `plugged_in` (0/1).

  Device values come from a latest-telemetry cache that `persistObservation`
  updates for every device. Tesla values come from the poller's last
  `ChargeSample`, which is ignored when older than 10 minutes.
- **Evaluation:** a rule runs on every observation that touches one of its
  conditions' devices, and on each Tesla poll. It fires on the false→true edge,
  as today. A condition on a device with **stale or missing** data (older than
  15 minutes) counts as *not matched*, so stale data never fires a rule.
- **Running a sequence:** each firing starts a goroutine with its own context,
  tracked in `ruleRuns[ruleID]`.
  - The run is cancelled when the rule is edited, disabled or deleted, or when
    the server shuts down.
  - Only one run per rule at a time.
  - Each step is written to `automation_decisions` (`trigger: "rule_step"`,
    step index, kind, ok/error).
  - If a step fails, the run stops (configurable later), and the error is
    stored in `last_error`.
- **Cooldown:** optional `cooldown_s` stops a rule from firing again too soon
  when values hover around the threshold.
- **Governance:** `kasa` and `output` steps go through the arbiter, so a rule
  can't take a plug or port owned by rescue, smart-charge or solar-charge.
  Add a matching check for output ports owned by the watchdog or F7.

### 4. Topology and charging presets (`settings: tesla_topology`)

One settings document:

```json
{
  "tesla_connection": "explorer" | "delta" | "none",
  "explorer_sn": "JACKERY_SN",
  "explorer_port": "ac",
  "feeder_sn": "siseli:JJN",
  "feeder_control": "siseli_load",
  "delta_sn": "ecoflow:R1",
  "floors": {"feeder_pct": 40, "explorer_pct": 10, "delta_pct": 10},
  "feed_start_explorer_pct": 30,
  "stop_delay_s": 30
}
```

A **topology controller** (`chargeController`-style loop, every 30 s, plus
on-observation) runs only when `tesla_connection != "none"` and the Tesla is
plugged in:

**A. Tesla on the Explorer, JJN feeds the Explorer**

| Condition | Action |
| --- | --- |
| Explorer SOC ≤ `feed_start_explorer_pct` and JJN SOC > `feeder_pct` | JJN Load **on**: JJN starts charging the Explorer. |
| JJN SOC ≤ `feeder_pct` | JJN Load **off**. The Explorer keeps powering the Tesla. |
| Explorer SOC ≤ `explorer_pct` | Tesla **charge_stop** → wait `stop_delay_s` → Explorer AC **off**. |

The rows use hysteresis of about 3 percentage points so they don't flap.

**B. Tesla on the Delta linked to JJN**

| Condition | Action |
| --- | --- |
| JJN SOC ≤ `feeder_pct` or Delta SOC ≤ `delta_pct` | Tesla **charge_stop** → wait `stop_delay_s` → Delta AC **off**. |

The controller owns the ports and switches it drives, using the same
`ownsHost` pattern, so plain rules can't fight it. Each decision is logged to
`automation_decisions` with `controller: "tesla_topology"`. The UI shows the
live state, for example "JJN feeding Explorer · Explorer 42% · floor 10%".

Presets are implemented as the controller rather than as generated rules, so
the hysteresis and ordering live in one tested place. Users can still write
custom rules for anything else.

### 5. Counting JJN → Explorer as an internal transfer

- Add a device-pref link on the Explorer: `fed_by: {device_sn: "siseli:JJN",
  control: "siseli_load"}`. Topology A sets it automatically.
- In `persistObservation`, when an Explorer with `fed_by` is observed and the
  feeder's Load is on (from the Siseli settings cache, or the optimistic state
  after a write):
  - store `transfer_in_w = ac_input_w`
  - set the row's `ac_input_w` to 0, and `input_w` to the solar part only.
  - `solar_w` stays unchanged. It's 0 for AC input anyway.
- `samples` gains `transfer_in_wh` in the energy summary. `Savings` ignores it,
  so it's neither grid cost nor solar. Fleet totals add it to nothing. The JJN
  side already counts it as JJN load/output.
- The forecast's "AC charging" heuristics (`ac_input_w > 50`) see the transfer
  as AC unless they're adjusted. They'll also check `transfer_in_w`, so
  JJN-fed hours don't count as grid charging when learning solar.

### 6. Manual Tesla charge log and the solar/wall split

The user enters how much the Tesla charged over a period. The report splits
that total into what came from the batteries and what came from the wall.
**There is no loss or efficiency correction**: the user's number is used as
raw kWh.

**Entry** (new `tesla_charge_entries` collection):

```json
{"id": "…", "start_ts": 1764547200, "end_ts": 1765152000,
 "charged_kwh": 85.0, "source_sn": "JACKERY_SN", "note": "first week of Dec"}
```

- `source_sn` is the battery the Tesla was plugged into: the Explorer or the
  Delta. It defaults to the device from `tesla_topology` and can be changed
  per entry.
- Routes: `GET/POST /api/tesla/charge_entries` and
  `DELETE /api/tesla/charge_entries/{id}`.
- Validation:
  - `end_ts > start_ts` and `charged_kwh > 0`.
  - An entry can't overlap another entry for the same source, so energy is
    never counted twice.

**Calculation** for each entry, or for any report period, prorating entries
that cross the period's edges:

| Line | Formula |
| --- | --- |
| Charged total | `charged_kwh` as entered by the user |
| Charged from solar (batteries) | `min(total, output_kwh of source_sn over [start, end])` |
| Charged from the wall | `total − charged from solar`, never below 0 |
| Wall cost | wall kWh × the average cost-plan rate over the period (flat plans use their flat rate) |

- `output_kwh` comes from the existing `samples` energy summary for
  `source_sn`.
- Caveat shown in the report: the source's output includes any other loads
  on that battery during the period. That's accepted for now, as requested.
- The automatic session tracker in `internal/tesla/charging.go` stays as it
  is. Manual entries are a separate, user-controlled source, and a report
  says which one it used.

### 7. Calendar months on the Energy tab

- `GET /api/energy/totals` gains `months`, a list of calendar months in the
  device's local timezone. Each month has `output_wh`, `input_wh`, `solar_wh`,
  `ac_input_wh`, `transfer_in_wh` and savings. The default is the last 12
  months, set with `?months=N` (up to 36).
- The Energy tab keeps Today, 7 days and 30 days, and adds a **month picker**
  (current month, previous months) for the totals and savings card. Two
  existing panels switch from "last 30 days" to the selected month:
  - the daily-average tiles, now labelled "this month"
  - the chart range buttons, which gain a "month" option.
- Months are built from `EnergySummaryAtLocation` in local time, so
  daylight-saving changes and month lengths come out right.

### 8. Reports page

A new **Reports** section on the Energy tab (`/energy?view=reports`):

- **Period:** a month, a custom date range, or a whole year.
- **Devices:** the fleet, or chosen devices.
- **Report sections**, each one optional:
  - Energy: output, input, solar, grid (AC in), internal transfers, and
    savings and cost from the cost plan.
  - Tesla charging: charged total, charged from solar, charged from the
    wall, wall cost, and the list of entries that fed it (section 6).
  - Automations: rule firings and step errors, and topology controller
    decisions, from `automation_decisions`.
- **Output:**
  - an on-screen report
  - **CSV download** (one row per day or per entry)
  - a printable view (browser print to PDF, with a print stylesheet).
- Backend: `POST /api/reports/generate {from, to, devices, sections}` returns
  the report JSON. The UI renders it, and `?format=csv` returns CSV.
  Reports are generated on demand and not stored.
- Saved presets, such as "Monthly Tesla report", are kept in `settings:
  report_presets` so the user can re-run them with one click.

## UI (`ui/src/components/tabs/automation`)

- **RulesPanel:** a rule editor with a list of conditions (device, metric,
  operator, value; ALL/ANY) and a sortable list of actions (kind picker,
  device/port/host fields, wait seconds). The list view shows a summary such as
  "When Explorer ≤ 5% → Stop Tesla charging → wait 30s → Explorer AC off".
- **ControllersPanel:** a "Tesla charging" card with a connection picker
  (None / Explorer / Delta), device pickers, floors, the feed-start %, the stop
  delay and the live state.
- **Tesla page:** Stop/Start charging buttons and a charge limit control
  (calls `/api/tesla/charge`).
- **DevicesPanel / device prefs:** a "Fed by" picker on Jackery devices.
- Mobile client: add types only. No new screens in this pass.

## Tests

- `internal/tesla`: encoders for start, stop and limit; REST and signed
  dispatch with the fake transport; success on the "already stopped" reply.
- `internal/automation`: condition matching (stale data, ANY/ALL, Tesla
  metrics), reading legacy rules, validation (wait cap, unknown kind, empty
  actions).
- `internal/server`:
  - sequence runner: order, wait, cancel on disable/delete, stop on first
    failure, decision rows, cooldown.
  - `runAction` routing for Jackery/EcoFlow/Siseli/Kasa/Tesla with fakes.
  - Jackery AC off goes through the watchdog suppression.
  - topology A/B state machines, including hysteresis and staleness.
  - transfer accounting: a sample with `fed_by` and Load on stores
    `transfer_in_w`, and savings exclude it.
  - wire contract test for the new rule shape. Old payloads still round-trip.
- `go test ./...`, `npm run check` in `ui`.

## Rollout order (one branch, separate commits)

1. `runAction` plus the `siseliSetLoad` extraction; route the existing set_output paths through it.
2. Tesla charge commands, route and poller kick.
3. Rules v2 model, evaluator, sequence runner and history.
4. Topology controller and settings routes.
5. Transfer accounting.
6. UI and mobile types for parts 1–5.
7. Manual Tesla charge log, entry routes and the solar/wall calculation, with
   tests for prorating, overlap rejection, the wall floor at 0, and that no
   loss factor is applied.
8. Calendar months in `/api/energy/totals` and the Energy tab month picker,
   with tests for the local month edges and a daylight-saving month.
9. Reports: generate endpoint, CSV, the Reports view, print styles and
   presets.
10. Update docs (`docs/tesla.md`, `docs/energy-data-flow.md`, CHANGELOG).

## Findings from the Pi (dan-pi4, 192.168.2.228, checked 2026-12-11)

| Role | Device | SN |
| --- | --- | --- |
| JJN (feeder) | Siseli inverter "Main", alias **JJN**, 7.2 kWh with BMS pack | `siseli:525039200608948225` |
| Delta linked to JJN | Delta 3 Max Plus, 2048 Wh | `ecoflow:D3M1ZA1A9J7U0446` |
| Explorer (Tesla) | Explorer 2000 Plus (model 2) | `855125062501989` |
| Second Explorer | Explorer 1500 (model 21) | `856126052104673` |

- JJN's live controls are `["LoadSwitchSetting"]`, and its device prefs
  already have `load_sources: [Delta]`.
- **JJN → Explorer arrives as Explorer *solar* input, not AC input.**
  Sample at 20:10 local: JJN `siseli_output_w` 1215 W, Explorer 2000 Plus
  `solar_input_w` 1182 W, `ac_input_w` 0, output about 1650 W, in the dark.
  Section 5 changes to match:
  - `transfer_in_w = min(explorer solar_input_w, JJN load watts)` while
    JJN's Load is on. JJN load watts are `siseli_output_w`.
  - Only the remainder counts as Explorer solar.
  - `ac_input_w` isn't touched.

  This also fixes today's double count, where JJN's battery energy is
  booked as Explorer "solar".
- JJN's top-level `output_power_w` reads 0, while `siseli_output_w` and
  `load_inputs[siseli]` hold the real load. Feeder-watt calculations and
  report "output" figures for JJN must read `siseli_output_w`.
- There are no automation rules yet, so the legacy-rule migration has no
  live data to break.
- Tesla config, key, tokens and the command-session cache exist, but
  `tesla_samples` and `tesla_sessions` are **empty**. The charge-state
  poller isn't recording, which needs looking into: rule and topology
  conditions on Tesla SOC or plugged-in depend on it. Until it's fixed,
  Tesla conditions are optional, and presets work from battery SOC alone.
- Cost plan: flat $0.23/kWh. Low-battery threshold: 5%.

## Open items to confirm on the Pi

- Confirm the Tesla charges from the Explorer 2000 Plus and not the 1500.
- Whether JJN's `LoadSwitchSetting` write takes effect immediately, and how
  long the portal takes to show it. This sets the optimistic-state window for
  transfer accounting.
- Why the Tesla charge-state poller has recorded no samples.
- The Tesla command transport the car uses today (signed vs REST), to test
  `charge_stop` once by hand.
