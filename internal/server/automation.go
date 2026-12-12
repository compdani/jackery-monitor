package server

import (
	"context"
	"encoding/json"
	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/devices"
	"github.com/compdani/jackery-monitor/internal/kasa"
	"github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/pocketbase/pocketbase/core"
	"net/http"
	"strings"
	"sync"
	"time"
)

type controllerRuntime struct {
	mu     sync.Mutex
	once   sync.Once
	engine automation.Engine
	client *kasa.Client
	latest latestTelemetry
	runs   sequenceRuns
	// sessionMu serializes Tesla session start/end.
	sessionMu sync.Mutex
}

func (s *Server) initControllers() {
	s.controllers.once.Do(func() {
		client := kasa.NewClient(func() *kasa.Credentials {
			m, e := s.Store.Secret(s.Key, "kasa")
			if e != nil {
				return nil
			}
			return &kasa.Credentials{Email: str(m, "email"), Password: str(m, "password")}
		})
		if s.FleetIO.Kasa != nil {
			client.Backend = s.FleetIO.Kasa
		}
		s.controllers.client = client
		s.controllers.engine.Switch = devices.KasaSwitch{Client: client}
	})
}

// latestTelemetry is the most recent observation of every device, for rule
// and controller conditions that look at devices other than the one that
// just reported.
type latestTelemetry struct {
	mu sync.Mutex
	by map[string]teleEntry
}
type teleEntry struct {
	tele map[string]any
	at   time.Time
}

// conditionMaxAge is how old a reading may be before conditions on it stop
// matching; stale data never fires a rule.
const conditionMaxAge = 15 * time.Minute

func (l *latestTelemetry) put(sn string, tele map[string]any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.by == nil {
		l.by = map[string]teleEntry{}
	}
	l.by[sn] = teleEntry{tele, time.Now()}
}

// get returns sn's telemetry when it is younger than maxAge.
func (l *latestTelemetry) get(sn string, maxAge time.Duration) (map[string]any, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.by[sn]
	if !ok || time.Since(e.at) > maxAge {
		return nil, false
	}
	return e.tele, true
}

// metricValue reads a metric from telemetry. Siseli reports its real load
// in siseli_output_w (its output_power_w is 0).
func metricValue(tele map[string]any, metric string) (float64, bool) {
	if metric == "output_power_w" {
		if v, ok := tele["siseli_output_w"].(float64); ok {
			return v, true
		}
	}
	v, ok := tele[metric].(float64)
	return v, ok
}

// deviceMetric returns a fresh metric for sn ("" is the active device).
func (s *Server) deviceMetric(sn, metric string) (float64, bool) {
	if sn == automation.ActiveDevice {
		sn = s.live.activeSerial()
	}
	tele, ok := s.controllers.latest.get(sn, conditionMaxAge)
	if !ok {
		return 0, false
	}
	return metricValue(tele, metric)
}

// teslaMetric reads the Tesla poller's last charge sample when fresh.
func (s *Server) teslaMetric(metric string) (float64, bool) {
	sample := s.teslaSvc().LastSample()
	if sample == nil || time.Since(time.Unix(sample.TS, 0)) > conditionMaxAge {
		return 0, false
	}
	b := func(v bool) float64 {
		if v {
			return 1
		}
		return 0
	}
	switch metric {
	case "battery_level":
		return float64(sample.BatteryLevel), true
	case "charging":
		return b(sample.Charging()), true
	case "plugged_in":
		return b(sample.PluggedIn()), true
	}
	return 0, false
}

func (s *Server) ruleLookup(c automation.Condition) (float64, bool) {
	if c.Source == automation.SourceTesla {
		return s.teslaMetric(c.Metric)
	}
	return s.deviceMetric(c.DeviceSN, c.Metric)
}

// evaluateRules records sn's telemetry and evaluates the rules it can affect.
func (s *Server) evaluateRules(ctx context.Context, sn string, tele map[string]any) {
	s.controllers.latest.put(sn, tele)
	active := s.live.activeSerial() == sn
	s.evaluateRuleSet(ctx, sn, func(sp automation.Spec) bool { return sp.Touches(sn, active) })
}

// evaluateRuleSet evaluates every enabled rule that filter selects and fires
// those that just became true. Legacy rules switch their plug inline, as
// they always have; general rules run their sequence in the background.
func (s *Server) evaluateRuleSet(ctx context.Context, sn string, filter func(automation.Spec) bool) {
	s.controllers.mu.Lock()
	defer s.controllers.mu.Unlock()
	s.initControllers()
	rows, e := s.Store.List("automation_rules", "", 0, 1000)
	if e != nil {
		return
	}
	for _, row := range rows {
		b, e := json.Marshal(row)
		if e != nil {
			continue
		}
		var rule automation.Rule
		if json.Unmarshal(b, &rule) != nil || rule.Validate() != nil {
			continue
		}
		if rule.IsLegacy() && (s.smartOwnsHost(rule.Host) || s.solarOwnsHost(rule.Host)) {
			continue
		}
		persist := func() {
			if err := s.Store.Put("automation_rules", rule.ID, rule.DeviceSN, row); err != nil {
				s.Store.App.Logger().Error("persist rule edge", "error", err)
			}
		}
		if !rule.Enabled {
			if row["last_state"] != nil {
				row["last_state"] = nil
				persist()
			}
			continue
		}
		spec := rule.Spec()
		if filter != nil && !filter(spec) {
			continue
		}
		if !spec.Matches(s.ruleLookup) {
			if row["last_state"] != false {
				row["last_state"] = false
				persist()
			}
			continue
		}
		if row["last_state"] == true {
			continue
		}
		now := float64(time.Now().Unix())
		if spec.CooldownS > 0 && now-num.FloatFrom(row, "last_fired") < spec.CooldownS {
			continue
		}
		fireSN := sn
		if rule.DeviceSN != "" {
			fireSN = rule.DeviceSN
		}
		if spec.Legacy {
			soc, _ := s.deviceMetric(rule.DeviceSN, "battery_percent")
			err := s.runAction(ctx, "rule", spec.Actions[0])
			if err != nil {
				row["last_error"] = err.Error()
			} else {
				row["last_state"], row["last_fired"], row["last_error"] = true, now, nil
				if rule.Once {
					row["enabled"], row["disarmed_at"] = false, now
				}
				record := map[string]any{"id": store.ID(), "ts": now, "fired_at": now, "rule_id": rule.ID, "rule_name": rule.Name, "action": rule.Action, "kasa_host": rule.Host, "jackery_sn": fireSN, "soc_at_fire": soc, "trigger": "soc", "operator": rule.Operator, "threshold": rule.Value}
				if err := s.Store.Put("automation_decisions", str(record, "id"), fireSN, record); err != nil {
					s.Store.App.Logger().Error("persist rule firing", "error", err)
				}
			}
			persist()
			if err == nil && s.teslaSession().ownsRule(rule.ID) {
				s.controllers.runs.start(context.WithoutCancel(ctx), "tesla_session:"+rule.ID, func(rctx context.Context) {
					s.teslaSessionRuleFired(rctx, rule.ID)
				})
			}
			continue
		}
		s.fireRule(ctx, rule, spec, fireSN, row, now)
		persist()
	}
}

// fireRule marks the rule fired and starts its sequence in the background.
func (s *Server) fireRule(ctx context.Context, rule automation.Rule, spec automation.Spec, sn string, row map[string]any, now float64) {
	meta := sequenceMeta{controller: "rule", id: rule.ID, name: rule.Name, deviceSN: sn, reason: spec.Summary()}
	started := s.controllers.runs.start(context.WithoutCancel(ctx), rule.ID, func(rctx context.Context) {
		err := s.runSequence(rctx, "rule", meta, spec.Actions)
		// A shutdown interrupts the steps; the session and its rules stay armed.
		if err == nil || !s.controllers.runs.stopping() {
			defer s.teslaSessionRuleFired(rctx, rule.ID)
		}
		s.controllers.mu.Lock()
		defer s.controllers.mu.Unlock()
		cur, gerr := s.Store.Get("automation_rules", rule.ID)
		if gerr != nil {
			return
		}
		if err != nil {
			cur["last_error"] = err.Error()
		} else {
			cur["last_error"] = nil
		}
		cur["last_run_finished"] = float64(time.Now().Unix())
		if perr := s.Store.Put("automation_rules", rule.ID, rule.DeviceSN, cur); perr != nil {
			s.Store.App.Logger().Error("persist rule result", "error", perr)
		}
	})
	if !started {
		return
	}
	row["last_state"], row["last_fired"], row["last_error"] = true, now, nil
	if rule.Once {
		row["enabled"], row["disarmed_at"] = false, now
	}
	record := map[string]any{"id": store.ID(), "ts": now, "fired_at": now, "decided_at": now, "controller": "rule", "rule_id": rule.ID, "rule_name": rule.Name, "trigger": "conditions", "reason": spec.Summary(), "steps": len(spec.Actions), "jackery_sn": sn}
	if err := s.Store.Put("automation_decisions", str(record, "id"), sn, record); err != nil {
		s.Store.App.Logger().Error("persist rule firing", "error", err)
	}
}

// RulesLoop re-evaluates rules with Tesla conditions (which change without
// a device observation) and runs the Tesla topology controller.
func (s *Server) RulesLoop(ctx context.Context) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		s.evaluateRuleSet(ctx, "", func(sp automation.Spec) bool { return sp.UsesTesla() })
		if err := s.topologyTick(ctx); err != nil {
			s.Store.App.Logger().Error("tesla topology tick", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (s *Server) automationRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	const base = "/api/automation/rules"
	if r.URL.Path != base && !strings.HasPrefix(r.URL.Path, base+"/") {
		return false
	}
	s.controllers.mu.Lock()
	defer s.controllers.mu.Unlock()
	if r.URL.Path == base+"/disable" && r.Method == "POST" {
		ids, ok := b["rule_ids"].([]any)
		if !ok {
			fail(w, 400, "rule_ids must be a list")
			return true
		}
		disabled := []string{}
		err := s.Store.App.RunInTransaction(func(app core.App) error {
			st := &store.Store{App: app}
			for _, value := range ids {
				id, ok := value.(string)
				if !ok {
					continue
				}
				row, err := st.Get("automation_rules", id)
				if isMissing(err) {
					continue
				}
				if err != nil {
					return err
				}
				if row["enabled"] == false {
					continue
				}
				row["enabled"], row["last_state"] = false, nil
				s.controllers.runs.cancel(id)
				if err = st.Put("automation_rules", id, str(row, "jackery_device_sn"), row); err != nil {
					return err
				}
				disabled = append(disabled, id)
			}
			return nil
		})
		if err != nil {
			storageError(w, err)
		} else {
			jsonOut(w, 200, map[string]any{"ok": true, "disabled": disabled})
		}
		return true
	}
	if strings.HasSuffix(r.URL.Path, "/history") && r.Method == "GET" {
		s.ruleHistory(w, r, strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, base+"/"), "/history"))
		return true
	}
	id := strings.TrimPrefix(r.URL.Path, base+"/")
	if r.URL.Path == base {
		switch r.Method {
		case "GET":
			rows, e := s.Store.List("automation_rules", "", 0, 1000)
			if e != nil {
				storageError(w, e)
			} else {
				jsonOut(w, 200, map[string]any{"rules": rows})
			}
			return true
		case "POST":
			_, hasConds := b["conditions"]
			_, hasActs := b["actions"]
			general := hasConds || hasActs
			if !general {
				if trigger := str(b, "trigger"); trigger != "" && trigger != "battery_percent" {
					fail(w, 400, "unsupported trigger")
					return true
				}
				if _, ok := b["value"].(float64); !ok {
					fail(w, 400, "numeric value required")
					return true
				}
				b["kasa_host"] = strings.TrimSpace(str(b, "kasa_host"))
				b["trigger"] = "battery_percent"
			} else {
				b["trigger"] = "conditions"
			}
			if _, exists := b["enabled"]; !exists {
				b["enabled"] = true
			}
			if str(b, "name") == "" {
				b["name"] = "Unnamed rule"
			}
			if str(b, "id") == "" {
				b["id"] = store.ID()[:8]
			}
			data, _ := json.Marshal(b)
			var rule automation.Rule
			if err := json.Unmarshal(data, &rule); err != nil {
				fail(w, 400, "invalid automation rule: "+err.Error())
				return true
			}
			if err := rule.Validate(); err != nil {
				fail(w, 400, "invalid automation rule: "+err.Error())
				return true
			}
			if old, err := s.Store.Get("automation_rules", rule.ID); err == nil && b["last_fired"] == nil {
				b["last_fired"] = old["last_fired"]
			}
			// An edit re-arms the rule and stops a sequence still running.
			s.controllers.runs.cancel(rule.ID)
			b["last_state"] = nil
			if general {
				b["summary"] = rule.Spec().Summary()
			}
			if e := s.Store.Put("automation_rules", rule.ID, rule.DeviceSN, b); e != nil {
				storageError(w, e)
			} else {
				jsonOut(w, 200, map[string]any{"ok": true, "rule": b})
			}
			return true
		}
	}
	if rid, ok := strings.CutSuffix(id, "/run"); ok && r.Method == "POST" && !strings.Contains(rid, "/") {
		s.runRuleNow(w, r, rid)
		return true
	}
	if r.Method == "DELETE" && !strings.Contains(id, "/") {
		s.controllers.runs.cancel(id)
		_, lookupErr := s.Store.Get("automation_rules", id)
		existed := lookupErr == nil
		if e := s.Store.Delete("automation_rules", id); e != nil && !isMissing(e) {
			storageError(w, e)
		} else {
			jsonOut(w, 200, map[string]any{"ok": true, "deleted": existed})
		}
		return true
	}
	return false
}

// runRuleNow starts a rule's sequence immediately, ignoring its conditions
// (a manual test). It answers 409 while the rule is already running.
func (s *Server) runRuleNow(w http.ResponseWriter, r *http.Request, id string) {
	row, err := s.Store.Get("automation_rules", id)
	if err != nil {
		storageError(w, err)
		return
	}
	data, _ := json.Marshal(row)
	var rule automation.Rule
	if json.Unmarshal(data, &rule) != nil || rule.Validate() != nil {
		fail(w, 400, "invalid automation rule")
		return
	}
	spec := rule.Spec()
	meta := sequenceMeta{controller: "rule", id: rule.ID, name: rule.Name, deviceSN: rule.DeviceSN, reason: "manual run"}
	if !s.controllers.runs.start(context.WithoutCancel(r.Context()), rule.ID, func(ctx context.Context) {
		if err := s.runSequence(ctx, "rule", meta, spec.Actions); err != nil {
			s.Store.App.Logger().Warn("manual rule run", "rule", rule.ID, "error", err)
		}
	}) {
		fail(w, 409, "rule is already running")
		return
	}
	jsonOut(w, 202, map[string]any{"ok": true, "started": true, "steps": len(spec.Actions)})
}
