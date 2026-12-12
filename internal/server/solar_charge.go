package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/pocketbase/pocketbase/core"
	"math"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) solarConfig(sn string) (automation.SolarSettings, error) {
	return solarCharge.config(s, sn)
}
func (s *Server) solarState(sn string) (automation.SolarState, error) {
	raw, e := s.Store.Get("settings", "solar_charge_state:"+sn)
	var st automation.SolarState
	if e != nil && !isMissing(e) {
		return st, e
	}
	if len(raw) > 0 {
		e = fromMap(raw, &st)
		return st, e
	}
	return st, nil
}
func (s *Server) saveSolar(sn string, st automation.SolarState) error {
	return s.Store.Put("settings", "solar_charge_state:"+sn, sn, toSolarMap(st))
}
func toSolarMap(v any) map[string]any {
	var out map[string]any
	b, _ := json.Marshal(v)
	_ = json.Unmarshal(b, &out)
	return out
}

// All solar commands and runtime transitions share one lock, including push trips.
func (s *Server) solarCommand(ctx context.Context, sn string, c automation.SolarSettings, st *automation.SolarState, on bool, now float64, load float64) error {
	st.Pending = true
	if e := s.saveSolar(sn, *st); e != nil {
		return e
	}
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	e := (governedSwitch{s, "solar", s.smartPlug()}).SetPower(call, c.Host(), on)
	if e != nil {
		st.Error = e.Error()
		_ = s.saveSolar(sn, *st)
		return e
	}
	st.Pending = false
	st.Error = ""
	st.On = on
	st.Toggle = now
	st.Power = nil
	st.PowerTS = 0
	st.Learned = nil
	if on {
		st.Baseline = &load
		st.Verify = now + c.NoLoadVerifyDelayS
	} else {
		st.Baseline = nil
		st.Verify = 0
	}
	return nil
}
func (s *Server) solarTelemetry(ctx context.Context, sn string, t map[string]any, stamp float64) float64 {
	s.charge.solar.mu.Lock()
	defer s.charge.solar.mu.Unlock()
	c, e := s.solarConfig(sn)
	if e != nil {
		return 0
	}
	st, e := s.solarState(sn)
	if e != nil {
		return 0
	}
	load := num.FloatFrom(t, "output_power_w")
	if c.Active() && c.Host() != "" && load >= c.InverterProtectLoadW {
		st.Overload = stamp
		// Persist every high-load observation, even when the plug is already off.
		if e = s.saveSolar(sn, st); e != nil {
			return 0
		}
		if st.On || st.Pending {
			_ = s.solarCommand(ctx, sn, c, &st, false, float64(time.Now().Unix()), load)
			_ = s.saveSolar(sn, st)
		}
	}
	return automation.SolarDivertedW(c.Map(), st, load, stamp)
}

// evaluateSolar plans solar diversion for sn: gather inputs, reconcile the
// plug, project sunrise SOC, decide balance charging, apply the gates and
// safety overrides, then (when recording) act and persist the decision.
func (s *Server) evaluateSolar(ctx context.Context, sn string, now int64, record bool) (*automation.SolarChargePlan, error) {
	s.charge.solar.mu.Lock()
	defer s.charge.solar.mu.Unlock()
	c, e := s.solarConfig(sn)
	if e != nil {
		return nil, e
	}
	if sn == "" || c.Mode == "off" {
		return nil, nil
	}
	st, e := s.solarState(sn)
	if e != nil {
		return nil, e
	}
	in, obs, h, w, offset, e := s.solarInputs(ctx, sn, c, now)
	if e != nil {
		return nil, e
	}
	host := c.Host()
	if record && c.Active() && host != "" {
		if e = s.reconcileSolarPlug(ctx, host, &st, now); e != nil {
			return nil, e
		}
	}
	house := obs.load
	if st.On {
		house = math.Max(0, obs.load-c.CarLoadW)
	}
	in.Household = &house
	projectSolarSunrise(&in, c, h, w, offset, now)
	if e = s.solarBalanceInputs(&in, &st, sn, c, obs, now); e != nil {
		return nil, e
	}
	p := s.gateSolarPlan(automation.SolarPlan(in), c, &st, obs, in.SOC, sn, now, record)
	if !record {
		return &p, nil
	}
	return s.recordSolarDecision(ctx, sn, c, st, p, obs.load, now)
}

// solarObservation is the device's latest persisted telemetry used by the
// solar controller.
type solarObservation struct {
	telemetry       map[string]any
	load, solar, ac float64
	age             float64 // seconds since the last update (1e9 when in the future)
}

// solarInputs gathers history, weather, capacity, SOC and the latest
// telemetry into the planner input.
func (s *Server) solarInputs(ctx context.Context, sn string, c automation.SolarSettings, now int64) (automation.SolarInput, solarObservation, []forecast.Row, []forecast.Row, int, error) {
	var obs solarObservation
	h, w, cap, soc, offset, e := s.smartInputs(ctx, sn, now)
	if e != nil {
		return automation.SolarInput{}, obs, nil, nil, 0, e
	}
	dev, e := s.Store.Get("devices", sn)
	if e != nil && !isMissing(e) {
		return automation.SolarInput{}, obs, nil, nil, 0, e
	}
	t, _ := dev["telemetry"].(map[string]any)
	obs.telemetry = t
	obs.load, obs.solar, obs.ac = num.FloatFrom(t, "output_power_w"), num.FloatFrom(t, "solar_input_w"), num.FloatFrom(t, "ac_input_w")
	obs.age = float64(now) - num.FloatFrom(dev, "last_update_ts")
	if obs.age < 0 {
		obs.age = 1e9
	}
	smart, e := s.smartConfig(sn)
	if e != nil {
		return automation.SolarInput{}, obs, nil, nil, 0, e
	}
	in := automation.SolarInput{Config: c.Map(), SOC: soc, Solar: &obs.solar, Load: &obs.load, ACInput: &obs.ac, Age: obs.age, Target: smart.Target, Capacity: &cap, Now: float64(now), Horizon: 36}
	return in, obs, h, w, offset, nil
}

// reconcileSolarPlug reads the plug's relay (and power, when the plug can
// meter) so an ambiguous earlier write is settled before another command.
func (s *Server) reconcileSolarPlug(ctx context.Context, host string, st *automation.SolarState, now int64) error {
	call, cancel := context.WithTimeout(ctx, 10*time.Second)
	on, err := s.smartPlug().Power(call, host)
	cancel()
	if err != nil {
		return err
	}
	if on != st.On {
		st.Baseline = nil
		st.Verify = 0
		st.Learned = nil
	}
	st.On = on
	st.Pending = false
	if p, ok := s.smartPlug().(interface {
		Watts(context.Context, string) (*float64, error)
	}); ok {
		call, cancel = context.WithTimeout(ctx, 10*time.Second)
		v, err := p.Watts(call, host)
		cancel()
		if err == nil {
			st.Power = v
			st.PowerTS = float64(now)
		}
	}
	return nil
}

// projectSolarSunrise fills the hours to sunrise, the baseline and
// with-diversion sunrise SOC, and the 36 h minimum SOC from two forecasts.
func projectSolarSunrise(in *automation.SolarInput, c automation.SolarSettings, h, w []forecast.Row, offset int, now int64) {
	soc := in.SOC
	if soc == nil || len(w) == 0 {
		return
	}
	cap := *in.Capacity
	opts := forecast.BuildOptions{Now: now, Offset: offset, CarLoad: c.CarLoadW}
	base := forecast.Build(h, w, *soc, cap, opts)
	opts.Simulation.ExtraLoadW = c.CarLoadW
	floor := in.Target + c.SafetyMarginPP + c.OnHysteresisPP
	opts.Simulation.ExtraFloor = &floor
	live := forecast.Build(h, w, *soc, cap, opts)
	if base["ready"] != true || live["ready"] != true {
		return
	}
	var b, f automation.ChargeForecast
	_ = fromMap(base, &b)
	_ = fromMap(live, &f)
	if sunrise := automation.NextSunrise(b.Hours); sunrise != nil {
		hrs := math.Max(0, float64(*sunrise-now)/3600)
		in.Hours = &hrs
		for _, v := range b.Hours {
			if v.TS >= *sunrise {
				v := v.SOC
				in.Baseline = &v
				break
			}
		}
		for _, v := range f.Hours {
			if v.TS >= *sunrise {
				v := v.SOC
				in.Predicted = &v
				break
			}
		}
	}
	for _, v := range b.Hours {
		if v.TS <= now+36*3600 && (in.MinSOC == nil || v.SOC < *in.MinSOC) {
			x := v.SOC
			in.MinSOC = &x
		}
	}
}

// solarBalanceInputs fills days since a full charge and the pack spread,
// and opens/closes the balance window on st.
func (s *Server) solarBalanceInputs(in *automation.SolarInput, st *automation.SolarState, sn string, c automation.SolarSettings, obs solarObservation, now int64) error {
	// Main-unit full-charge evidence closes the balance window independently of weighted SOC.
	since := float64(now) - 86400*math.Max(2, c.BalanceEveryDays+1)
	last, err := s.Store.LastMainSOCAtLeast(sn, since, c.BalanceTargetMainPct)
	if errors.Is(err, store.ErrEnergyBuilding) {
		var minutes []map[string]any
		minutes, err = s.Store.EnergyMinutes(sn, since)
		for _, row := range minutes {
			if num.FloatFrom(row, "last_battery_pct") >= c.BalanceTargetMainPct {
				v := num.FloatFrom(row, "ts")
				last = &v
			}
		}
	}
	if err != nil {
		return err
	}
	if num.FloatFrom(obs.telemetry, "battery_percent") >= c.BalanceTargetMainPct && obs.age <= 90 {
		v := float64(now)
		last = &v
	}
	if last != nil {
		days := (float64(now) - *last) / 86400
		in.DaysSinceFull = &days
	}
	snapshot, err := s.Store.LatestPackSnapshot(sn)
	if err != nil {
		return err
	}
	if snapshot != nil {
		var ps []map[string]any
		b, _ := json.Marshal(snapshot["packs"])
		_ = json.Unmarshal(b, &ps)
		in.Spread = automation.PackSOCSpread(ps)
	}
	interval := c.BalanceEveryDays
	due := interval > 0 && (in.DaysSinceFull == nil || *in.DaysSinceFull >= interval) || automation.SpreadTriggerFired(c.Map(), in.Spread, in.DaysSinceFull)
	if !due {
		st.BalanceOpened = nil
		return nil
	}
	opened, days, stalled := automation.BalanceWindowStatus(c.Map(), st.BalanceOpened, float64(now))
	st.BalanceOpened = &opened
	in.BalanceDue = !stalled
	if stalled {
		in.Stalled = &days
	}
	return nil
}

// gateSolarPlan applies hold time, load ceiling, inverter protection, the
// no-load cooldown and verification, then the overrides that always win:
// safety OFF, the startup fail-safe and smart-charge plug ownership.
func (s *Server) gateSolarPlan(p automation.SolarChargePlan, c automation.SolarSettings, st *automation.SolarState, obs solarObservation, soc *float64, sn string, now int64, record bool) automation.SolarChargePlan {
	before := "off"
	if st.On {
		before = "on"
	}
	load := obs.load
	p = automation.GateMinHold(p, st.Toggle, c.MinHoldS, before, float64(now))
	p = automation.GateLoadCeiling(p, &load, before, c.MaxSystemLoadW)
	p = automation.GateInverterProtect(p, st.Overload, c.InverterProtectCooldownS, float64(now))
	if p.Action == "on" && st.Cooldown > float64(now) {
		p.Action = "skip"
		p.Reason = "no-load cooldown active"
	}
	if st.On && st.Verify > 0 && float64(now) >= st.Verify && obs.age <= 90 && st.Baseline != nil {
		delta := load - *st.Baseline
		st.Verify = 0
		if delta < c.NoLoadThresholdW {
			p.Action = "off"
			p.Reason = "no-load detected"
			st.Cooldown = float64(now) + c.NoLoadCooldownS
		} else {
			st.Learned = &delta
		}
	}
	// Safety OFF bypasses hold time; overload protection is also push-driven.
	if obs.age > 90 || soc == nil || obs.ac > 50 || (soc != nil && *soc <= c.ComfortLowPct) || load >= c.InverterProtectLoadW {
		p.Action = "off"
		p.Reason = "safety OFF: stale/missing telemetry, grid charge, SOC floor or overload"
	}
	if record && c.Active() && !s.charge.solarStarted[sn] {
		p.Action = "off"
		p.Reason = "startup fail-safe: force diversion OFF"
	}
	if s.smartOwnsHost(c.Host()) {
		p.Action = "skip"
		p.Reason = "plug owned by smart-charge"
	}
	return p
}

// recordSolarDecision executes an active on/off plan, then stores the
// decision and the runtime state together. A command error is returned
// after the decision is stored.
func (s *Server) recordSolarDecision(ctx context.Context, sn string, c automation.SolarSettings, st automation.SolarState, p automation.SolarChargePlan, load float64, now int64) (*automation.SolarChargePlan, error) {
	var e error
	executed := false
	if c.Active() && c.Host() != "" && (p.Action == "on" || p.Action == "off") {
		e = s.solarCommand(ctx, sn, c, &st, p.Action == "on", float64(now), load)
		executed = e == nil
		if executed {
			if s.charge.solarStarted == nil {
				s.charge.solarStarted = map[string]bool{}
			}
			s.charge.solarStarted[sn] = true
		}
	}
	d := toSolarMap(p)
	d["executed"] = executed
	d["device_sn"] = sn
	d["controller"] = "solar_charge"
	d["ts"] = float64(now) // Put indexes only float64 timestamps
	d["error"] = st.Error
	err := s.Store.App.RunInTransaction(func(app core.App) error {
		ss := &store.Store{App: app}
		if err := ss.Put("automation_decisions", fmt.Sprintf("solar_charge:%s:%d", sn, now), sn, d); err != nil {
			return err
		}
		return ss.Put("settings", "solar_charge_state:"+sn, sn, toSolarMap(st))
	})
	if err != nil {
		return &p, err
	}
	return &p, e
}

// SolarChargeLoop evaluates solar diversion for every configured device.
func (s *Server) SolarChargeLoop(ctx context.Context) { solarCharge.loop(ctx, s, s.solarTick) }

func (s *Server) solarTick(ctx context.Context, now int64) error {
	return solarCharge.tick(s, func(sn string) error {
		_, err := s.evaluateSolar(ctx, sn, now, true)
		return err
	})
}
func (s *Server) solarChargeRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	path := r.URL.Path
	if path != "/api/solar_charge/config" && path != "/api/solar_charge/status" && path != "/api/solar_charge/history" && path != "/api/solar_charge/evaluate_now" {
		return false
	}
	if (path == "/api/solar_charge/evaluate_now" && r.Method != "POST") || (path != "/api/solar_charge/evaluate_now" && r.Method != "GET" && !(path == "/api/solar_charge/config" && r.Method == "POST")) {
		fail(w, 405, "method not allowed")
		return true
	}
	sn := r.URL.Query().Get("device_sn")
	if sn == "" {
		sn = s.viewedSerial(r)
	}
	if path == "/api/solar_charge/evaluate_now" {
		p, e := s.evaluateSolar(r.Context(), sn, time.Now().Unix(), false)
		if e != nil {
			storageError(w, e)
		} else {
			jsonOut(w, 200, map[string]any{"device_sn": sn, "plan": p})
		}
		return true
	}
	s.charge.solar.mu.Lock()
	defer s.charge.solar.mu.Unlock()
	if r.Method == "POST" {
		if sn == "" {
			fail(w, 400, "no active device — pass device_sn explicitly")
			return true
		}
		if e := solarCharge.saveConfig(s, sn, func(map[string]any) (automation.SolarSettings, error) {
			cur, err := s.solarConfig(sn)
			if err != nil {
				return automation.SolarSettings{}, err
			}
			old := cur.Map()
			for k, v := range b {
				old[k] = v
			}
			return automation.NormalizeSolarSettings(old), nil
		}); e != nil {
			storageError(w, e)
			return true
		}
	}
	c, e := s.solarConfig(sn)
	if e != nil {
		storageError(w, e)
		return true
	}
	var serial any
	if sn != "" {
		serial = sn
	}
	if path == "/api/solar_charge/config" {
		jsonOut(w, 200, map[string]any{"device_sn": serial, "config": c})
		return true
	}
	hours, limit := 24, 200
	if n, e := strconv.Atoi(r.URL.Query().Get("hours")); e == nil {
		hours = max(1, min(n, 87600))
	}
	if n, e := strconv.Atoi(r.URL.Query().Get("limit")); e == nil {
		limit = max(1, min(n, 1000))
	}
	// Without a device there is no solar history (not every device's).
	history, since := []map[string]any{}, float64(time.Now().Unix()-int64(hours)*3600)
	if path != "/api/solar_charge/history" {
		since, limit = 0, 20
	}
	if sn != "" {
		if history, e = solarCharge.history(s, sn, since, 0, limit); e != nil {
			storageError(w, e)
			return true
		}
	}
	if path == "/api/solar_charge/history" {
		jsonOut(w, 200, map[string]any{"device_sn": serial, "decisions": history})
		return true
	}
	st, e := s.solarState(sn)
	if e != nil {
		storageError(w, e)
		return true
	}
	loc, _ := s.Store.Secret(s.Key, "location")
	offset := int64(num.FloatFrom(loc, "utc_offset_seconds"))
	now := time.Now().Unix()
	start := (now+offset)/86400*86400 - offset
	minutes, e := s.Store.EnergySummary(sn, float64(start), 0)
	if errors.Is(e, store.ErrEnergyBuilding) {
		minutes, e = s.Store.EnergyMinutes(sn, float64(start))
	}
	if e != nil {
		storageError(w, e)
		return true
	}
	wh := 0.0
	for _, m := range minutes {
		wh += num.FloatFrom(m, "solar_charge_diverted_wh")
	}
	var runtime any
	if sn != "" {
		runtime = st
	}
	jsonOut(w, 200, map[string]any{"device_sn": serial, "config": c, "runtime": runtime, "diverted_wh_today": wh, "recent_decisions": history})
	return true
}

// solarOwnsHost reports whether an active solar-charge config drives host.
func (s *Server) solarOwnsHost(host string) bool { return solarCharge.ownsHost(s, host) }
