package server

// User-entered Tesla charging over a period, split into what came from the
// battery the car was plugged into ("solar") and what came from the wall.
// The entered kWh are used as raw numbers: no loss or efficiency factor.
//
//	charged total    = entered kWh
//	from solar       = min(total, source battery output over the period)
//	from the wall    = total − from solar (never below 0)
//	wall cost        = wall kWh × average cost-plan rate over the period

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/store"
)

const chargeEntries = "tesla_charge_entries"

type chargeEntry struct {
	ID         string  `json:"id"`
	StartTS    float64 `json:"start_ts"`
	EndTS      float64 `json:"end_ts"`
	ChargedKWh float64 `json:"charged_kwh"`
	SourceSN   string  `json:"source_sn"`
	Note       string  `json:"note,omitempty"`
	// Pending marks an entry recorded by a Tesla session whose kWh have not
	// been entered yet; it is listed but left out of totals.
	Pending bool `json:"pending,omitempty"`
	// CarKWh is what the car reported as added at the end of a session (a
	// suggestion for ChargedKWh; never used in the split).
	CarKWh  float64 `json:"car_reported_kwh,omitempty"`
	Session bool    `json:"from_session,omitempty"`
}

func (e chargeEntry) validate() error {
	if e.EndTS <= e.StartTS || e.StartTS <= 0 {
		return errors.New("end must be after start")
	}
	if e.EndTS-e.StartTS > 366*86400 {
		return errors.New("an entry can span at most a year")
	}
	if e.Pending {
		if e.ChargedKWh != 0 {
			return errors.New("a pending entry has no kWh yet")
		}
	} else if !(e.ChargedKWh > 0) || math.IsInf(e.ChargedKWh, 0) || e.ChargedKWh > 100000 {
		return errors.New("charged_kwh must be a positive number")
	}
	if strings.TrimSpace(e.SourceSN) == "" {
		return errors.New("source_sn required")
	}
	return nil
}

// chargeSplit is the breakdown for one entry or period.
type chargeSplit struct {
	ChargedKWh float64 `json:"charged_kwh"`
	SolarKWh   float64 `json:"from_solar_kwh"`
	WallKWh    float64 `json:"from_wall_kwh"`
	OutputKWh  float64 `json:"source_output_kwh"`
	WallCost   float64 `json:"wall_cost"`
	Currency   string  `json:"currency"`
	AvgRate    float64 `json:"avg_rate_per_kwh"`
}

// splitCharge applies the formula. output is the source battery's output
// over the same span.
func splitCharge(charged, output, rate float64) chargeSplit {
	solar := math.Max(0, math.Min(charged, output))
	wall := math.Max(0, charged-solar)
	r3 := func(v float64) float64 { return math.Round(v*1000) / 1000 }
	return chargeSplit{ChargedKWh: r3(charged), SolarKWh: r3(solar), WallKWh: r3(wall), OutputKWh: r3(output), WallCost: math.Round(wall*rate*100) / 100, AvgRate: math.Round(rate*10000) / 10000}
}

func (s *Server) costPlan() (automation.CostPlan, string) {
	var plan automation.CostPlan
	raw, err := s.Store.Get("settings", "cost_plan")
	if err != nil {
		raw = map[string]any{"type": "flat", "rate_per_kwh": .30, "currency": "USD"}
	}
	data, _ := json.Marshal(raw)
	_ = json.Unmarshal(data, &plan)
	cur := str(raw, "currency")
	if cur == "" {
		cur = "USD"
	}
	return plan, cur
}

// avgRate is the hourly-averaged cost-plan rate over [from, to).
func (s *Server) avgRate(plan automation.CostPlan, from, to float64) float64 {
	loc := s.energyLocation()
	sum, n := 0.0, 0.0
	for ts := math.Floor(from/3600) * 3600; ts < to && n < 24*400; ts += 3600 {
		_, off := time.Unix(int64(ts), 0).In(loc).Zone()
		sum += plan.RateAt(int64(ts), off)
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / n
}

func (s *Server) loadChargeEntries() ([]chargeEntry, error) {
	rows, err := s.Store.List(chargeEntries, "", 0, 0)
	out := make([]chargeEntry, 0, len(rows))
	for _, r := range rows {
		var e chargeEntry
		if fromMap(r, &e) == nil && e.ID != "" {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartTS > out[j].StartTS })
	return out, err
}

// chargeOverPeriod splits the entries' energy that falls inside [from, to),
// prorating entries that cross the edges by time.
func (s *Server) chargeOverPeriod(entries []chargeEntry, from, to float64) (chargeSplit, []map[string]any, error) {
	plan, cur := s.costPlan()
	total := chargeSplit{Currency: cur}
	rows := []map[string]any{}
	for _, e := range entries {
		a, b := math.Max(from, e.StartTS), math.Min(to, e.EndTS)
		if b <= a {
			continue
		}
		share := e.ChargedKWh * (b - a) / (e.EndTS - e.StartTS)
		period, err := s.Store.EnergyPeriod(e.SourceSN, a, b)
		if err != nil {
			return total, rows, err
		}
		if e.Pending {
			row, _ := toMap(e)
			row["split"] = chargeSplit{OutputKWh: math.Round(period.OutputWH) / 1000, Currency: cur}
			row["prorated"] = a > e.StartTS || b < e.EndTS
			rows = append(rows, row)
			continue
		}
		sp := splitCharge(share, period.OutputWH/1000, s.avgRate(plan, a, b))
		sp.Currency = cur
		total.ChargedKWh += sp.ChargedKWh
		total.SolarKWh += sp.SolarKWh
		total.WallKWh += sp.WallKWh
		total.OutputKWh += sp.OutputKWh
		total.WallCost += sp.WallCost
		row, _ := toMap(e)
		row["split"] = sp
		row["prorated"] = a > e.StartTS || b < e.EndTS
		rows = append(rows, row)
	}
	r3 := func(v float64) float64 { return math.Round(v*1000) / 1000 }
	total.ChargedKWh, total.SolarKWh, total.WallKWh, total.OutputKWh = r3(total.ChargedKWh), r3(total.SolarKWh), r3(total.WallKWh), r3(total.OutputKWh)
	total.WallCost = math.Round(total.WallCost*100) / 100
	if total.WallKWh > 0 {
		total.AvgRate = math.Round(total.WallCost/total.WallKWh*10000) / 10000
	}
	return total, rows, nil
}

func (s *Server) teslaChargeEntries(w http.ResponseWriter, r *http.Request) {
	entries, err := s.loadChargeEntries()
	if err != nil {
		storageError(w, err)
		return
	}
	out := []map[string]any{}
	for _, e := range entries {
		_, rows, err := s.chargeOverPeriod([]chargeEntry{e}, e.StartTS, e.EndTS)
		if errors.Is(err, store.ErrEnergyBuilding) {
			jsonOut(w, 202, map[string]any{"building": true})
			return
		}
		if err != nil {
			storageError(w, err)
			return
		}
		out = append(out, rows...)
	}
	jsonOut(w, 200, map[string]any{"entries": out, "default_source_sn": s.defaultChargeSource()})
}

// defaultChargeSource is the battery the topology says the car uses.
func (s *Server) defaultChargeSource() string {
	c := s.topologyConfig()
	if c.Connection == "delta" {
		return c.DeltaSN
	}
	return c.ExplorerSN
}

func (s *Server) teslaSaveChargeEntry(w http.ResponseWriter, b map[string]any) {
	var e chargeEntry
	if err := fromMap(b, &e); err != nil {
		fail(w, 400, "invalid entry: "+err.Error())
		return
	}
	if e.SourceSN == "" {
		e.SourceSN = s.defaultChargeSource()
	}
	if e.Pending && e.ChargedKWh > 0 {
		e.Pending = false
	}
	if err := e.validate(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	existing, err := s.loadChargeEntries()
	if err != nil {
		storageError(w, err)
		return
	}
	for _, o := range existing {
		if o.ID != e.ID && o.SourceSN == e.SourceSN && e.StartTS < o.EndTS && o.StartTS < e.EndTS {
			fail(w, 409, "overlaps another entry for the same battery ("+time.Unix(int64(o.StartTS), 0).In(s.energyLocation()).Format("Jan 2")+" – "+time.Unix(int64(o.EndTS), 0).In(s.energyLocation()).Format("Jan 2")+")")
			return
		}
	}
	if e.ID == "" {
		e.ID = store.ID()[:12]
	}
	m, _ := toMap(e)
	m["ts"] = e.StartTS
	if err := s.Store.Put(chargeEntries, e.ID, e.SourceSN, m); err != nil {
		storageError(w, err)
		return
	}
	_, rows, err := s.chargeOverPeriod([]chargeEntry{e}, e.StartTS, e.EndTS)
	if err != nil || len(rows) == 0 {
		jsonOut(w, 200, map[string]any{"ok": true, "entry": m})
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "entry": rows[0]})
}

func (s *Server) teslaDeleteChargeEntry(w http.ResponseWriter, id string) {
	if err := s.Store.Delete(chargeEntries, id); err != nil && !isMissing(err) {
		storageError(w, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true})
}
