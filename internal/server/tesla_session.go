package server

// Tesla charging session: a one-tap shortcut for "I just plugged the car
// in". Starting a session arms the chosen rules and starts counting the
// source battery's output as Tesla charging. The session ends when one of
// those rules fires and finishes its steps (or when the user ends it). The
// rules are then disarmed and a pending charge entry is written for the
// session; the user adds the kWh the car reports whenever convenient.

import (
	"context"
	"errors"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/compdani/jackery-monitor/internal/store"
)

const teslaSessionKey = "tesla_session"

type teslaSession struct {
	Active    bool     `json:"active"`
	StartedAt float64  `json:"started_at"`
	SourceSN  string   `json:"source_sn"`
	RuleIDs   []string `json:"rule_ids"`
	EndedAt   float64  `json:"ended_at,omitempty"`
	EndReason string   `json:"end_reason,omitempty"`
	EntryID   string   `json:"entry_id,omitempty"`
}

// ownsRule reports whether the session is running and ends with rule id.
func (t teslaSession) ownsRule(id string) bool { return t.Active && slices.Contains(t.RuleIDs, id) }

func (s *Server) teslaSession() teslaSession {
	var t teslaSession
	if raw, err := s.Store.Get("settings", teslaSessionKey); err == nil {
		_ = fromMap(raw, &t)
	}
	return t
}

func (s *Server) saveTeslaSession(t teslaSession) error {
	m, err := toMap(t)
	if err != nil {
		return err
	}
	return s.Store.Put("settings", teslaSessionKey, "", m)
}

// setRulesEnabled arms or disarms rules (re-arming clears the edge so a
// condition that is already true fires on the next reading).
func (s *Server) setRulesEnabled(ids []string, enabled bool) []string {
	s.controllers.mu.Lock()
	defer s.controllers.mu.Unlock()
	done := []string{}
	for _, id := range ids {
		row, err := s.Store.Get("automation_rules", id)
		if err != nil {
			continue
		}
		row["enabled"], row["last_state"] = enabled, nil
		if !enabled {
			row["disarmed_at"] = float64(time.Now().Unix())
		}
		if s.Store.Put("automation_rules", id, str(row, "jackery_device_sn"), row) == nil {
			done = append(done, id)
		}
	}
	return done
}

func (s *Server) startTeslaSession(sourceSN string, ruleIDs []string) (teslaSession, error) {
	s.controllers.sessionMu.Lock()
	defer s.controllers.sessionMu.Unlock()
	if cur := s.teslaSession(); cur.Active {
		return cur, errors.New("a Tesla session is already running")
	}
	if sourceSN == "" {
		sourceSN = s.defaultChargeSource()
	}
	if sourceSN == "" {
		return teslaSession{}, errors.New("pick the battery the Tesla is plugged into")
	}
	armed := s.setRulesEnabled(ruleIDs, true)
	t := teslaSession{Active: true, StartedAt: float64(time.Now().Unix()), SourceSN: sourceSN, RuleIDs: armed}
	return t, s.saveTeslaSession(t)
}

// endTeslaSession closes the active session, disarms its rules and writes a
// pending charge entry. readCar asks the car for its kWh-added figure.
func (s *Server) endTeslaSession(ctx context.Context, reason string, readCar bool) (teslaSession, error) {
	s.controllers.sessionMu.Lock()
	defer s.controllers.sessionMu.Unlock()
	t := s.teslaSession()
	if !t.Active {
		return t, errors.New("no Tesla session is running")
	}
	now := float64(time.Now().Unix())
	if now <= t.StartedAt {
		now = t.StartedAt + 1
	}
	s.setRulesEnabled(t.RuleIDs, false)
	e := chargeEntry{ID: store.ID()[:12], StartTS: t.StartedAt, EndTS: now, SourceSN: t.SourceSN, Pending: true, Session: true, Note: reason}
	if readCar {
		cctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		if sample, err := s.teslaSvc().CheckNow(cctx, false); err == nil && sample.EnergyAddedKWh > 0 {
			e.CarKWh = math.Round(sample.EnergyAddedKWh*100) / 100
		}
		cancel()
	} else if sample := s.teslaSvc().LastSample(); sample != nil && float64(sample.TS) >= t.StartedAt && sample.EnergyAddedKWh > 0 {
		e.CarKWh = math.Round(sample.EnergyAddedKWh*100) / 100
	}
	m, _ := toMap(e)
	m["ts"] = e.StartTS
	if err := s.Store.Put(chargeEntries, e.ID, e.SourceSN, m); err != nil {
		return t, err
	}
	t.Active, t.EndedAt, t.EndReason, t.EntryID = false, now, reason, e.ID
	return t, s.saveTeslaSession(t)
}

// teslaSessionRuleFired ends the session when one of its rules has fired
// and finished its steps.
func (s *Server) teslaSessionRuleFired(ctx context.Context, ruleID string) {
	if !s.teslaSession().ownsRule(ruleID) {
		return
	}
	name := ruleID
	if row, err := s.Store.Get("automation_rules", ruleID); err == nil && str(row, "name") != "" {
		name = str(row, "name")
	}
	if _, err := s.endTeslaSession(ctx, "ended by rule: "+name, true); err != nil {
		s.Store.App.Logger().Warn("end tesla session", "error", err)
	}
}

// teslaSessionStatus adds the battery output counted so far.
func (s *Server) teslaSessionStatus() map[string]any {
	t := s.teslaSession()
	out, _ := toMap(t)
	if t.StartedAt > 0 {
		end := t.EndedAt
		if t.Active || end == 0 {
			end = float64(time.Now().Unix())
		}
		if p, err := s.Store.EnergyPeriod(t.SourceSN, t.StartedAt, end+60); err == nil {
			out["output_kwh"] = math.Round(p.OutputWH) / 1000
		}
	}
	names := []map[string]any{}
	for _, id := range t.RuleIDs {
		if row, err := s.Store.Get("automation_rules", id); err == nil {
			names = append(names, map[string]any{"id": id, "name": str(row, "name"), "enabled": row["enabled"] == true})
		}
	}
	out["rules"] = names
	out["default_source_sn"] = s.defaultChargeSource()
	return out
}

func (s *Server) teslaSessionRoutes(w http.ResponseWriter, r *http.Request, route string, b map[string]any) bool {
	switch route {
	case "GET /session":
		jsonOut(w, 200, s.teslaSessionStatus())
	case "POST /session/start":
		ids := []string{}
		if list, ok := b["rule_ids"].([]any); ok {
			for _, v := range list {
				if id, ok := v.(string); ok && id != "" {
					ids = append(ids, id)
				}
			}
		}
		if _, err := s.startTeslaSession(str(b, "source_sn"), ids); err != nil {
			fail(w, 409, err.Error())
			return true
		}
		jsonOut(w, 200, s.teslaSessionStatus())
	case "POST /session/end":
		if _, err := s.endTeslaSession(r.Context(), "ended by hand", true); err != nil {
			fail(w, 409, err.Error())
			return true
		}
		jsonOut(w, 200, s.teslaSessionStatus())
	default:
		return false
	}
	return true
}
