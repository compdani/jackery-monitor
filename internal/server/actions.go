package server

// One path for every device command an automation can send: Jackery and
// EcoFlow ports, the Siseli Load switch, Kasa plugs, Tesla charging, and
// waits. Rules, the Tesla topology controller, the assistant and
// /api/set_output all go through runAction.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/ecoflow"
	"github.com/compdani/jackery-monitor/internal/store"
)

// actionError carries the HTTP status that describes a failed action.
type actionError struct {
	status int
	err    error
}

func (e *actionError) Error() string { return e.err.Error() }
func (e *actionError) Unwrap() error { return e.err }

func statusOf(err error, fallback int) int {
	var ae *actionError
	if errors.As(err, &ae) && ae.status > 0 {
		return ae.status
	}
	return fallback
}

// runAction performs one step for owner ("rule", "topology", "user", …).
func (s *Server) runAction(ctx context.Context, owner string, a automation.Action) error {
	if err := a.Validate(); err != nil {
		return &actionError{400, err}
	}
	on := a.On != nil && *a.On
	switch a.Kind {
	case automation.ActionWait:
		t := time.NewTimer(time.Duration(a.Seconds * float64(time.Second)))
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			return nil
		}
	case automation.ActionKasa:
		s.initControllers()
		return (governedSwitch{s, owner, s.controllers.engine.Switch}).SetPower(ctx, a.Host, on)
	case automation.ActionSiseliLoad:
		return s.setSiseliLoad(ctx, owner, a.DeviceSN, on)
	case automation.ActionOutput:
		if strings.HasPrefix(a.DeviceSN, "siseli:") {
			return s.setSiseliLoad(ctx, owner, a.DeviceSN, on)
		}
		return s.setOutput(ctx, owner, a.DeviceSN, a.Port, on)
	case automation.ActionTesla:
		if owner == "rule" && s.topologyBusy() {
			return &actionError{409, errors.New("tesla reserved by the Tesla charging controller")}
		}
		tctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		if err := s.teslaSvc().Charge(tctx, a.Command, int(a.Percent)); err != nil {
			return &actionError{502, err}
		}
		return nil
	}
	return &actionError{400, fmt.Errorf("unknown action kind %q", a.Kind)}
}

func (s *Server) setSiseliLoad(ctx context.Context, owner, sn string, on bool) error {
	if owner == "rule" && s.topologyOwnsLoad(sn) {
		return &actionError{409, errors.New("load reserved by the Tesla charging controller")}
	}
	status, err := s.siseliSetLoad(ctx, sn, on)
	if err != nil {
		return &actionError{status, err}
	}
	return nil
}

// setOutput toggles a Jackery (cloud) or EcoFlow (MQTT) port. A Jackery AC
// OFF registers the user-off intent so the inverter watchdog does not turn
// AC straight back on.
func (s *Server) setOutput(ctx context.Context, owner, sn, port string, on bool) error {
	if owner == "rule" && s.topologyOwnsPort(sn, port) {
		return &actionError{409, errors.New("port reserved by the Tesla charging controller")}
	}
	if ecoflow.IsEcoflowSN(sn) {
		status, err := s.ecoflowSetOutput(sn, port, on)
		if err != nil {
			return &actionError{status, err}
		}
		return nil
	}
	if strings.HasPrefix(sn, "siseli:") {
		return &actionError{400, errors.New("Siseli output toggle unsupported; use the load port")}
	}
	if s.Cloud == nil {
		return &actionError{503, errors.New("device cloud unavailable")}
	}
	if sn == "" {
		sn = s.live.activeSerial()
	}
	if port == "ac" && !on {
		done := s.watchdogUserOff(sn)
		defer done()
	}
	if _, err := s.Cloud.Call(ctx, "set_output", map[string]any{"device_sn": sn, "port": port, "on": on}); err != nil {
		return &actionError{502, fmt.Errorf("cloud: %w", err)}
	}
	return nil
}

// ---------------------------------------------------------------- sequences

// sequenceRuns tracks running sequences by key so a rule never runs twice
// at once and editing or disabling it cancels the run.
type sequenceRuns struct {
	mu   sync.Mutex
	runs map[string]context.CancelFunc
	wg   sync.WaitGroup
	// stopped is set at shutdown: no new runs, and interrupted ones have not
	// finished their steps.
	stopped bool
}

// stop interrupts every run and waits up to limit for them to record their
// state, so none touches the database after it closes.
func (r *sequenceRuns) stop(limit time.Duration) {
	r.mu.Lock()
	r.stopped = true
	for _, cancel := range r.runs {
		cancel()
	}
	r.runs = nil
	r.mu.Unlock()
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(limit):
	}
}

func (r *sequenceRuns) stopping() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

func (r *sequenceRuns) running(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runs[key] != nil
}

func (r *sequenceRuns) cancel(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.runs[key]; c != nil {
		c()
		delete(r.runs, key)
	}
}

// start runs fn in the background under key; it reports false when a run
// for key is already active or the server is stopping.
func (r *sequenceRuns) start(parent context.Context, key string, fn func(context.Context)) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs == nil {
		r.runs = map[string]context.CancelFunc{}
	}
	if r.stopped || r.runs[key] != nil {
		return false
	}
	ctx, cancel := context.WithCancel(parent)
	r.runs[key] = cancel
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer func() {
			r.mu.Lock()
			// Only clear our own entry; a cancel+restart may have replaced it.
			if r.runs[key] != nil && ctx.Err() == nil {
				delete(r.runs, key)
			}
			r.mu.Unlock()
			cancel()
		}()
		fn(ctx)
	}()
	return true
}

// sequenceMeta describes a run for the decision log.
type sequenceMeta struct {
	controller string // "rule" or "tesla_topology"
	id, name   string
	deviceSN   string
	reason     string
}

// runSequence runs the steps in order, logging each one, and stops at the
// first failure. It returns the failing step's error.
func (s *Server) runSequence(ctx context.Context, owner string, meta sequenceMeta, steps []automation.Action) error {
	for i := range steps {
		if err := s.runStep(ctx, owner, meta, steps, i); err != nil {
			return err
		}
	}
	return nil
}

// runStep runs and logs steps[i].
func (s *Server) runStep(ctx context.Context, owner string, meta sequenceMeta, steps []automation.Action, i int) error {
	a, started := steps[i], time.Now()
	err := s.runAction(ctx, owner, a)
	rec := map[string]any{
		"id": store.ID(), "ts": float64(started.Unix()), "decided_at": float64(started.Unix()), "fired_at": float64(started.Unix()),
		"controller": meta.controller, "trigger": "rule_step", "rule_id": meta.id, "rule_name": meta.name,
		"step": i + 1, "steps": len(steps), "kind": a.Kind, "action": a.Describe(), "step_detail": a,
		"reason": meta.reason, "executed": err == nil, "duration_s": time.Since(started).Seconds(),
	}
	if err != nil {
		rec["error"] = err.Error()
	}
	if perr := s.Store.Put("automation_decisions", str(rec, "id"), meta.deviceSN, rec); perr != nil {
		s.Store.App.Logger().Error("persist sequence step", "error", perr)
	}
	if err != nil {
		return fmt.Errorf("step %d (%s): %w", i+1, a.Describe(), err)
	}
	return nil
}
