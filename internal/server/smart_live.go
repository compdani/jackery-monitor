package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/compdani/jackery-monitor/internal/num"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/devices"
	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/store"
)

// SmartForecastSource supplies weather rows without coupling the controller to
// an account or transport. The default uses persisted weather only.
type SmartForecastSource interface {
	Weather(context.Context, string, int64) ([]forecast.Row, error)
}
type SmartPlug interface {
	automation.Switch
	Power(context.Context, string) (bool, error)
}
type nativeSmartPlug struct{ devices.KasaSwitch }

func (p nativeSmartPlug) Power(ctx context.Context, host string) (bool, error) {
	info, err := p.Client.Status(ctx, host)
	return info.IsOn, err
}
func (s *Server) smartPlug() SmartPlug {
	if s.charge.Plug != nil {
		return s.charge.Plug
	}
	s.initControllers()
	return nativeSmartPlug{devices.KasaSwitch{Client: s.controllers.client}}
}
func rowsForecast(rows []map[string]any) []forecast.Row {
	out := []forecast.Row{}
	for _, r := range rows {
		out = append(out, forecast.Row(r))
	}
	return out
}
func (s *Server) smartInputs(ctx context.Context, sn string, now int64) ([]forecast.Row, []forecast.Row, float64, *float64, int, error) {
	history, capacity, soc, err := s.energyInputs(sn, now, 14*24)
	if err != nil {
		return nil, nil, 0, nil, 0, err
	}
	var weather []forecast.Row
	if s.charge.Forecast != nil {
		weather, err = s.charge.Forecast.Weather(ctx, sn, now)
	} else {
		// Live weather service (with its own stale/observation fallbacks),
		// then imported persisted forecasts when no location/service exists.
		wx, e := s.weatherNow(ctx)
		weather = wx.Hourly
		if e != nil || len(weather) == 0 {
			var rows []map[string]any
			rows, err = s.Store.List("weather_forecasts", "", float64(now), 0)
			weather = rowsForecast(rows)
		}
	}
	loc, _ := s.Store.Secret(s.Key, "location")
	offset := int(num.FloatFrom(loc, "utc_offset_seconds"))
	weather = slices.Clone(weather)
	sort.Slice(weather, func(i, j int) bool { return num.FloatFrom(weather[i], "ts") < num.FloatFrom(weather[j], "ts") })
	return history, weather, capacity, soc, offset, err
}

// energyInputs returns pack-weighted hourly history over the lookback, the
// base capacity hint (before expansion packs) and the fresh (10-minute) system
// SOC when present. Uses indexed energy_minutes rollups when ready to avoid
// decoding 14 days of raw sample JSON on every forecast request.
func (s *Server) energyInputs(sn string, now int64, lookbackHours int) ([]forecast.Row, float64, *float64, error) {
	since := float64(now - int64(lookbackHours)*3600)
	var history, fresh []map[string]any
	hourly, err := s.Store.EnergyHourlyFromRollups(sn, since)
	if err == nil {
		history = hourly
		recentMin, err := s.Store.EnergyMinutes(sn, float64(now-600))
		if err != nil {
			return nil, 0, nil, err
		}
		fresh = store.EnergyHistory(recentMin, float64(now-600), 60)
	} else if errors.Is(err, store.ErrEnergyBuilding) {
		minutes, err := s.Store.EnergyMinutes(sn, min(since, float64(now-600)))
		if err != nil {
			return nil, 0, nil, err
		}
		history = store.EnergyHistory(minutes, since, 3600)
		fresh = store.EnergyHistory(minutes, float64(now-600), 60)
	} else {
		return nil, 0, nil, err
	}
	main, pack, capacity, err := s.capacityHints(sn)
	if err != nil {
		return nil, 0, nil, err
	}
	if err = s.Store.DecorateHistorySOCMulti(sn, [][]map[string]any{history, fresh}, main, pack); err != nil {
		return nil, 0, nil, err
	}
	var soc *float64
	for _, r := range fresh {
		if num.FloatFrom(r, "ts") >= float64(now-600) && num.FloatFrom(r, "ts") <= float64(now) {
			v := r["system_soc"]
			if v == nil {
				v = r["battery_pct"]
			}
			if v != nil {
				n := num.FloatFrom(map[string]any{"v": v}, "v")
				soc = &n
			}
		}
	}
	return rowsForecast(history), capacity, soc, nil
}

// capacityHints resolves catalog main/pack capacities plus the configured
// (override-aware) capacity used by forecasts and controllers.
func (s *Server) capacityHints(sn string) (float64, float64, float64, error) {
	cached, err := s.Store.Get("devices", sn)
	if err != nil && !isMissing(err) {
		return 0, 0, 0, err
	}
	dev, _ := cached["device"].(map[string]any)
	model := int(num.FloatFrom(dev, "model_code"))
	main, pack := forecast.BatteryCapacity(model), forecast.ExpansionCapacity(model)
	capacity := main
	if v := num.FloatFrom(cached, "capacity_wh_override"); v > 0 {
		capacity = v
	} else if v := num.FloatFrom(dev, "capacity_wh_override"); v > 0 {
		capacity = v
	}
	if capacity <= 0 {
		capacity = 2048
	}
	return main, pack, capacity, nil
}
func (s *Server) evaluateSmart(ctx context.Context, sn string, now int64, record bool) (*automation.ChargePlan, error) {
	s.charge.smart.evaluate.Lock()
	defer s.charge.smart.evaluate.Unlock()
	cfg, err := s.smartConfig(sn)
	if err != nil {
		return nil, err
	}
	if sn == "" || cfg.Mode == "off" {
		return nil, nil
	}
	h, w, capacity, soc, offset, err := s.smartInputs(ctx, sn, now)
	if err != nil {
		return nil, err
	}
	costRaw, err := s.Store.Get("settings", "cost_plan")
	if err != nil && !isMissing(err) {
		return nil, err
	}
	var cost automation.CostPlan
	_ = fromMap(costRaw, &cost)
	fc, base := automation.ChargeForecast{}, automation.ChargeForecast{}
	reason := "no forecast yet — weather service unavailable"
	if soc == nil {
		reason = "fresh battery telemetry unavailable"
	} else if len(w) > 0 {
		capacity = s.resolvedCapacity(sn, capacity)
		opts := forecast.BuildOptions{Now: now, Offset: offset, Packs: s.packCount(sn), CarLoad: s.carLoad(sn), DisableCeiling: s.ecoflowBatteryWh(sn) > 0}
		if loc, ok, _ := s.savedLocation(); ok {
			opts.Lat, opts.Lon = num.FloatFrom(loc, "latitude"), num.FloatFrom(loc, "longitude")
		}
		if plane, ok, _ := s.weatherStore().Plane(sn); ok {
			p := plane
			opts.Plane = &p
		}
		s.applyStoredParamOverrides(sn, &opts)
		baseline := forecast.Build(h, w, *soc, capacity, opts)
		opts.Simulation.ACFloor = &cfg.Target
		live := forecast.Build(h, w, *soc, capacity, opts)
		if live["ready"] == true {
			_ = fromMap(live, &fc)
			_ = fromMap(baseline, &base)
			if record {
				predictions, _ := live["forecast"].([]forecast.Row)
				if _, e := s.Store.RecordForecast(sn, float64(now), predictions); e != nil {
					return nil, e
				}
			}
		} else {
			reason = "calibrating: insufficient history for forecast"
		}
	}
	plan := automation.SmartPlan(cfg.SmartConfig, soc, fc, &base, cost, capacity, offset, now, reason)
	if !record {
		return &plan, nil
	}
	if cfg.Mode == "active" && cfg.Host != "" {
		plug := s.smartPlug()
		call, cancel := context.WithTimeout(ctx, 10*time.Second)
		on, e := plug.Power(call, cfg.Host)
		cancel()
		if e != nil {
			return &plan, e
		}
		// Reconcile a durable uncertain intent before issuing any new command.
		s.charge.smart.mu.Lock()
		raw, e := s.Store.Get("settings", "smart_charge_state:"+sn)
		if e != nil && !isMissing(e) {
			s.charge.smart.mu.Unlock()
			return &plan, e
		}
		var state automation.SmartState
		data, _ := json.Marshal(raw["state"])
		_ = json.Unmarshal(data, &state)
		if on {
			if state.OnSince == 0 {
				state.OnSince = now
			}
			state.LastAction = "on"
		} else {
			state.LastAction = "off"
			state.OnSince = 0
		}
		e = s.Store.Put("settings", "smart_charge_state:"+sn, sn, map[string]any{"state": state, "pending": false})
		s.charge.smart.mu.Unlock()
		if e != nil {
			return &plan, e
		}
		if e = s.runSmart(ctx, sn, cfg, plan, plug); e != nil {
			return &plan, e
		}
	} else if err = s.runSmart(ctx, sn, cfg, plan, nil); err != nil {
		return &plan, err
	}
	return &plan, nil
}

// SmartChargeLoop is independent of polling and cancels all plug operations on shutdown.
func (s *Server) SmartChargeLoop(ctx context.Context) { smartCharge.loop(ctx, s, s.smartTick) }

func (s *Server) smartTick(ctx context.Context, now int64) error {
	return smartCharge.tick(s, func(sn string) error {
		_, err := s.evaluateSmart(ctx, sn, now, true)
		return err
	})
}

// smartHistory lists sn's smart-charge decisions, newest first.
func (s *Server) smartHistory(sn string) ([]map[string]any, error) { return smartCharge.history(s, sn) }

// smartLiveRoutes serves the smart-charge read/evaluate endpoints.
func (s *Server) smartLiveRoutes(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != "/api/smart_charge/status" && path != "/api/smart_charge/evaluate_now" && path != "/api/smart_charge/decision_details" && path != "/api/smart_charge/backtest" && path != "/api/smart_charge/analytics" {
		return false
	}
	if (path == "/api/smart_charge/evaluate_now" && r.Method != "POST") || (path != "/api/smart_charge/evaluate_now" && r.Method != "GET") {
		fail(w, 405, "method not allowed")
		return true
	}
	sn := r.URL.Query().Get("device_sn")
	if sn == "" {
		sn = s.viewedSerial(r)
	}
	if path == "/api/smart_charge/evaluate_now" {
		s.smartEvaluateNow(w, r, sn)
		return true
	}
	cfg, e := s.smartConfig(sn)
	if e != nil {
		storageError(w, e)
		return true
	}
	history, e := s.smartHistory(sn)
	if e != nil {
		storageError(w, e)
		return true
	}
	switch path {
	case "/api/smart_charge/status":
		s.smartStatus(w, r, sn, cfg, history)
	case "/api/smart_charge/decision_details":
		s.smartDecisionDetails(w, r, sn, history)
	default:
		s.smartReplay(w, r, path, sn, cfg, history)
	}
	return true
}

// smartEvaluateNow previews the plan the controller would make now, with
// its narration, without acting.
func (s *Server) smartEvaluateNow(w http.ResponseWriter, r *http.Request, sn string) {
	p, e := s.evaluateSmart(r.Context(), sn, time.Now().Unix(), false)
	if e != nil {
		storageError(w, e)
		return
	}
	cfg, _ := s.smartConfig(sn)
	var narration any
	if text := s.smartNarration(r.Context(), cfg, p); text != "" {
		narration = text
	}
	jsonOut(w, 200, map[string]any{"plan": p, "narration": narration})
}

// smartStatus reports the config, recent decisions and the observed
// maximum charge rate.
func (s *Server) smartStatus(w http.ResponseWriter, r *http.Request, sn string, cfg automation.SmartSettings, history []map[string]any) {
	h, wx, _, _, offset, e := s.smartInputs(r.Context(), sn, time.Now().Unix())
	if e != nil {
		storageError(w, e)
		return
	}
	observed, n := forecast.FitMaxCharge(h, wx, offset, 100, 5, .95)
	jsonOut(w, 200, map[string]any{"device_sn": sn, "config": cfg, "history": history[:min(50, len(history))], "observed_max_charge_w": observed, "observed_max_charge_n": n})
}

// smartDecisionDetails returns one decision with the forecast it was made
// from, the weather and the battery trace that followed.
func (s *Server) smartDecisionDetails(w http.ResponseWriter, r *http.Request, sn string, history []map[string]any) {
	ts, e := strconv.ParseInt(r.URL.Query().Get("decided_at"), 10, 64)
	if e != nil {
		fail(w, 422, "decided_at required")
		return
	}
	for _, d := range history {
		if int64(num.FloatFrom(d, "decided_at")) == ts {
			s.writeSmartDecisionDetails(w, r, sn, ts, d)
			return
		}
	}
	fail(w, 404, "decision not found")
}

func (s *Server) writeSmartDecisionDetails(w http.ResponseWriter, r *http.Request, sn string, ts int64, d map[string]any) {
	predictions, e := s.Store.List("predictions", sn, 0, 0)
	if e != nil {
		storageError(w, e)
		return
	}
	made := 0.0
	trace := []map[string]any{}
	for _, p := range predictions {
		v := num.FloatFrom(p, "made_at")
		if v <= float64(ts) && v > made {
			made = v
		}
	}
	for _, p := range predictions {
		if num.FloatFrom(p, "made_at") == made && num.FloatFrom(p, "target") >= float64(ts) {
			trace = append(trace, p)
		}
	}
	sort.Slice(trace, func(i, j int) bool { return num.FloatFrom(trace[i], "target") < num.FloatFrom(trace[j], "target") })
	weather, e := s.Store.List("weather_observations", "", float64(ts-3600), 0)
	if e != nil {
		storageError(w, e)
		return
	}
	wx := []map[string]any{}
	for _, p := range weather {
		if num.FloatFrom(p, "ts") <= float64(ts+86400) {
			wx = append(wx, p)
		}
	}
	minutes, e := s.Store.EnergyMinutes(sn, float64(ts))
	if e != nil {
		storageError(w, e)
		return
	}
	samples := store.EnergyHistory(minutes, float64(ts), 600)
	for _, p := range samples {
		p["soc"] = p["battery_pct"]
	}
	jsonOut(w, 200, map[string]any{"device_sn": sn, "decision": d, "forecast_trace": trace, "forecast_made_at": made, "weather": wx, "samples_trace": samples, "resolved_params": s.smartResolvedParams(r.Context(), sn)})
}

// smartReplay serves the backtest (replaying decisions against history) and
// analytics (sunrise target hit rate and prediction error) endpoints.
func (s *Server) smartReplay(w http.ResponseWriter, r *http.Request, path, sn string, cfg automation.SmartSettings, history []map[string]any) {
	days := 14
	if path == "/api/smart_charge/backtest" {
		days = 7
	}
	if n, e := strconv.Atoi(r.URL.Query().Get("days")); e == nil {
		days = max(1, min(90, n))
	}
	h, wx, capacity, _, offset, e := s.smartInputs(r.Context(), sn, time.Now().Unix())
	if e != nil {
		storageError(w, e)
		return
	}
	decisions := []forecast.Row{}
	for _, d := range history {
		if num.FloatFrom(d, "decided_at") >= float64(time.Now().Unix()-int64(days)*86400) {
			decisions = append(decisions, d)
		}
	}
	if path == "/api/smart_charge/backtest" {
		var target *float64
		if q := r.URL.Query().Get("target_override"); q != "" {
			v, e := strconv.ParseFloat(q, 64)
			if e != nil {
				fail(w, 422, "invalid target")
				return
			}
			target = &v
		}
		raw, _ := s.Store.Get("settings", "cost_plan")
		var cost automation.CostPlan
		_ = fromMap(raw, &cost)
		results := forecast.ReplayDecisions(decisions, h, wx, forecast.ReplayOptions{Capacity: capacity, MaxChargeW: cfg.MaxChargeW, Cost: cost, Offset: offset, TargetOverride: target})
		jsonOut(w, 200, map[string]any{"device_sn": sn, "days": days, "target_override": target, "capacity_wh": capacity, "max_charge_w": cfg.MaxChargeW, "tz_offset_seconds": offset, "summary": forecast.SummarizeReplay(results), "results": results})
		return
	}
	s.smartAnalytics(w, sn, days, decisions)
}

func (s *Server) smartAnalytics(w http.ResponseWriter, sn string, days int, decisions []forecast.Row) {
	samples := []map[string]any{}
	hits, errors := 0, 0
	mae := 0.0
	for _, d := range decisions {
		sun := num.FloatFrom(d, "sunrise_ts")
		if sun <= 0 || sun > float64(time.Now().Unix()) {
			continue
		}
		actual, e := s.Store.SystemSOCAt(sn, sun, 0, 0)
		if e != nil {
			storageError(w, e)
			return
		}
		if actual == nil {
			continue
		}
		hit := *actual >= num.FloatFrom(d, "target_sunrise_soc_pct")
		if hit {
			hits++
		}
		var delta any
		if d["predicted_sunrise_soc_pct"] != nil {
			v := *actual - num.FloatFrom(d, "predicted_sunrise_soc_pct")
			delta = v
			if v < 0 {
				v = -v
			}
			mae += v
			errors++
		}
		samples = append(samples, map[string]any{"sunrise_ts": sun, "decided_at": d["decided_at"], "actual_sunrise_soc_pct": *actual, "predicted_sunrise_soc_pct": d["predicted_sunrise_soc_pct"], "baseline_predicted_sunrise_soc_pct": d["baseline_predicted_sunrise_soc_pct"], "target_sunrise_soc_pct": d["target_sunrise_soc_pct"], "action": d["action"], "mode": d["mode"], "reason": d["reason"], "executed": d["executed"], "target_hit": hit, "prediction_error_pp": delta})
	}
	summary := map[string]any{"n": len(samples), "target_hit_rate": nil, "mae_pp": nil}
	if len(samples) > 0 {
		summary["target_hit_rate"] = float64(hits) / float64(len(samples))
	}
	if errors > 0 {
		summary["mae_pp"] = mae / float64(errors)
	}
	jsonOut(w, 200, map[string]any{"device_sn": sn, "days": days, "summary": summary, "samples": samples})
}

// An active smart-charge config owns its plug; rescue remains an emergency ON override.
func (s *Server) smartOwnsHost(host string) bool { return smartCharge.ownsHost(s, host) }

func (p nativeSmartPlug) Watts(ctx context.Context, host string) (*float64, error) {
	info, e := p.Client.Status(ctx, host)
	return info.PowerW, e
}
