package server

import (
	"context"
	"errors"
	"github.com/compdani/jackery-monitor/internal/num"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/compdani/jackery-monitor/internal/ecoflow"
	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/store"
)

// assistantCall is one tool invocation: the resolved device, the clock and
// the model's arguments.
type assistantCall struct {
	sn   string
	now  int64
	args map[string]any
}

func (c assistantCall) need() error {
	if c.sn == "" {
		return errors.New("device_sn required")
	}
	return nil
}

type assistantToolFunc func(s *Server, ctx context.Context, c assistantCall) (any, error)

// assistantTools maps tool names to their handlers. Read tools come first,
// then schedule edits, then device controls.
var assistantTools = map[string]assistantToolFunc{
	"get_tab_snapshot":      (*Server).toolTelemetry,
	"get_telemetry":         (*Server).toolTelemetry,
	"get_forecast":          (*Server).toolForecast,
	"get_load_schedule":     (*Server).toolLoadSchedule,
	"get_energy_totals":     (*Server).toolEnergyTotals,
	"list_suggestions":      (*Server).toolSuggestions,
	"get_charge_status":     (*Server).toolChargeStatus,
	"query_samples":         advisorQueryTool("query_samples"),
	"query_weather":         advisorQueryTool("query_weather"),
	"query_predictions":     advisorQueryTool("query_predictions"),
	"query_decisions":       advisorQueryTool("query_decisions"),
	"query_battery_packs":   advisorQueryTool("query_battery_packs"),
	"get_device_params":     (*Server).toolDeviceParams,
	"get_energy_daily":      (*Server).toolEnergyDaily,
	"get_daily_summary":     (*Server).toolDailySummary,
	"get_cost_plan":         (*Server).toolCostPlan,
	"get_location":          (*Server).toolLocation,
	"get_solar_array":       (*Server).toolSolarArray,
	"list_automation_rules": (*Server).toolAutomationRules,
	"get_events":            (*Server).toolEvents,
	"fit_device_param":      (*Server).toolFitDeviceParam,
	"schedule_upsert":       (*Server).toolScheduleUpsert,
	"schedule_delete":       (*Server).toolScheduleDelete,
	"smart_charge_set":      (*Server).toolSmartChargeSet,
	"solar_charge_set":      (*Server).toolSolarChargeSet,
	"set_output":            (*Server).toolSetOutput,
	"apply_suggestion":      (*Server).toolApplySuggestion,
}

// assistantTool runs one assistant tool; results are redacted before they
// reach the model.
func (s *Server) assistantTool(ctx context.Context, name string, args map[string]any) (any, error) {
	sn := str(args, "device_sn")
	if sn == "" {
		sn = s.live.activeSerial()
	}
	run, ok := assistantTools[name]
	if !ok {
		return redactSecrets(map[string]any{"error": "unknown tool " + name}, 0), nil
	}
	out, err := run(s, ctx, assistantCall{sn: sn, now: time.Now().Unix(), args: args})
	if err != nil {
		return nil, err
	}
	return redactSecrets(out, 0), nil
}

// ---------------------------------------------------------------- read tools

func (s *Server) toolTelemetry(_ context.Context, c assistantCall) (any, error) {
	st := s.status(&http.Request{URL: &url.URL{Path: "/"}, Header: http.Header{}})
	t := st.Telemetry
	if t == nil {
		t = map[string]any{}
	}
	return map[string]any{"device_sn": c.sn, "telemetry": t, "connection_status": st.ConnectionStatus, "battery_percent": t["battery_percent"]}, nil
}

func (s *Server) toolForecast(ctx context.Context, c assistantCall) (any, error) {
	fc := s.buildForecast(ctx, c.sn, c.now, true)
	hours, _ := fc["forecast"].([]forecast.Row)
	if len(hours) == 0 && fc["ready"] != true {
		return map[string]any{"error": "no forecast", "detail": fc["error"]}, nil
	}
	floor := 20.0
	if v, ok := num.Parse(fc["low_battery_threshold"]); ok {
		floor = v
	}
	// Every third hour plus the last keeps the model's context small.
	sample := []forecast.Row{}
	for i := 0; i < len(hours); i += 3 {
		sample = append(sample, hours[i])
	}
	if n := len(hours); n > 0 && (n-1)%3 != 0 {
		sample = append(sample, hours[n-1])
	}
	return map[string]any{"ready": fc["ready"], "solar_coefficient": fc["solar_coefficient"], "solar_calibration": fc["solar_calibration"], "charge_ceiling_pct": fc["charge_ceiling_pct"], "capacity_wh": fc["capacity_wh"], "load_mode": fc["load_mode"], "overall_load_w": fc["overall_load_w"], "starting_soc_pct": fc["starting_soc_pct"], "daily": fc["daily"], "ev_divert": forecast.SummarizeEVDivert(hours, s.carLoad(c.sn), floor, s.tzOffset()), "forecast_sample": sample, "load_schedule": fc["load_schedule"]}, nil
}

func (s *Server) toolLoadSchedule(_ context.Context, c assistantCall) (any, error) {
	if err := c.need(); err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	sched, err := s.loadSchedule(c.sn)
	if err != nil {
		return nil, err
	}
	learned := []map[string]any{}
	if h, _, _, err := s.energyInputs(c.sn, c.now, 14*24); err == nil {
		learned = learnedProfile(forecast.FitLoadProfile(h, c.now, s.carLoad(c.sn), 3600))
	}
	sched["device_sn"], sched["learned_profile"] = c.sn, learned
	return sched, nil
}

func (s *Server) toolEnergyTotals(_ context.Context, c assistantCall) (any, error) {
	minutes, err := s.Store.EnergyMinutes(c.sn, 0)
	if err != nil {
		return nil, err
	}
	t := store.EnergyTotals(minutes, float64(c.now), s.tzOffset())
	t["device_sn"] = c.sn
	return t, nil
}

func (s *Server) toolSuggestions(_ context.Context, c assistantCall) (any, error) {
	rows, err := s.suggestions(s.Store, c.sn, "pending", 50)
	if err != nil {
		return nil, err
	}
	return map[string]any{"suggestions": rows}, nil
}

func (s *Server) toolChargeStatus(_ context.Context, c assistantCall) (any, error) {
	if err := c.need(); err != nil {
		return map[string]any{"error": err.Error()}, nil
	}
	smart, _ := s.smartConfig(c.sn)
	solar, _ := s.solarConfig(c.sn)
	history, _ := s.smartHistory(c.sn)
	return map[string]any{"device_sn": c.sn, "smart_charge": smart, "solar_charge": solar, "recent_smart_decisions": history[:min(10, len(history))]}, nil
}

// toolAdvisorQuery binds one of the advisor's query tools by name.
func advisorQueryTool(name string) assistantToolFunc {
	return func(s *Server, _ context.Context, c assistantCall) (any, error) {
		return s.advisorQuery(c.sn, name, c.args), nil
	}
}

func (s *Server) toolDeviceParams(ctx context.Context, c assistantCall) (any, error) {
	rows, err := s.resolveDeviceParams(ctx, c.sn, 14*24)
	if err != nil {
		return nil, err
	}
	return map[string]any{"device_sn": c.sn, "params": rows, "tz_offset_seconds": s.tzOffset()}, nil
}

func (s *Server) toolEnergyDaily(_ context.Context, c assistantCall) (any, error) {
	days := 90
	if v, ok := num.Parse(c.args["days"]); ok {
		days = max(1, min(365, int(v)))
	}
	minutes, err := s.Store.EnergyMinutes(c.sn, float64(c.now-int64(days)*86400))
	if err != nil {
		return nil, err
	}
	return map[string]any{"device_sn": c.sn, "days": days, "tz_offset_s": s.tzOffset(), "daily": store.EnergyDaily(minutes, s.tzOffset())}, nil
}

func (s *Server) toolDailySummary(_ context.Context, c assistantCall) (any, error) {
	days := 7
	if v, ok := num.Parse(c.args["days"]); ok {
		days = max(1, min(90, int(v)))
	}
	rows, err := s.Store.DailySummary(c.sn, c.now, days)
	if err != nil {
		return nil, err
	}
	return map[string]any{"device_sn": c.sn, "days": days, "rows": rows}, nil
}

// toolCostPlan reports the saved plan, the flat default when none is saved,
// and nothing (not an error) when it cannot be read.
func (s *Server) toolCostPlan(context.Context, assistantCall) (any, error) {
	v, err := s.Store.Get("settings", "cost_plan")
	if isMissing(err) {
		v = map[string]any{"type": "flat", "rate_per_kwh": .30, "currency": "USD"}
	}
	return v, nil
}

func (s *Server) toolLocation(context.Context, assistantCall) (any, error) {
	loc, _, _ := s.savedLocation()
	return map[string]any{"latitude": loc["latitude"], "longitude": loc["longitude"], "label": loc["label"], "timezone": loc["timezone"], "tz_offset_seconds": s.tzOffset()}, nil
}

func (s *Server) toolSolarArray(_ context.Context, c assistantCall) (any, error) {
	plane, ok, err := s.weatherStore().Plane(c.sn)
	if err != nil {
		return nil, err
	}
	var array any
	if ok {
		array = plane
	}
	return map[string]any{"device_sn": c.sn, "array": array}, nil
}

func (s *Server) toolAutomationRules(context.Context, assistantCall) (any, error) {
	rows, err := s.Store.List("automation_rules", "", 0, 0)
	if err != nil {
		return nil, err
	}
	return map[string]any{"rules": rows}, nil
}

// toolEvents merges local F7 events with the cloud client's events, oldest
// first, keeping the newest limit.
func (s *Server) toolEvents(ctx context.Context, c assistantCall) (any, error) {
	limit := 100
	if v, ok := num.Parse(c.args["limit"]); ok {
		limit = max(1, min(500, int(v)))
	}
	since, _ := num.Parse(c.args["since"])
	events, err := s.f7Events(since)
	if err != nil {
		return nil, err
	}
	if s.Cloud != nil {
		if res, err := s.Cloud.Call(ctx, "get_events", map[string]any{"limit": limit, "since": since}); err == nil {
			if rows, ok := res["events"].([]any); ok {
				for _, r := range rows {
					if m, ok := r.(map[string]any); ok {
						events = append(events, m)
					}
				}
			}
		}
	}
	sort.SliceStable(events, func(i, j int) bool { return num.FloatFrom(events[i], "ts") < num.FloatFrom(events[j], "ts") })
	return map[string]any{"events": events[max(0, len(events)-limit):]}, nil
}

func (s *Server) toolFitDeviceParam(ctx context.Context, c assistantCall) (any, error) {
	key := str(c.args, "key")
	if key == "" {
		return map[string]any{"error": "key required"}, nil
	}
	res, status, detail := s.fitDeviceParam(ctx, c.sn, key, c.args["lookback_hours"], c.args["apply"] == true)
	if status != 200 {
		return map[string]any{"error": detail}, nil
	}
	return res, nil
}

// ---------------------------------------------------------------- schedule tools

func (s *Server) toolScheduleUpsert(_ context.Context, c assistantCall) (any, error) {
	if err := c.need(); err != nil {
		return nil, err
	}
	rec, err := s.loadSchedule(c.sn)
	if err != nil {
		return nil, err
	}
	windows, _ := rec["windows"].([]any)
	args := c.args
	kind := str(args, "kind")
	if kind == "" {
		kind = "once"
	}
	event := map[string]any{"id": args["id"], "label": str(args, "label"), "start": args["start"], "end": args["end"], "watts": args["watts"], "kind": kind, "date": args["date"], "weekdays": args["weekdays"]}
	replaced := false
	if id := str(args, "id"); id != "" {
		for i, w := range windows {
			if m, ok := w.(map[string]any); ok && str(m, "id") == id {
				for k, v := range event {
					if v != nil {
						m[k] = v
					}
				}
				windows[i], replaced = m, true
				break
			}
		}
	}
	if !replaced {
		windows = append(windows, event)
	}
	rec["mode"], rec["windows"] = "scheduled", windows
	return s.saveAssistantSchedule(c.sn, rec)
}

func (s *Server) toolScheduleDelete(_ context.Context, c assistantCall) (any, error) {
	if err := c.need(); err != nil {
		return nil, err
	}
	id := str(c.args, "id")
	if id == "" {
		return nil, errors.New("id required")
	}
	rec, err := s.loadSchedule(c.sn)
	if err != nil {
		return nil, err
	}
	keep := []any{}
	list, _ := rec["windows"].([]any)
	for _, w := range list {
		if m, ok := w.(map[string]any); !ok || str(m, "id") != id {
			keep = append(keep, w)
		}
	}
	rec["windows"] = keep
	return s.saveAssistantSchedule(c.sn, rec)
}

func (s *Server) saveAssistantSchedule(sn string, rec map[string]any) (any, error) {
	saved := NormalizeLoadSchedule(rec)
	if err := s.Store.Put("settings", "load_schedule:"+sn, sn, saved); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "schedule": saved}, nil
}

// ---------------------------------------------------------------- control tools

func (s *Server) toolSmartChargeSet(_ context.Context, c assistantCall) (any, error) {
	if err := c.need(); err != nil {
		return nil, err
	}
	patch := map[string]any{}
	for _, k := range []string{"enabled", "mode", "max_charge_w", "target_sunrise_soc_pct", "max_on_duration_minutes"} {
		if c.args[k] != nil {
			patch[k] = c.args[k]
		}
	}
	cfg, err := s.patchSmart(c.sn, patch)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "config": cfg}, nil
}

func (s *Server) toolSolarChargeSet(_ context.Context, c assistantCall) (any, error) {
	if err := c.need(); err != nil {
		return nil, err
	}
	cfg, err := s.patchSolar(c.sn, c.args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "config": cfg}, nil
}

func (s *Server) toolSetOutput(ctx context.Context, c assistantCall) (any, error) {
	port := str(c.args, "port")
	if port != "ac" && port != "dc" && port != "usb" && port != "car" {
		return nil, errors.New("invalid port")
	}
	on := c.args["on"] == true
	if ecoflow.IsEcoflowSN(c.sn) {
		if _, err := s.ecoflowSetOutput(c.sn, port, on); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "port": port, "on": on, "device_sn": c.sn}, nil
	}
	if s.Cloud == nil {
		return nil, errors.New("device cloud unavailable")
	}
	if port == "ac" && !on {
		done := s.watchdogUserOff(c.sn)
		defer done()
	}
	if _, err := s.Cloud.Call(ctx, "set_output", map[string]any{"port": port, "on": on, "device_sn": c.sn}); err != nil {
		return nil, err
	}
	return map[string]any{"ok": true, "port": port, "on": on}, nil
}

func (s *Server) toolApplySuggestion(_ context.Context, c assistantCall) (any, error) {
	id, ok := num.Parse(c.args["id"])
	if !ok {
		return nil, errors.New("id required")
	}
	res, err := s.applySuggestion(int64(id))
	if err != nil {
		return nil, err
	}
	return res, nil
}
