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
	// SourceSN is the battery the car charged from, when known (a Tesla
	// session knows it). Empty means detect it from history: see
	// detectTeslaOutput.
	SourceSN string `json:"source_sn"`
	Note     string `json:"note,omitempty"`
	// Pending marks an entry recorded by a Tesla session whose kWh have not
	// been entered yet; it is listed but left out of totals.
	Pending bool `json:"pending,omitempty"`
	// CarKWh is what the car reported as added at the end of a session (a
	// suggestion for ChargedKWh; never used in the split).
	CarKWh  float64 `json:"car_reported_kwh,omitempty"`
	Session bool    `json:"from_session,omitempty"`
	// Archived keeps the output used in the split for archived months. Never
	// taken from a request.
	Archived []chargeOutput `json:"archived,omitempty"`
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
		var outputWH float64
		var detected []map[string]any
		if e.SourceSN == "" {
			wh, found, err := s.detectTeslaOutput(e, a, b)
			if err != nil {
				return total, rows, err
			}
			outputWH, detected = wh, found
		} else {
			wh, _, err := s.entryOutput(e, e.SourceSN, a, b, 0)
			if err != nil {
				return total, rows, err
			}
			outputWH = wh
		}
		period := struct{ OutputWH float64 }{outputWH}
		if e.Pending {
			row, _ := toMap(e)
			delete(row, "archived")
			row["split"] = chargeSplit{OutputKWh: math.Round(period.OutputWH) / 1000, Currency: cur}
			row["prorated"] = a > e.StartTS || b < e.EndTS
			if detected != nil {
				row["detected"] = detected
			}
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
		delete(row, "archived")
		row["split"] = sp
		row["prorated"] = a > e.StartTS || b < e.EndTS
		if detected != nil {
			row["detected"] = detected
		}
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
	jsonOut(w, 200, map[string]any{"entries": out, "detect_min_w": s.teslaDetectMinW()})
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
	e.SourceSN = strings.TrimSpace(e.SourceSN)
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
	e.Archived = nil
	for _, o := range existing {
		// Saved output only fits the same battery and dates.
		if o.ID == e.ID && o.SourceSN == e.SourceSN && o.StartTS == e.StartTS && o.EndTS == e.EndTS {
			e.Archived = o.Archived
		}
		// A detected (no battery) entry looks at every battery, so it can't
		// share time with any other entry.
		clash := o.SourceSN == e.SourceSN || o.SourceSN == "" || e.SourceSN == ""
		if o.ID != e.ID && clash && e.StartTS < o.EndTS && o.StartTS < e.EndTS {
			fail(w, 409, "overlaps another entry ("+time.Unix(int64(o.StartTS), 0).In(s.energyLocation()).Format("Jan 2")+" – "+time.Unix(int64(o.EndTS), 0).In(s.energyLocation()).Format("Jan 2")+")")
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

const teslaDetectKey = "tesla_detect"

// teslaDetectMinW is the output, in watts, above which a battery minute is
// counted as Tesla charging when the battery isn't known (default 1000: the
// mobile connector draws about 1.4 kW at 12 A / 120 V).
func (s *Server) teslaDetectMinW() float64 {
	if raw, err := s.Store.Get("settings", teslaDetectKey); err == nil {
		if v, ok := raw["min_w"].(float64); ok && v >= 100 && v <= 20000 {
			return v
		}
	}
	return 1000
}

// detectTeslaOutput finds e's Tesla charging in history when the battery is not
// known: for every battery the car could charge from (each Jackery and
// EcoFlow device; Siseli inverters only feed the Explorer, so counting them
// would double count), it sums the energy of minutes whose output was at
// least teslaDetectMinW. Other large loads in those minutes are counted too.
func (s *Server) detectTeslaOutput(e chargeEntry, from, to float64) (float64, []map[string]any, error) {
	devices, err := s.reportDevices(nil)
	if err != nil {
		return 0, nil, err
	}
	minW := s.teslaDetectMinW()
	total := 0.0
	found := []map[string]any{}
	for _, d := range devices {
		sn := str(d, "device_sn")
		if !canDetect(sn) {
			continue
		}
		wh, minutes, err := s.entryOutput(e, sn, from, to, minW)
		if err != nil {
			return 0, nil, err
		}
		if wh <= 0 {
			continue
		}
		total += wh
		found = append(found, map[string]any{"device_sn": sn, "name": d["name"], "kwh": math.Round(wh) / 1000, "minutes": minutes})
	}
	return total, found, nil
}
