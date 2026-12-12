package server

// Tesla charging topology: where the car is plugged in, and the floors that
// protect each battery.
//
//   - "explorer": the Tesla charges from an Explorer, and a Siseli inverter
//     (JJN) can feed that Explorer through its Load output. JJN feeds the
//     Explorer when the Explorer runs low, stops at JJN's floor, and the
//     Explorer keeps charging the car until its own floor; then the car is
//     told to stop and, after a delay, the Explorer's port turns off.
//   - "delta": the Tesla charges from the Delta linked to JJN. The Delta's AC
//     port is the only cut-off, so the car stops when JJN or the Delta reaches
//     its floor, and the Delta's AC turns off after a delay.
//
// The feed link (explorer_sn fed by feeder_sn) also drives energy
// accounting: while the feeder's Load is on, the Explorer's input from it is
// an internal transfer, not solar.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
)

const (
	topologyKey      = "tesla_topology"
	topologyStateKey = "tesla_topology_state"
	topologyRunKey   = "tesla_topology"
)

type topologyConfig struct {
	Connection   string  `json:"tesla_connection"` // none | explorer | delta
	ExplorerSN   string  `json:"explorer_sn"`
	ExplorerPort string  `json:"explorer_port"`
	FeederSN     string  `json:"feeder_sn"`
	DeltaSN      string  `json:"delta_sn"`
	DeltaPort    string  `json:"delta_port"`
	FeederFloor  float64 `json:"feeder_floor_pct"`
	ExplorerFlr  float64 `json:"explorer_floor_pct"`
	DeltaFloor   float64 `json:"delta_floor_pct"`
	FeedStart    float64 `json:"feed_start_explorer_pct"`
	FeedStop     float64 `json:"feed_stop_explorer_pct"` // 0: feed until JJN's floor
	StopDelayS   float64 `json:"stop_delay_s"`
	Hysteresis   float64 `json:"hysteresis_pct"`
	FeedLink     *bool   `json:"feed_link"` // count feeder → Explorer as transfer
}

func (c topologyConfig) normalized() topologyConfig {
	if c.Connection != "explorer" && c.Connection != "delta" {
		c.Connection = "none"
	}
	if c.ExplorerPort == "" {
		c.ExplorerPort = "ac"
	}
	if c.DeltaPort == "" {
		c.DeltaPort = "ac"
	}
	def := func(v *float64, d float64) {
		if *v <= 0 || math.IsNaN(*v) {
			*v = d
		}
	}
	def(&c.FeederFloor, 40)
	def(&c.ExplorerFlr, 10)
	def(&c.DeltaFloor, 10)
	def(&c.FeedStart, 30)
	def(&c.StopDelayS, 30)
	def(&c.Hysteresis, 3)
	if c.FeedLink == nil {
		c.FeedLink = automation.Bool(true)
	}
	return c
}

func (c topologyConfig) validate() error {
	for _, v := range []float64{c.FeederFloor, c.ExplorerFlr, c.DeltaFloor, c.FeedStart, c.FeedStop, c.Hysteresis} {
		if v < 0 || v > 100 {
			return errors.New("percentages must be 0-100")
		}
	}
	if c.StopDelayS > automation.MaxWaitSeconds {
		return fmt.Errorf("stop delay must be at most %d seconds", automation.MaxWaitSeconds)
	}
	switch c.Connection {
	case "explorer":
		if c.ExplorerSN == "" {
			return errors.New("explorer_sn required")
		}
	case "delta":
		if c.DeltaSN == "" {
			return errors.New("delta_sn required")
		}
	}
	if c.FeedStop > 0 && c.FeedStop <= c.FeedStart {
		return errors.New("feed stop % must be above feed start %")
	}
	return nil
}

type topologyState struct {
	Stopped   bool    `json:"stopped"`
	StoppedAt float64 `json:"stopped_at,omitempty"`
	// CutPending means the last stop could not turn the port off; the next
	// tick retries only that, without calling the car again.
	CutPending   bool    `json:"cut_pending,omitempty"`
	FeedingByUs  bool    `json:"feeding_by_controller"`
	LastReason   string  `json:"last_reason"`
	LastDecided  float64 `json:"last_decided_at"`
	LastError    string  `json:"last_error,omitempty"`
	LastActionAt float64 `json:"last_action_at,omitempty"`
}

func (s *Server) topologyConfig() topologyConfig {
	var c topologyConfig
	if raw, err := s.Store.Get("settings", topologyKey); err == nil {
		_ = fromMap(raw, &c)
	}
	return c.normalized()
}

func (s *Server) topologyState() topologyState {
	var st topologyState
	if raw, err := s.Store.Get("settings", topologyStateKey); err == nil {
		_ = fromMap(raw, &st)
	}
	return st
}

func (s *Server) saveTopologyState(st topologyState) {
	m, err := toMap(st)
	if err == nil {
		err = s.Store.Put("settings", topologyStateKey, "", m)
	}
	if err != nil {
		s.Store.App.Logger().Error("persist tesla topology state", "error", err)
	}
}

// topologyOwnsPort reports whether the active topology drives sn's port, so
// plain rules leave it alone.
func (s *Server) topologyOwnsPort(sn, port string) bool {
	c := s.topologyConfig()
	switch c.Connection {
	case "explorer":
		return sameHost(sn, c.ExplorerSN) && port == c.ExplorerPort
	case "delta":
		return sameHost(sn, c.DeltaSN) && port == c.DeltaPort
	}
	return false
}

// topologyOwnsLoad reports whether the active topology drives sn's Load.
func (s *Server) topologyOwnsLoad(sn string) bool {
	c := s.topologyConfig()
	return c.Connection == "explorer" && c.FeederSN != "" && sameHost(sn, c.FeederSN)
}

// topologyBusy reports whether the controller's stop sequence is running.
func (s *Server) topologyBusy() bool { return s.controllers.runs.running(topologyRunKey) }

// feedTransfer returns the watts of sn's solar input that came from its
// feeder (0 when sn has no active feed link or the feeder's Load is off).
func (s *Server) feedTransfer(sn string, solarW float64) float64 {
	c := s.topologyConfig()
	if c.FeedLink == nil || !*c.FeedLink || c.ExplorerSN == "" || c.FeederSN == "" || !sameHost(sn, c.ExplorerSN) || solarW <= 0 {
		return 0
	}
	if on, ok := s.siseliLoadOn(c.FeederSN); !ok || !on {
		return 0
	}
	tele, ok := s.controllers.latest.get(c.FeederSN, 10*time.Minute)
	if !ok {
		return 0
	}
	feederW, ok := metricValue(tele, "output_power_w")
	if !ok || feederW <= 0 {
		return 0
	}
	return math.Min(solarW, feederW)
}

// topologyDecision is one evaluation: what to do and why.
type topologyDecision struct {
	reason string
	// feed is "on", "off" or "" (leave the feeder's Load alone).
	feed string
	// stop runs the stop sequence.
	stop bool
	// rearm clears Stopped.
	rearm bool
}

// decideTopology is the pure state machine. soc returns a fresh SOC or
// ok=false; plugged is the Tesla's plug state (known=false when unknown).
func decideTopology(c topologyConfig, st topologyState, soc func(string) (float64, bool), loadOn, loadKnown bool, plugged, pluggedKnown bool) topologyDecision {
	if c.Connection == "none" {
		return topologyDecision{reason: "Tesla charging controller off"}
	}
	if pluggedKnown && !plugged {
		d := topologyDecision{reason: "Tesla not plugged in", rearm: st.Stopped}
		if c.Connection == "explorer" && st.FeedingByUs && loadKnown && loadOn {
			d.feed = "off"
			d.reason = "Tesla unplugged; stopping the feed this controller started"
		}
		return d
	}
	h := c.Hysteresis
	switch c.Connection {
	case "explorer":
		ex, ok := soc(c.ExplorerSN)
		if !ok {
			return topologyDecision{reason: "Explorer SOC unavailable or stale"}
		}
		jjn, jjnOK := 0.0, false
		if c.FeederSN != "" {
			jjn, jjnOK = soc(c.FeederSN)
		}
		if st.Stopped {
			if ex > c.ExplorerFlr+h {
				return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%% back above floor %.0f%%; protection re-armed", ex, c.ExplorerFlr), rearm: true}
			}
			d := topologyDecision{reason: fmt.Sprintf("stopped at Explorer floor (%.0f%%)", ex)}
			if loadKnown && loadOn && jjnOK && jjn <= c.FeederFloor {
				d.feed = "off"
			}
			return d
		}
		if ex <= c.ExplorerFlr {
			return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%% ≤ floor %.0f%%: stopping Tesla", ex, c.ExplorerFlr), stop: true, feed: feedOffIf(loadKnown && loadOn && jjnOK && jjn <= c.FeederFloor)}
		}
		if c.FeederSN == "" {
			return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%%; no feeder configured", ex)}
		}
		if !jjnOK || !loadKnown {
			return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%%; feeder state unavailable", ex)}
		}
		if loadOn {
			if jjn <= c.FeederFloor {
				return topologyDecision{reason: fmt.Sprintf("JJN %.0f%% ≤ floor %.0f%%: feed off; Explorer continues to %.0f%%", jjn, c.FeederFloor, c.ExplorerFlr), feed: "off"}
			}
			if c.FeedStop > 0 && ex >= c.FeedStop {
				return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%% ≥ feed stop %.0f%%: feed off", ex, c.FeedStop), feed: "off"}
			}
			return topologyDecision{reason: fmt.Sprintf("JJN feeding Explorer · Explorer %.0f%% · JJN %.0f%% (floor %.0f%%)", ex, jjn, c.FeederFloor)}
		}
		if ex <= c.FeedStart && jjn > c.FeederFloor+h {
			return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%% ≤ %.0f%% and JJN %.0f%% > floor: feed on", ex, c.FeedStart, jjn), feed: "on"}
		}
		return topologyDecision{reason: fmt.Sprintf("Explorer %.0f%% · JJN %.0f%% · not feeding", ex, jjn)}
	case "delta":
		delta, ok := soc(c.DeltaSN)
		if !ok {
			return topologyDecision{reason: "Delta SOC unavailable or stale"}
		}
		jjn, jjnOK := 0.0, false
		if c.FeederSN != "" {
			jjn, jjnOK = soc(c.FeederSN)
		}
		low := delta <= c.DeltaFloor || (jjnOK && jjn <= c.FeederFloor)
		if st.Stopped {
			if delta > c.DeltaFloor+h && (!jjnOK || jjn > c.FeederFloor+h) {
				return topologyDecision{reason: "Delta and JJN back above floors; protection re-armed", rearm: true}
			}
			return topologyDecision{reason: fmt.Sprintf("stopped at floor · Delta %.0f%% · JJN %.0f%%", delta, jjn)}
		}
		if low {
			return topologyDecision{reason: fmt.Sprintf("Delta %.0f%% (floor %.0f%%) · JJN %.0f%% (floor %.0f%%): stopping Tesla", delta, c.DeltaFloor, jjn, c.FeederFloor), stop: true}
		}
		return topologyDecision{reason: fmt.Sprintf("Tesla on Delta · Delta %.0f%% · JJN %.0f%%", delta, jjn)}
	}
	return topologyDecision{reason: "unknown connection"}
}

func feedOffIf(v bool) string {
	if v {
		return "off"
	}
	return ""
}

// stopSteps is the stop sequence for the configured connection.
func (c topologyConfig) stopSteps(feedOff bool) []automation.Action {
	steps := []automation.Action{{Kind: automation.ActionTesla, Command: "charge_stop"}}
	if c.StopDelayS > 0 {
		steps = append(steps, automation.Action{Kind: automation.ActionWait, Seconds: c.StopDelayS})
	}
	switch c.Connection {
	case "explorer":
		steps = append(steps, automation.Action{Kind: automation.ActionOutput, DeviceSN: c.ExplorerSN, Port: c.ExplorerPort, On: automation.Bool(false)})
		if feedOff && c.FeederSN != "" {
			steps = append(steps, automation.Action{Kind: automation.ActionSiseliLoad, DeviceSN: c.FeederSN, On: automation.Bool(false)})
		}
	case "delta":
		steps = append(steps, automation.Action{Kind: automation.ActionOutput, DeviceSN: c.DeltaSN, Port: c.DeltaPort, On: automation.Bool(false)})
	}
	return steps
}

// topologyTick evaluates the controller once and acts on the decision.
func (s *Server) topologyTick(ctx context.Context) error {
	c := s.topologyConfig()
	if c.Connection == "none" || s.topologyBusy() {
		return nil
	}
	st := s.topologyState()
	soc := func(sn string) (float64, bool) { return s.deviceMetric(sn, "battery_percent") }
	loadOn, loadKnown := false, false
	if c.FeederSN != "" {
		loadOn, loadKnown = s.siseliLoadOn(c.FeederSN)
	}
	pv, pluggedKnown := s.teslaMetric("plugged_in")
	d := decideTopology(c, st, soc, loadOn, loadKnown, pv == 1, pluggedKnown)
	now := float64(time.Now().Unix())
	st.LastReason, st.LastDecided = d.reason, now
	if d.rearm {
		st.Stopped, st.StoppedAt = false, 0
	}
	cutOnly := d.stop && st.CutPending
	st.CutPending = false
	meta := sequenceMeta{controller: topologyKey, id: topologyKey, name: "Tesla charging", deviceSN: c.ExplorerSN, reason: d.reason}
	if c.Connection == "delta" {
		meta.deviceSN = c.DeltaSN
	}
	if d.stop {
		st.Stopped, st.StoppedAt, st.LastActionAt = true, now, now
		feedOff := d.feed == "off"
		if feedOff {
			st.FeedingByUs = false
		}
		s.saveTopologyState(st)
		steps := c.stopSteps(feedOff)
		started := s.controllers.runs.start(context.WithoutCancel(ctx), topologyRunKey, func(rctx context.Context) {
			cut, err := s.runTopologyStop(rctx, meta, steps, cutOnly)
			cur := s.topologyState()
			cur.LastError = ""
			if err != nil {
				cur.LastError = err.Error()
			}
			if !cut && (rctx.Err() == nil || s.controllers.runs.stopping()) {
				// The port is still on, so stop again: on the next tick after
				// a failure, or from the start after a restart.
				cur.Stopped, cur.StoppedAt, cur.CutPending = false, 0, rctx.Err() == nil
			}
			s.saveTopologyState(cur)
		})
		if !started && s.controllers.runs.stopping() {
			st.Stopped, st.StoppedAt = false, 0
			s.saveTopologyState(st)
		}
		return nil
	}
	var err error
	if d.feed != "" && c.FeederSN != "" {
		on := d.feed == "on"
		err = s.runSequence(ctx, "topology", meta, []automation.Action{{Kind: automation.ActionSiseliLoad, DeviceSN: c.FeederSN, On: automation.Bool(on)}})
		if err == nil {
			st.FeedingByUs, st.LastActionAt = on, now
		}
	}
	st.LastError = ""
	if err != nil {
		st.LastError = err.Error()
	}
	s.saveTopologyState(st)
	return err
}

// runTopologyStop runs the stop steps. Asking the car to stop is a courtesy:
// when that fails the port is turned off at once, without the delay. cut
// reports whether the port was turned off. cutOnly skips the car and the delay.
func (s *Server) runTopologyStop(ctx context.Context, meta sequenceMeta, steps []automation.Action, cutOnly bool) (cut bool, err error) {
	var failed []string
	for i, a := range steps {
		if cutOnly && (a.Kind == automation.ActionTesla || a.Kind == automation.ActionWait) {
			continue
		}
		e := s.runStep(ctx, "topology", meta, steps, i)
		if ctx.Err() != nil {
			return cut, ctx.Err()
		}
		switch {
		case e != nil:
			failed = append(failed, e.Error())
			cutOnly = cutOnly || a.Kind == automation.ActionTesla
		case a.Kind == automation.ActionOutput:
			cut = true
		}
	}
	if len(failed) > 0 {
		err = errors.New(strings.Join(failed, "; "))
	}
	return cut, err
}

// topologyRoutes serves /api/automation/topology.
func (s *Server) topologyRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	if r.URL.Path != "/api/automation/topology" && r.URL.Path != "/api/automation/topology/reset" {
		return false
	}
	if r.URL.Path == "/api/automation/topology/reset" {
		if r.Method != "POST" {
			return false
		}
		s.controllers.runs.cancel(topologyRunKey)
		st := s.topologyState()
		st.Stopped, st.StoppedAt, st.CutPending, st.LastError = false, 0, false, ""
		s.saveTopologyState(st)
		jsonOut(w, 200, map[string]any{"ok": true})
		return true
	}
	switch r.Method {
	case "GET":
		c := s.topologyConfig()
		out := map[string]any{"config": c, "state": s.topologyState(), "running": s.topologyBusy()}
		live := map[string]any{}
		for _, sn := range []string{c.ExplorerSN, c.FeederSN, c.DeltaSN} {
			if sn == "" {
				continue
			}
			if v, ok := s.deviceMetric(sn, "battery_percent"); ok {
				live[sn] = v
			} else {
				live[sn] = nil
			}
		}
		out["soc"] = live
		if c.FeederSN != "" {
			if on, ok := s.siseliLoadOn(c.FeederSN); ok {
				out["feeder_load_on"] = on
			}
		}
		if v, ok := s.teslaMetric("plugged_in"); ok {
			out["tesla_plugged_in"] = v == 1
		}
		jsonOut(w, 200, out)
	case "POST":
		var c topologyConfig
		if err := fromMap(b, &c); err != nil {
			fail(w, 400, "invalid config: "+err.Error())
			return true
		}
		c = c.normalized()
		if err := c.validate(); err != nil {
			fail(w, 400, err.Error())
			return true
		}
		m, err := toMap(c)
		if err == nil {
			err = s.Store.Put("settings", topologyKey, "", m)
		}
		if err != nil {
			storageError(w, err)
			return true
		}
		// A new configuration cancels a stop in progress and re-arms.
		s.controllers.runs.cancel(topologyRunKey)
		st := s.topologyState()
		st.Stopped, st.StoppedAt, st.CutPending = false, 0, false
		s.saveTopologyState(st)
		jsonOut(w, 200, map[string]any{"ok": true, "config": c})
	default:
		return false
	}
	return true
}
