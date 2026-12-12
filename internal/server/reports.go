package server

// Calendar-month energy totals and on-demand reports (energy, Tesla
// charging, automations) with JSON and CSV output.

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
)

// monthBounds returns the local calendar month containing t: [start, end).
func monthBounds(t time.Time) (time.Time, time.Time) {
	start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, t.Location())
	return start, start.AddDate(0, 1, 0)
}

// periodEnergy is one device's energy and savings over [from, to).
func (s *Server) periodEnergy(sn string, from, to float64, plan automation.CostPlan) (map[string]any, error) {
	p, err := s.Store.EnergyPeriod(sn, from, to)
	if err != nil {
		return nil, err
	}
	loc := s.energyLocation()
	// Savings need hourly rows for time-of-use plans.
	summary, err := s.Store.EnergySummaryAtLocation(sn, from, loc)
	if err != nil {
		return nil, err
	}
	rows := []automation.Energy{}
	for _, m := range summary {
		ts := num.FloatFrom(m, "ts")
		if ts >= to {
			continue
		}
		ac := num.FloatFrom(m, "ac_input_wh")
		off := int(num.FloatFrom(m, "utc_offset_s"))
		rows = append(rows, automation.Energy{TS: int64(ts), InputWH: num.FloatFrom(m, "input_wh"), OutputWH: num.FloatFrom(m, "output_wh"), SolarWH: num.FloatFrom(m, "solar_wh"), ACInputWH: &ac, UTCOffsetSeconds: &off})
	}
	_, off := time.Unix(int64(from), 0).In(loc).Zone()
	out, _ := toMap(p)
	out["device_sn"] = sn
	out["savings"] = automation.Savings(rows, plan, off)
	return out, nil
}

// energyMonths lists the last n local calendar months (newest first),
// including the current, partial month, from one hourly summary query.
func (s *Server) energyMonths(sn string, n int, now time.Time) ([]map[string]any, error) {
	plan, _ := s.costPlan()
	loc := s.energyLocation()
	cur, _ := monthBounds(now.In(loc))
	oldest := cur.AddDate(0, -(n - 1), 0)
	summary, err := s.Store.EnergySummaryAtLocation(sn, float64(oldest.Unix()), loc)
	if err != nil {
		return nil, err
	}
	type acc struct {
		rows                     []automation.Energy
		input, output, solar, ac float64
	}
	by := map[string]*acc{}
	for _, m := range summary {
		ts := num.FloatFrom(m, "ts")
		key := time.Unix(int64(ts), 0).In(loc).Format("2006-01")
		a := by[key]
		if a == nil {
			a = &acc{}
			by[key] = a
		}
		ac := num.FloatFrom(m, "ac_input_wh")
		off := int(num.FloatFrom(m, "utc_offset_s"))
		e := automation.Energy{TS: int64(ts), InputWH: num.FloatFrom(m, "input_wh"), OutputWH: num.FloatFrom(m, "output_wh"), SolarWH: num.FloatFrom(m, "solar_wh"), ACInputWH: &ac, UTCOffsetSeconds: &off}
		a.rows = append(a.rows, e)
		a.input += e.InputWH
		a.output += e.OutputWH
		a.solar += e.SolarWH
		a.ac += ac
	}
	out := []map[string]any{}
	for i := 0; i < n; i++ {
		start := cur.AddDate(0, -i, 0)
		end := start.AddDate(0, 1, 0)
		key := start.Format("2006-01")
		a := by[key]
		if a == nil {
			a = &acc{}
		}
		_, off := start.Zone()
		transfer := 0.0
		if p, err := s.Store.EnergyPeriod(sn, float64(start.Unix()), float64(end.Unix())); err == nil {
			transfer = p.TransferWH
		}
		out = append(out, map[string]any{
			"month": key, "label": start.Format("January 2006"), "partial": i == 0,
			"from": float64(start.Unix()), "to": float64(end.Unix()),
			"input_wh": a.input, "output_wh": a.output, "solar_wh": a.solar, "ac_input_wh": a.ac, "transfer_in_wh": transfer,
			"savings": automation.Savings(a.rows, plan, off),
		})
	}
	return out, nil
}

// ---------------------------------------------------------------- reports

type reportRequest struct {
	From     float64  `json:"from"`
	To       float64  `json:"to"`
	Month    string   `json:"month"` // YYYY-MM, instead of from/to
	Year     int      `json:"year"`  // instead of from/to
	Devices  []string `json:"devices"`
	Sections []string `json:"sections"` // energy | tesla | automations
}

func (q *reportRequest) resolve(loc *time.Location, now time.Time) error {
	switch {
	case q.Month != "":
		t, err := time.ParseInLocation("2006-01", q.Month, loc)
		if err != nil {
			return errors.New("month must be YYYY-MM")
		}
		a, b := monthBounds(t)
		q.From, q.To = float64(a.Unix()), float64(b.Unix())
	case q.Year > 0:
		a := time.Date(q.Year, 1, 1, 0, 0, 0, 0, loc)
		q.From, q.To = float64(a.Unix()), float64(a.AddDate(1, 0, 0).Unix())
	}
	if q.To <= q.From || q.From <= 0 {
		return errors.New("a period is required (month, year, or from/to)")
	}
	if q.To > float64(now.Unix()) {
		q.To = float64(now.Unix())
	}
	if q.To <= q.From {
		return errors.New("the period is in the future")
	}
	if q.To-q.From > 3*366*86400 {
		return errors.New("a report can span at most 3 years")
	}
	if len(q.Sections) == 0 {
		q.Sections = []string{"energy", "tesla", "automations"}
	}
	return nil
}

func (q reportRequest) has(section string) bool {
	for _, s := range q.Sections {
		if s == section {
			return true
		}
	}
	return false
}

// reportDevices is the requested devices, or every known device.
func (s *Server) reportDevices(req []string) ([]map[string]any, error) {
	rows, err := s.Store.List("devices", "", 0, 0)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, sn := range req {
		want[sn] = true
	}
	out := []map[string]any{}
	for _, r := range rows {
		d, _ := r["device"].(map[string]any)
		sn := str(d, "device_sn")
		if sn == "" {
			continue
		}
		if len(want) > 0 && !want[sn] {
			continue
		}
		name := str(d, "name")
		if name == "" {
			name = sn
		}
		out = append(out, map[string]any{"device_sn": sn, "name": name, "source": str(d, "source")})
	}
	sort.Slice(out, func(i, j int) bool { return str(out[i], "name") < str(out[j], "name") })
	return out, nil
}

func (s *Server) buildReport(q reportRequest) (map[string]any, error) {
	loc := s.energyLocation()
	plan, cur := s.costPlan()
	out := map[string]any{
		"from": q.From, "to": q.To, "sections": q.Sections, "currency": cur,
		"from_label":   time.Unix(int64(q.From), 0).In(loc).Format("Jan 2, 2006"),
		"to_label":     time.Unix(int64(q.To), 0).In(loc).Format("Jan 2, 2006"),
		"generated_at": float64(time.Now().Unix()),
	}
	devices, err := s.reportDevices(q.Devices)
	if err != nil {
		return nil, err
	}
	out["devices"] = devices
	if q.has("energy") {
		rows := []map[string]any{}
		fleet := map[string]float64{}
		for _, d := range devices {
			sn := str(d, "device_sn")
			e, err := s.periodEnergy(sn, q.From, q.To, plan)
			if err != nil {
				return nil, err
			}
			e["name"] = d["name"]
			rows = append(rows, e)
			for _, k := range []string{"input_wh", "output_wh", "solar_wh", "ac_input_wh", "transfer_in_wh"} {
				fleet[k] += num.FloatFrom(e, k)
			}
		}
		out["energy"] = map[string]any{"devices": rows, "fleet": fleet,
			"note": "Fleet totals add each device; transfer_in_wh is energy one battery received from another (JJN → Explorer) and is neither solar nor grid."}
	}
	if q.has("tesla") {
		entries, err := s.loadChargeEntries()
		if err != nil {
			return nil, err
		}
		total, rows, err := s.chargeOverPeriod(entries, q.From, q.To)
		if err != nil {
			return nil, err
		}
		out["tesla"] = map[string]any{"totals": total, "entries": rows,
			"note": "Charged total is what you entered. From solar = the source battery's output over the same period (capped at the total); from the wall = the rest. No charging loss is applied, and the source's output includes anything else it powered."}
	}
	if q.has("automations") {
		rows, err := s.Store.ListRange("automation_decisions", "", q.From, q.To, 5000)
		if err != nil {
			return nil, err
		}
		fired, failed := 0, 0
		byRule := map[string]map[string]any{}
		for _, r := range rows {
			trig := str(r, "trigger")
			if trig == "rule_step" {
				if r["executed"] == false {
					failed++
				}
				continue
			}
			name := str(r, "rule_name")
			if name == "" {
				name = str(r, "controller")
			}
			if name == "" {
				continue
			}
			fired++
			agg := byRule[name]
			if agg == nil {
				agg = map[string]any{"name": name, "count": 0.0, "last": 0.0}
				byRule[name] = agg
			}
			agg["count"] = num.FloatFrom(agg, "count") + 1
			agg["last"] = math.Max(num.FloatFrom(agg, "last"), num.FloatFrom(r, "ts"))
		}
		list := []map[string]any{}
		for _, v := range byRule {
			list = append(list, v)
		}
		sort.Slice(list, func(i, j int) bool { return num.FloatFrom(list[i], "count") > num.FloatFrom(list[j], "count") })
		out["automations"] = map[string]any{"decisions": fired, "failed_steps": failed, "by_rule": list}
	}
	return out, nil
}

// reportCSV flattens a report: one section per block.
func reportCSV(rep map[string]any) []byte {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	f := func(v float64) string { return strconv.FormatFloat(v, 'f', 3, 64) }
	_ = w.Write([]string{"report", fmt.Sprint(rep["from_label"]), fmt.Sprint(rep["to_label"])})
	if e, ok := rep["energy"].(map[string]any); ok {
		_ = w.Write(nil)
		_ = w.Write([]string{"device", "device_sn", "output_kwh", "input_kwh", "solar_kwh", "grid_kwh", "transfer_in_kwh"})
		rows, _ := e["devices"].([]map[string]any)
		for _, r := range rows {
			_ = w.Write([]string{str(r, "name"), str(r, "device_sn"), f(num.FloatFrom(r, "output_wh") / 1000), f(num.FloatFrom(r, "input_wh") / 1000), f(num.FloatFrom(r, "solar_wh") / 1000), f(num.FloatFrom(r, "ac_input_wh") / 1000), f(num.FloatFrom(r, "transfer_in_wh") / 1000)})
		}
	}
	if t, ok := rep["tesla"].(map[string]any); ok {
		_ = w.Write(nil)
		_ = w.Write([]string{"tesla_entry_start", "tesla_entry_end", "source_sn", "charged_kwh", "from_solar_kwh", "from_wall_kwh", "wall_cost", "note"})
		rows, _ := t["entries"].([]map[string]any)
		for _, r := range rows {
			sp, _ := r["split"].(chargeSplit)
			_ = w.Write([]string{time.Unix(int64(num.FloatFrom(r, "start_ts")), 0).Format(time.RFC3339), time.Unix(int64(num.FloatFrom(r, "end_ts")), 0).Format(time.RFC3339), str(r, "source_sn"), f(sp.ChargedKWh), f(sp.SolarKWh), f(sp.WallKWh), strconv.FormatFloat(sp.WallCost, 'f', 2, 64), str(r, "note")})
		}
		if tot, ok := t["totals"].(chargeSplit); ok {
			_ = w.Write([]string{"total", "", "", f(tot.ChargedKWh), f(tot.SolarKWh), f(tot.WallKWh), strconv.FormatFloat(tot.WallCost, 'f', 2, 64), ""})
		}
	}
	if a, ok := rep["automations"].(map[string]any); ok {
		_ = w.Write(nil)
		_ = w.Write([]string{"automation", "firings", "last_fired"})
		rows, _ := a["by_rule"].([]map[string]any)
		for _, r := range rows {
			_ = w.Write([]string{str(r, "name"), strconv.Itoa(int(num.FloatFrom(r, "count"))), time.Unix(int64(num.FloatFrom(r, "last")), 0).Format(time.RFC3339)})
		}
	}
	w.Flush()
	return buf.Bytes()
}

const reportPresetsKey = "report_presets"

// reportRoutes serves /api/reports/*.
func (s *Server) reportRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	switch {
	case r.URL.Path == "/api/reports/generate" && r.Method == "POST":
		var q reportRequest
		if err := fromMap(b, &q); err != nil {
			fail(w, 400, "invalid report request: "+err.Error())
			return true
		}
		if err := q.resolve(s.energyLocation(), time.Now()); err != nil {
			fail(w, 400, err.Error())
			return true
		}
		rep, err := s.buildReport(q)
		if errors.Is(err, store.ErrEnergyBuilding) {
			jsonOut(w, 202, map[string]any{"building": true})
			return true
		}
		if err != nil {
			storageError(w, err)
			return true
		}
		if r.URL.Query().Get("format") == "csv" || str(b, "format") == "csv" {
			name := "report-" + time.Unix(int64(q.From), 0).In(s.energyLocation()).Format("2006-01-02") + ".csv"
			w.Header().Set("Content-Type", "text/csv; charset=utf-8")
			w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
			w.WriteHeader(200)
			_, _ = w.Write(reportCSV(rep))
			return true
		}
		jsonOut(w, 200, rep)
	case r.URL.Path == "/api/reports/presets" && r.Method == "GET":
		raw, err := s.Store.Get("settings", reportPresetsKey)
		if err != nil && !isMissing(err) {
			storageError(w, err)
			return true
		}
		presets, _ := raw["presets"].([]any)
		if presets == nil {
			presets = []any{}
		}
		jsonOut(w, 200, map[string]any{"presets": presets})
	case r.URL.Path == "/api/reports/presets" && r.Method == "POST":
		presets, ok := b["presets"].([]any)
		if !ok || len(presets) > 50 {
			fail(w, 400, "presets must be a list (at most 50)")
			return true
		}
		for _, p := range presets {
			m, ok := p.(map[string]any)
			if !ok || strings.TrimSpace(str(m, "name")) == "" {
				fail(w, 400, "each preset needs a name")
				return true
			}
		}
		if err := s.Store.Put("settings", reportPresetsKey, "", map[string]any{"presets": presets}); err != nil {
			storageError(w, err)
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true, "presets": presets})
	default:
		return false
	}
	return true
}
