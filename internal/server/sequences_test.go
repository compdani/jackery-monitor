package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/pocketbase/pocketbase/core"
)

type recordingSwitch struct {
	mu    sync.Mutex
	calls []string
	at    []time.Time
}

func (r *recordingSwitch) SetPower(_ context.Context, host string, on bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, fmt.Sprintf("%s=%v", host, on))
	r.at = append(r.at, time.Now())
	return nil
}
func (r *recordingSwitch) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestGeneralRuleRunsSequenceOnEdge(t *testing.T) {
	s, _ := testServer(t)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	row := map[string]any{"id": "g", "name": "low", "enabled": true,
		"match": "any",
		"conditions": []any{
			map[string]any{"source": "device", "device_sn": "A", "metric": "battery_percent", "operator": "<=", "value": 5.0},
			map[string]any{"source": "device", "device_sn": "B", "metric": "battery_percent", "operator": "<=", "value": 5.0},
		},
		"actions": []any{
			map[string]any{"kind": "kasa", "kasa_host": "p1", "on": false},
			map[string]any{"kind": "wait", "seconds": 0.2},
			map[string]any{"kind": "kasa", "kasa_host": "p2", "on": false},
		}}
	if err := s.Store.Put("automation_rules", "g", "", row); err != nil {
		t.Fatal(err)
	}
	s.evaluateRules(context.Background(), "A", map[string]any{"battery_percent": 50.0})
	s.evaluateRules(context.Background(), "B", map[string]any{"battery_percent": 4.0})
	waitFor(t, func() bool { return len(sw.snapshot()) == 2 })
	if got := sw.snapshot(); got[0] != "p1=false" || got[1] != "p2=false" {
		t.Fatal(got)
	}
	if gap := sw.at[1].Sub(sw.at[0]); gap < 150*time.Millisecond {
		t.Fatalf("wait step not honored: %v", gap)
	}
	waitFor(t, func() bool { return !s.controllers.runs.running("g") })
	// Still low: no second firing until the condition clears.
	s.evaluateRules(context.Background(), "B", map[string]any{"battery_percent": 3.0})
	s.evaluateRules(context.Background(), "B", map[string]any{"battery_percent": 40.0})
	s.evaluateRules(context.Background(), "B", map[string]any{"battery_percent": 2.0})
	waitFor(t, func() bool { return len(sw.snapshot()) == 4 })
	steps, _ := s.Store.List("automation_decisions", "", 0, 0)
	n := 0
	for _, r := range steps {
		if r["trigger"] == "rule_step" && r["executed"] == true {
			n++
		}
	}
	if n != 6 {
		t.Fatalf("expected 6 logged steps, got %d", n)
	}
}

func TestRuleSequenceCancelledByDisable(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	body := `{"id":"c","name":"slow","conditions":[{"source":"device","device_sn":"A","metric":"battery_percent","operator":"<","value":10}],
	 "actions":[{"kind":"kasa","kasa_host":"p1","on":false},{"kind":"wait","seconds":60},{"kind":"kasa","kasa_host":"p2","on":false}]}`
	v := contractJSON(t, h, "POST", "/api/automation/rules", body, token, 200)
	if !strings.Contains(v["rule"].(map[string]any)["summary"].(string), "wait 60s") {
		t.Fatal(v)
	}
	s.evaluateRules(context.Background(), "A", map[string]any{"battery_percent": 5.0})
	waitFor(t, func() bool { return len(sw.snapshot()) == 1 })
	contractJSON(t, h, "POST", "/api/automation/rules/disable", `{"rule_ids":["c"]}`, token, 200)
	waitFor(t, func() bool { return !s.controllers.runs.running("c") })
	time.Sleep(50 * time.Millisecond)
	if got := sw.snapshot(); len(got) != 1 {
		t.Fatalf("second step ran after disable: %v", got)
	}
}

func TestRuleRouteValidationAndRunNow(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	contractJSON(t, h, "POST", "/api/automation/rules", `{"conditions":[{"source":"device","metric":"battery_percent","operator":"<","value":5}],"actions":[{"kind":"wait","seconds":5}]}`, token, 400)
	contractJSON(t, h, "POST", "/api/automation/rules", `{"conditions":[{"source":"device","metric":"battery_percent","operator":"<","value":5}],"actions":[{"kind":"output","device_sn":"siseli:1","port":"ac","on":false}]}`, token, 400)
	// Legacy bodies still work.
	contractJSON(t, h, "POST", "/api/automation/rules", `{"id":"l","operator":"<","value":20,"action":"on","kasa_host":"fake"}`, token, 200)
	contractJSON(t, h, "POST", "/api/automation/rules", `{"id":"m","conditions":[{"source":"tesla","metric":"charging","operator":"=","value":1}],"actions":[{"kind":"kasa","kasa_host":"p9","on":true}]}`, token, 200)
	contractJSON(t, h, "POST", "/api/automation/rules/m/run", ``, token, 202)
	waitFor(t, func() bool { return len(sw.snapshot()) == 1 })
	if sw.snapshot()[0] != "p9=true" {
		t.Fatal(sw.snapshot())
	}
}

func TestRuleCooldown(t *testing.T) {
	s, _ := testServer(t)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	row := map[string]any{"id": "cd", "enabled": true, "cooldown_s": 3600.0,
		"conditions": []any{map[string]any{"source": "device", "device_sn": "A", "metric": "battery_percent", "operator": "<", "value": 10.0}},
		"actions":    []any{map[string]any{"kind": "kasa", "kasa_host": "p", "on": true}}}
	_ = s.Store.Put("automation_rules", "cd", "", row)
	ctx := context.Background()
	s.evaluateRules(ctx, "A", map[string]any{"battery_percent": 5.0})
	waitFor(t, func() bool { return len(sw.snapshot()) == 1 && !s.controllers.runs.running("cd") })
	s.evaluateRules(ctx, "A", map[string]any{"battery_percent": 50.0})
	s.evaluateRules(ctx, "A", map[string]any{"battery_percent": 5.0})
	time.Sleep(50 * time.Millisecond)
	if len(sw.snapshot()) != 1 {
		t.Fatal("fired again inside the cooldown")
	}
}

func TestStaleTelemetryNeverMatches(t *testing.T) {
	s, _ := testServer(t)
	s.controllers.latest.put("A", map[string]any{"battery_percent": 1.0})
	s.controllers.latest.mu.Lock()
	e := s.controllers.latest.by["A"]
	e.at = time.Now().Add(-conditionMaxAge - time.Minute)
	s.controllers.latest.by["A"] = e
	s.controllers.latest.mu.Unlock()
	if _, ok := s.deviceMetric("A", "battery_percent"); ok {
		t.Fatal("stale reading used")
	}
	s.controllers.latest.put("J", map[string]any{"output_power_w": 0.0, "siseli_output_w": 1215.0})
	if v, _ := s.deviceMetric("J", "output_power_w"); v != 1215 {
		t.Fatalf("siseli output should come from siseli_output_w, got %v", v)
	}
}

func TestDecideTopologyExplorer(t *testing.T) {
	c := topologyConfig{Connection: "explorer", ExplorerSN: "X", FeederSN: "siseli:J"}.normalized()
	socs := map[string]float64{}
	soc := func(sn string) (float64, bool) { v, ok := socs[sn]; return v, ok }
	run := func(st topologyState, loadOn bool) topologyDecision {
		return decideTopology(c, st, soc, loadOn, true, true, true)
	}
	socs["X"], socs["siseli:J"] = 25, 80
	if d := run(topologyState{}, false); d.feed != "on" || d.stop {
		t.Fatalf("Explorer below feed start should start the feed: %+v", d)
	}
	socs["siseli:J"] = 41
	if d := run(topologyState{}, false); d.feed != "" {
		t.Fatalf("JJN within hysteresis of its floor must not start the feed: %+v", d)
	}
	socs["siseli:J"] = 40
	if d := run(topologyState{}, true); d.feed != "off" || d.stop {
		t.Fatalf("JJN at floor stops the feed, Explorer continues: %+v", d)
	}
	socs["X"] = 10
	d := run(topologyState{}, false)
	if !d.stop {
		t.Fatalf("Explorer at floor stops the car: %+v", d)
	}
	steps := c.stopSteps(true)
	if steps[0].Command != "charge_stop" || steps[1].Kind != automation.ActionWait || steps[1].Seconds != 30 || steps[2].DeviceSN != "X" || *steps[2].On {
		t.Fatalf("stop sequence %+v", steps)
	}
	if d := run(topologyState{Stopped: true}, false); d.stop || d.rearm {
		t.Fatalf("no repeat while stopped: %+v", d)
	}
	socs["X"] = 14
	if d := run(topologyState{Stopped: true}, false); !d.rearm {
		t.Fatalf("re-arms above floor + hysteresis: %+v", d)
	}
	// Unplugged: idle and re-arm; turn off a feed this controller started.
	d = decideTopology(c, topologyState{Stopped: true, FeedingByUs: true}, soc, true, true, false, true)
	if !d.rearm || d.feed != "off" || d.stop {
		t.Fatalf("unplugged: %+v", d)
	}
	// Stale Explorer data: do nothing.
	delete(socs, "X")
	if d := run(topologyState{}, true); d.stop || d.feed != "" {
		t.Fatalf("stale data must not act: %+v", d)
	}
}

func TestDecideTopologyDelta(t *testing.T) {
	c := topologyConfig{Connection: "delta", DeltaSN: "ecoflow:D", FeederSN: "siseli:J"}.normalized()
	socs := map[string]float64{"ecoflow:D": 50, "siseli:J": 60}
	soc := func(sn string) (float64, bool) { v, ok := socs[sn]; return v, ok }
	if d := decideTopology(c, topologyState{}, soc, false, false, false, false); d.stop {
		t.Fatal("both above floors")
	}
	socs["siseli:J"] = 39
	d := decideTopology(c, topologyState{}, soc, false, false, false, false)
	if !d.stop {
		t.Fatal("JJN below floor stops the car (Tesla state unknown)")
	}
	steps := c.stopSteps(false)
	if last := steps[len(steps)-1]; last.DeviceSN != "ecoflow:D" || last.Port != "ac" || *last.On {
		t.Fatalf("delta stop sequence %+v", steps)
	}
	if err := (topologyConfig{Connection: "delta"}).normalized().validate(); err == nil {
		t.Fatal("delta without delta_sn")
	}
}

func TestTopologyOwnsPortsAgainstRules(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	contractJSON(t, h, "POST", "/api/automation/topology", `{"tesla_connection":"explorer","explorer_sn":"X","feeder_sn":"siseli:J"}`, token, 200)
	err := s.runAction(context.Background(), "rule", automation.Action{Kind: automation.ActionOutput, DeviceSN: "X", Port: "ac", On: automation.Bool(false)})
	if err == nil || statusOf(err, 0) != 409 {
		t.Fatalf("rule should not drive a topology port: %v", err)
	}
	err = s.runAction(context.Background(), "rule", automation.Action{Kind: automation.ActionSiseliLoad, DeviceSN: "siseli:J", On: automation.Bool(true)})
	if statusOf(err, 0) != 409 {
		t.Fatalf("rule should not drive the feeder load: %v", err)
	}
	v := contractJSON(t, h, "GET", "/api/automation/topology", "", token, 200)
	if v["config"].(map[string]any)["feeder_floor_pct"] != 40.0 {
		t.Fatal(v)
	}
	contractJSON(t, h, "POST", "/api/automation/topology", `{"tesla_connection":"explorer"}`, token, 400)
}

func TestFeedTransferSplitsExplorerSolar(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	contractJSON(t, h, "POST", "/api/automation/topology", `{"tesla_connection":"none","explorer_sn":"X","feeder_sn":"siseli:525039200608948225"}`, token, 200)
	if s.feedTransfer("X", 1182) != 0 {
		t.Fatal("load state unknown: no transfer")
	}
	s.fleet.siseli.mu.Lock()
	s.fleet.siseli.loadIntent = map[string]loadIntent{"siseli:525039200608948225": {On: true, TS: time.Now()}}
	s.fleet.siseli.mu.Unlock()
	s.controllers.latest.put("siseli:525039200608948225", map[string]any{"siseli_output_w": 1215.0, "output_power_w": 0.0})
	if got := s.feedTransfer("X", 1182); got != 1182 {
		t.Fatalf("transfer capped at the Explorer's input, got %v", got)
	}
	if got := s.feedTransfer("X", 2000); got != 1215 {
		t.Fatalf("transfer capped at JJN's output, got %v", got)
	}
	if s.feedTransfer("OTHER", 1000) != 0 {
		t.Fatal("only the linked Explorer")
	}
}

func TestOnceRuleDisarmsAfterFiring(t *testing.T) {
	s, _ := testServer(t)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	row := map[string]any{"id": "o", "enabled": true, "once": true,
		"conditions": []any{map[string]any{"source": "device", "device_sn": "A", "metric": "battery_percent", "operator": "<", "value": 10.0}},
		"actions":    []any{map[string]any{"kind": "kasa", "kasa_host": "p", "on": true}}}
	_ = s.Store.Put("automation_rules", "o", "", row)
	ctx := context.Background()
	s.evaluateRules(ctx, "A", map[string]any{"battery_percent": 5.0})
	waitFor(t, func() bool { return len(sw.snapshot()) == 1 && !s.controllers.runs.running("o") })
	got, _ := s.Store.Get("automation_rules", "o")
	if got["enabled"] != false {
		t.Fatalf("once rule should disarm: %v", got)
	}
	s.evaluateRules(ctx, "A", map[string]any{"battery_percent": 50.0})
	s.evaluateRules(ctx, "A", map[string]any{"battery_percent": 5.0})
	time.Sleep(50 * time.Millisecond)
	if len(sw.snapshot()) != 1 {
		t.Fatal("disarmed rule fired again")
	}
}

func TestTeslaSessionArmsRulesAndEndsOnFire(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	row := map[string]any{"id": "stop", "name": "Explorer floor", "enabled": false,
		"conditions": []any{map[string]any{"source": "device", "device_sn": "X", "metric": "battery_percent", "operator": "<=", "value": 10.0}},
		"actions":    []any{map[string]any{"kind": "kasa", "kasa_host": "p", "on": false}}}
	_ = s.Store.Put("automation_rules", "stop", "", row)
	v := contractJSON(t, h, "POST", "/api/tesla/session/start", `{"source_sn":"X","rule_ids":["stop"]}`, token, 200)
	if v["active"] != true {
		t.Fatal(v)
	}
	contractJSON(t, h, "POST", "/api/tesla/session/start", `{"source_sn":"X","rule_ids":["stop"]}`, token, 409)
	if r, _ := s.Store.Get("automation_rules", "stop"); r["enabled"] != true {
		t.Fatal("session should arm its rules")
	}
	time.Sleep(1100 * time.Millisecond) // the entry needs a positive span
	s.evaluateRules(context.Background(), "X", map[string]any{"battery_percent": 9.0})
	waitFor(t, func() bool { return !s.teslaSession().Active })
	sess := s.teslaSession()
	if r, _ := s.Store.Get("automation_rules", "stop"); r["enabled"] != false {
		t.Fatal("session end should disarm its rules")
	}
	entry, err := s.Store.Get(chargeEntries, sess.EntryID)
	if err != nil || entry["pending"] != true || entry["source_sn"] != "X" {
		t.Fatalf("pending entry %v %v", entry, err)
	}
	// Filling in the kWh clears pending.
	entry["charged_kwh"] = 7.5
	b, _ := json.Marshal(entry)
	saved := contractJSON(t, h, "POST", "/api/tesla/charge_entries", string(b), token, 200)
	if saved["entry"].(map[string]any)["pending"] == true {
		t.Fatal(saved)
	}
	contractJSON(t, h, "POST", "/api/tesla/session/end", ``, token, 409)
}

// Shutdown interrupts a waiting sequence, records it, and leaves the Tesla
// session running with its rules armed.
func TestShutdownInterruptsSequenceAndKeepsTeslaSession(t *testing.T) {
	s, _ := testServer(t)
	s.initControllers()
	sw := &recordingSwitch{}
	s.controllers.engine.Switch = sw
	row := map[string]any{"id": "w", "name": "slow", "enabled": true,
		"conditions": []any{map[string]any{"source": "device", "device_sn": "A", "metric": "battery_percent", "operator": "<", "value": 10.0}},
		"actions":    []any{map[string]any{"kind": "kasa", "kasa_host": "p", "on": true}, map[string]any{"kind": "wait", "seconds": 60.0}}}
	if err := s.Store.Put("automation_rules", "w", "", row); err != nil {
		t.Fatal(err)
	}
	if _, err := s.startTeslaSession("A", []string{"w"}); err != nil {
		t.Fatal(err)
	}
	s.evaluateRules(t.Context(), "A", map[string]any{"battery_percent": 5.0})
	waitFor(t, func() bool { return len(sw.snapshot()) == 1 })
	began := time.Now()
	if err := s.Store.App.OnTerminate().Trigger(&core.TerminateEvent{App: s.Store.App}); err != nil {
		t.Fatal(err)
	}
	if time.Since(began) > 3*time.Second || s.controllers.runs.running("w") {
		t.Fatal("sequence still running after shutdown")
	}
	got, _ := s.Store.Get("automation_rules", "w")
	if !s.teslaSession().Active || got["enabled"] != true || got["last_error"] == nil {
		t.Fatal(s.teslaSession(), got)
	}
	if s.controllers.runs.start(t.Context(), "late", func(context.Context) {}) {
		t.Fatal("a run started after shutdown")
	}
}

type topologyCloud struct {
	mu   sync.Mutex
	fail bool
	offs []any
}

func (c *topologyCloud) Call(_ context.Context, method string, p map[string]any) (map[string]any, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if method == "set_output" {
		c.offs = append(c.offs, p["on"])
	}
	if c.fail {
		return nil, errors.New("offline")
	}
	return map[string]any{"ok": true}, nil
}

// The car can't be reached (no Tesla configured): the port is turned off
// without the delay, and retried without the car until that works.
func TestTopologyCutsPowerWhenTheCarCannotBeStopped(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	cloud := &topologyCloud{fail: true}
	s.Cloud = cloud
	contractJSON(t, h, "POST", "/api/automation/topology", `{"tesla_connection":"explorer","explorer_sn":"X","stop_delay_s":600}`, token, 200)
	s.controllers.latest.put("X", map[string]any{"battery_percent": 5.0})
	tick := func(offs int) topologyState {
		t.Helper()
		if err := s.topologyTick(t.Context()); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool { return !s.topologyBusy() })
		cloud.mu.Lock()
		defer cloud.mu.Unlock()
		if len(cloud.offs) != offs || cloud.offs[offs-1] != false {
			t.Fatalf("port commands %v, want %d", cloud.offs, offs)
		}
		return s.topologyState()
	}
	if st := tick(1); st.Stopped || !st.CutPending || !strings.Contains(st.LastError, "offline") {
		t.Fatalf("failed cut must stay pending: %+v", st)
	}
	cloud.mu.Lock()
	cloud.fail = false
	cloud.mu.Unlock()
	if st := tick(2); !st.Stopped || st.CutPending || st.LastError != "" {
		t.Fatalf("retry should finish the stop: %+v", st)
	}
	tick(2) // nothing more to do while stopped
	tried := 0
	steps, _ := s.Store.List("automation_decisions", "X", 0, 0)
	for _, r := range steps {
		if r["kind"] == string(automation.ActionTesla) {
			tried++
		}
	}
	if tried != 1 || len(steps) != 3 {
		t.Fatalf("car called %d times in %d steps", tried, len(steps))
	}
	// First try: the car fails but the port works.
	contractJSON(t, h, "POST", "/api/automation/topology/reset", "", token, 200)
	if st := tick(3); !st.Stopped || st.CutPending || !strings.Contains(st.LastError, "step 1") {
		t.Fatalf("%+v", st)
	}
}
