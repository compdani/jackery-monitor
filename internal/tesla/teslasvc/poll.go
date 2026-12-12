package teslasvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/compdani/jackery-monitor/internal/tesla"
)

func (s *Service) pollChan() chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pollNow == nil {
		s.pollNow = make(chan struct{}, 1)
	}
	return s.pollNow
}

// Kick asks the poller to run now instead of at its next interval.
func (s *Service) Kick() {
	select {
	case s.pollChan() <- struct{}{}:
	default:
	}
}

// Poll records charge state until ctx ends. While idle it only checks
// whether the car is online (which never wakes it); it reads charge state
// when the car is online, and every PollChargingMinutes while charging.
func (s *Service) Poll(ctx context.Context) {
	kick := s.pollChan()
	for {
		wait := s.PollOnce(ctx)
		s.mu.Lock()
		s.nextPoll = time.Now().Add(wait)
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-kick:
		case <-time.After(wait):
		}
	}
}

func (s *Service) setPollResult(state string, err error) {
	if err != nil && s.Store != nil {
		s.Store.App.Logger().Warn("tesla poll", "error", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastPoll = time.Now()
	if state != "" {
		s.lastState = state
	}
	s.lastErr = ""
	if err != nil {
		s.lastErr = err.Error()
	}
}

// PollOnce polls the car once and returns how long to wait before the next poll.
func (s *Service) PollOnce(ctx context.Context) time.Duration {
	const notReady = 10 * time.Minute
	cfg, err := s.Config()
	if err != nil || cfg.VIN == "" || cfg.PollingDisabled {
		return notReady
	}
	if t, err := s.Tokens(); err != nil || t.RefreshToken == "" {
		return notReady
	}
	idle := time.Duration(cfg.PollIdleMinutes) * time.Minute
	charging := time.Duration(cfg.PollChargingMinutes) * time.Minute
	tr := s.trackerFor(cfg)
	c, _ := s.Client(cfg, false)
	pctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	active := tr.Current != nil && tr.Current.Active
	if !active {
		st, err := c.State(pctx)
		if err != nil {
			s.setPollResult("", err)
			return idle
		}
		if st != "online" {
			s.setPollResult(st, nil)
			return idle
		}
	}
	sample, err := c.ChargeState(pctx)
	if errors.Is(err, tesla.ErrAsleep) {
		s.setPollResult("asleep", nil)
		return idle
	}
	if err != nil {
		s.setPollResult("", err)
		if active {
			return charging
		}
		return idle
	}
	s.setPollResult("online", nil)
	s.record(cfg, tr, sample, active)
	if tr.Current != nil && sample.Charging() {
		return charging
	}
	return idle
}

// trackerFor returns the tracker for the configured VIN, restoring an open
// session from the store after a restart.
func (s *Service) trackerFor(cfg tesla.Config) *tesla.Tracker {
	rate, currency := s.CostRate()
	home := s.homeCheck(cfg.HomeRadiusM)
	s.mu.Lock()
	defer s.mu.Unlock()
	tr := s.tracker
	if tr == nil || s.trackerVIN != cfg.VIN {
		tr = &tesla.Tracker{VIN: cfg.VIN}
		rows, err := s.Store.App.FindRecordsByFilter("tesla_sessions", "device_sn = {:vin}", "-ts", 1, 0, map[string]any{"vin": cfg.VIN})
		if err == nil && len(rows) == 1 {
			var sess tesla.Session
			if json.Unmarshal([]byte(rows[0].GetString("payload")), &sess) == nil && sess.Active {
				tr.Current = &sess
			}
		}
		s.tracker, s.trackerVIN = tr, cfg.VIN
	}
	// Settings can change between polls.
	tr.Efficiency, tr.Rate, tr.Currency, tr.Home = cfg.ChargeEfficiency, rate, currency, home
	return tr
}

// Sessions lists the configured car's recent charging sessions, newest
// first, with their total cost and wall energy. No configuration lists none.
func (s *Service) Sessions(limit int) (map[string]any, error) {
	cfg, err := s.Config()
	if err != nil {
		return map[string]any{"sessions": []any{}}, nil
	}
	rows, err := s.Store.App.FindRecordsByFilter("tesla_sessions", "device_sn = {:vin}", "-ts", limit, 0, map[string]any{"vin": cfg.VIN})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	total, totalKWh := 0.0, 0.0
	for _, r := range rows {
		var p map[string]any
		if json.Unmarshal([]byte(r.GetString("payload")), &p) == nil {
			out = append(out, p)
			if v, ok := p["cost"].(float64); ok {
				total += v
			}
			if v, ok := p["energy_wall_kwh"].(float64); ok {
				totalKWh += v
			}
		}
	}
	_, currency := s.CostRate()
	return map[string]any{"sessions": out, "total_cost": round2(total), "total_wall_kwh": round2(totalKWh), "currency": currency}, nil
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

// record keeps sample as the latest reading, stores it while plugged in (or
// during an open session) and feeds the session tracker.
func (s *Service) record(cfg tesla.Config, tr *tesla.Tracker, sample tesla.ChargeSample, active bool) {
	s.mu.Lock()
	s.lastSample = &sample
	s.mu.Unlock()
	if sample.PluggedIn() || active {
		if m, err := toMap(sample); err == nil {
			_ = s.Store.Put("tesla_samples", fmt.Sprintf("%s:%d", cfg.VIN, sample.TS), cfg.VIN, m)
		}
	}
	finished := tr.Observe(sample)
	for _, sess := range []*tesla.Session{finished, tr.Current} {
		if sess == nil {
			continue
		}
		if m, err := toMap(sess); err == nil {
			m["ts"] = float64(sess.StartTS)
			_ = s.Store.Put("tesla_sessions", sess.Key, cfg.VIN, m)
		}
	}
}

// CheckNow reads charge state once, on demand, whether or not background
// polling is enabled. With wake it wakes a sleeping car first (a billable
// wake); without it an asleep car returns tesla.ErrAsleep.
func (s *Service) CheckNow(ctx context.Context, wake bool) (tesla.ChargeSample, error) {
	cfg, err := s.Config()
	if err != nil || cfg.VIN == "" {
		return tesla.ChargeSample{}, errors.New("tesla not configured")
	}
	c, err := s.Client(cfg, false)
	if err != nil {
		return tesla.ChargeSample{}, err
	}
	if wake {
		if err := c.Wake(ctx); err != nil {
			s.setPollResult("", err)
			return tesla.ChargeSample{}, fmt.Errorf("wake: %w", err)
		}
	}
	sample, err := c.ChargeState(ctx)
	if errors.Is(err, tesla.ErrAsleep) {
		s.setPollResult("asleep", nil)
		return sample, err
	}
	if err != nil {
		s.setPollResult("", err)
		return sample, err
	}
	s.setPollResult("online", nil)
	tr := s.trackerFor(cfg)
	s.record(cfg, tr, sample, tr.Current != nil && tr.Current.Active)
	return sample, nil
}
