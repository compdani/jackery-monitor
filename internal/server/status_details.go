package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/compdani/jackery-monitor/internal/siseli"
	"github.com/compdani/jackery-monitor/internal/store"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"
)

type liveHistoryCache struct {
	mu         sync.Mutex
	rows       map[string]*liveHistoryEntry
	generation uint64
}
type liveHistoryEntry struct {
	at         time.Time
	rows       []map[string]any
	refreshing bool
}

func (s *Server) liveHistory(sn string) []map[string]any {
	c := &s.liveHistories
	c.mu.Lock()
	if c.rows == nil {
		c.rows = map[string]*liveHistoryEntry{}
	}
	old := c.rows[sn]
	if old == nil {
		old = &liveHistoryEntry{rows: []map[string]any{}}
		c.rows[sn] = old
	}
	if !old.refreshing && time.Since(old.at) >= 30*time.Second {
		old.refreshing = true
		generation := c.generation
		if !s.startEnergyWork(func(ctx context.Context) {
			since := float64(time.Now().Unix() - 6*3600)
			rows, err := s.Store.WithContext(ctx).EnergyLiveMinutes(sn, since)
			if errors.Is(err, store.ErrEnergyBuilding) {
				var minutes []map[string]any
				minutes, err = s.Store.WithContext(ctx).EnergyMinutesFallback(sn, since, float64(time.Now().Unix()))
				rows = minutes
			}
			result := []map[string]any{}
			for _, m := range rows {
				if m["last_input_w"] == nil && m["last_output_w"] == nil {
					continue
				}
				result = append(result, map[string]any{"ts": m["ts"], "input_power_w": m["last_input_w"], "output_power_w": m["last_output_w"], "battery_percent": m["last_battery_pct"]})
			}
			c.mu.Lock()
			if c.generation == generation && c.rows[sn] == old {
				old.refreshing = false
				old.at = time.Now()
				if err == nil && ctx.Err() == nil {
					old.rows = result
				} else {
					old.at = old.at.Add(-25 * time.Second)
				}
			}
			c.mu.Unlock()
			s.wakeRealtime()
		}) {
			old.refreshing = false
			old.at = time.Now()
		}
	}
	rows := old.rows
	c.mu.Unlock()
	return rows
}
func (c *liveHistoryCache) invalidate() { c.mu.Lock(); c.generation++; c.rows = nil; c.mu.Unlock() }

// Status never starts a lifetime reconstruction synchronously. It shares the
// same coalesced response cache as REST; EnergyLoop warms stats in the background.
func (s *Server) statusEnergy(sn string) map[string]any {
	q := url.Values{"device_sn": {sn}}
	path := "/api/energy/totals?" + q.Encode()
	key := path + "|" + sn
	c := &s.energyReads
	c.mu.Lock()
	entry := c.entries[key]
	body := c.lastTotals[sn]
	if entry != nil && entry.value != nil && len(entry.value.body) > 0 {
		body = entry.value.body
	}
	c.mu.Unlock()

	var out map[string]any
	if len(body) > 0 {
		_ = json.Unmarshal(body, &out)
	}
	return out
}

func (s *Server) statusDetails(out map[string]any, sn string) {
	device, _ := out["device"].(map[string]any)
	prefs := map[string]any{}
	for _, id := range []string{str(device, "device_id"), sn} {
		if id == "" {
			continue
		}
		if v, err := s.Store.Get("device_prefs", id); err == nil {
			prefs = v
			break
		}
	}
	controls := []siseli.Values{}
	rt := &s.fleet.siseli
	rt.mu.Lock()
	controls = append(controls, rt.settings[sn]...)
	out["siseli"] = map[string]any{"state": rt.state, "error": rt.err, "last_poll_ts": rt.lastPoll}
	rt.mu.Unlock()
	if _, ok := prefs["live_controls"]; !ok {
		copy := map[string]any{}
		for k, v := range prefs {
			copy[k] = v
		}
		pins := []string{}
		for _, c := range controls {
			pins = append(pins, str(c, "canonical"))
		}
		copy["live_controls"] = pins
		prefs = copy
	}
	out["device_prefs"], out["siseli_controls"] = prefs, controls
	eco := &s.fleet.ecoflow
	eco.mu.Lock()
	out["ecoflow"] = map[string]any{"state": eco.state, "error": eco.err, "last_poll_ts": eco.lastPoll}
	eco.mu.Unlock()
	if state, err := s.watchdogState(sn); err == nil {
		out["inverter_watchdog"] = map[string]any{"consecutive_attempts": state.ConsecutiveAttempts, "error_message": state.ErrorMessage, "last_attempt_ts": state.LastAttemptTS, "hw_trip_active": state.HWTripActive}
	}
	out["history"] = s.liveHistory(sn)
	out["energy"] = s.statusEnergy(sn)
}

// Resolve selection without constructing history, overlays or stats.
func (s *Server) selectedSerial(r *http.Request) string {
	rows, err := s.deviceRows()
	if err != nil {
		rows = nil
	}
	return s.selectedSerialFrom(r, rows)
}

// selectedSerialFrom is selectedSerial over already-loaded device rows (nil
// when they could not be read).
func (s *Server) selectedSerialFrom(r *http.Request, rows []map[string]any) string {
	id := r.URL.Query().Get("view_device_id")
	if id == "" {
		if c, err := r.Cookie("view_device_id"); err == nil {
			id = c.Value
		}
	}
	active, selected := s.live.activeSelection()
	if id == "" {
		id = selected
	}
	if id == "" && active != "" {
		return active
	}
	if id != "" {
		if row, err := s.Store.Get("devices", id); err == nil {
			d, _ := row["device"].(map[string]any)
			return str(d, "device_sn")
		}
	}
	if rows == nil {
		return active
	}
	serials := []string{}
	for _, row := range rows {
		d, _ := row["device"].(map[string]any)
		if id != "" && (id == str(d, "device_id") || id == str(d, "device_sn")) {
			return str(d, "device_sn")
		}
		if sn := str(d, "device_sn"); sn != "" {
			serials = append(serials, sn)
		}
	}
	if active != "" {
		return active
	}
	sort.Strings(serials)
	if len(serials) > 0 {
		return serials[0]
	}
	return ""
}
