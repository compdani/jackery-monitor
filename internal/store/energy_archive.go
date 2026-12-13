package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	num "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// EnergyArchiveVersion is saved on every archived day.
const EnergyArchiveVersion = 1

// ArchiveOptions describes how to summarize a month.
type ArchiveOptions struct {
	Loc *time.Location
	// Main and expansion pack capacity weight the battery % saved per hour.
	MainWh, PackWh float64
	// HighOutputW is the output that counts as car charging; see HighOutputEnergy.
	HighOutputW float64
	// DryRun computes and verifies without writing anything.
	DryRun bool
	// BeforeCutoff runs in the archive transaction while minute detail is
	// still readable, to save values that depend on it.
	BeforeCutoff func(tx *Store, from, to float64) error
}

// ArchivedMonth reports one device's month and the detail behind it.
type ArchivedMonth struct {
	DeviceSN string             `json:"device_sn"`
	Month    string             `json:"month"`
	From     float64            `json:"from"`
	To       float64            `json:"to"`
	Days     int                `json:"days"`
	Hours    int                `json:"hours"`
	Totals   map[string]float64 `json:"totals"`
	// Detail counts the rows a later cleanup would delete.
	Detail map[string]int `json:"detail_rows"`
	// DetailBytes is the stored JSON in those rows.
	DetailBytes int64 `json:"detail_bytes"`
}

// ArchiveLimit is where detail must start: local midnight on the first day of
// the month before now's.
func ArchiveLimit(now time.Time, loc *time.Location) time.Time {
	now = now.In(loc)
	return time.Date(now.Year(), now.Month()-1, 1, 0, 0, 0, 0, loc)
}

// EnergySerials lists every device with minute data, including ones no longer
// on the account.
func (s *Store) EnergySerials() ([]string, error) {
	var out []string
	err := s.query(`SELECT DISTINCT device_sn FROM energy_minutes WHERE device_sn!='' ORDER BY device_sn`).Column(&out)
	return out, err
}

// NextArchiveMonth returns sn's oldest unarchived month that ends by limit.
// after continues past months a dry run has already covered.
func (s *Store) NextArchiveMonth(sn string, after float64, limit time.Time) (from, to time.Time, ok bool, err error) {
	start, err := s.EnergyCutoff(sn)
	if err != nil {
		return
	}
	start = math.Max(start, after)
	loc := limit.Location()
	if start == 0 {
		var first *float64
		if err = s.query(`SELECT min(ts) FROM energy_minutes WHERE device_sn={:sn}`).Bind(dbx.Params{"sn": sn}).Row(&first); err != nil || first == nil {
			return
		}
		t := time.Unix(int64(*first), 0).In(loc)
		from = time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
	} else {
		// Continue exactly at the cutoff, even after a timezone change.
		from = time.Unix(int64(start), 0).In(loc)
	}
	to = time.Date(from.Year(), from.Month()+1, 1, 0, 0, 0, 0, loc)
	return from, to, !to.After(limit), nil
}

var archiveTotals = []string{"input_wh", "output_wh", "solar_wh", "ac_input_wh", "solar_charge_diverted_wh", "transfer_in_wh", "solar_coverage_s", "minutes"}
var archiveAverages = []string{"input_w", "output_w", "solar_w", "ac_input_w", "soc", "system_soc"}

type archiveMinute struct {
	TS       float64  `db:"ts"`
	Input    float64  `db:"input_wh"`
	Output   float64  `db:"output_wh"`
	Solar    float64  `db:"solar_wh"`
	AC       float64  `db:"ac_input_wh"`
	Diverted float64  `db:"solar_charge_diverted_wh"`
	Transfer float64  `db:"transfer_in_wh"`
	Coverage float64  `db:"solar_coverage_s"`
	PeakSun  float64  `db:"peak_solar_w"`
	PeakOut  float64  `db:"peak_output_w"`
	InputW   *float64 `db:"input_w"`
	OutputW  *float64 `db:"output_w"`
	SolarW   *float64 `db:"solar_w"`
	ACW      *float64 `db:"ac_input_w"`
	SOC      *float64 `db:"soc"`
	System   *float64 `db:"system_soc"`
}

// archiveGroup accumulates minutes into an hour or a day.
type archiveGroup struct {
	start            float64
	v                map[string]float64 // columns, and running sums for averages
	minSOC, maxSOC   *float64
	minSys, maxSys   *float64
	minTemp, maxTemp *float64
	codes            map[string]bool
}

func newArchiveGroup(start float64) *archiveGroup {
	return &archiveGroup{start: start, v: map[string]float64{}, codes: map[string]bool{}}
}

func lower(to **float64, v *float64) {
	if v != nil && (*to == nil || *v < **to) {
		n := *v
		*to = &n
	}
}

func raise(to **float64, v *float64) {
	if v != nil && (*to == nil || *v > **to) {
		n := *v
		*to = &n
	}
}

func (g *archiveGroup) add(m archiveMinute, highW float64) {
	for k, v := range map[string]float64{"input_wh": m.Input, "output_wh": m.Output, "solar_wh": m.Solar, "ac_input_wh": m.AC,
		"solar_charge_diverted_wh": m.Diverted, "transfer_in_wh": m.Transfer, "solar_coverage_s": m.Coverage, "minutes": 1} {
		g.v[k] += v
	}
	g.v["peak_solar_w"] = math.Max(g.v["peak_solar_w"], m.PeakSun)
	g.v["peak_output_w"] = math.Max(g.v["peak_output_w"], m.PeakOut)
	if m.OutputW != nil && *m.OutputW >= highW {
		g.v["high_output_wh"] += m.Output
		g.v["high_output_minutes"]++
	}
	for k, v := range map[string]*float64{"input_w": m.InputW, "output_w": m.OutputW, "solar_w": m.SolarW, "ac_input_w": m.ACW, "soc": m.SOC, "system_soc": m.System} {
		if v != nil {
			g.v[k] += *v
			g.v[k+"_n"]++
		}
	}
	lower(&g.minSOC, m.SOC)
	raise(&g.maxSOC, m.SOC)
}

func (g *archiveGroup) average(column string) any {
	if g.v[column+"_n"] == 0 {
		return nil
	}
	return g.v[column] / g.v[column+"_n"]
}

type monthArchive struct {
	ArchivedMonth
	hours, days []*archiveGroup
}

// buildMonth summarizes [from, to) from the minute table, and battery
// temperature and error codes from raw samples.
func (s *Store) buildMonth(sn string, from, to time.Time, opt ArchiveOptions) (*monthArchive, error) {
	m := &monthArchive{ArchivedMonth: ArchivedMonth{DeviceSN: sn, Month: from.Format("2006-01"), From: float64(from.Unix()), To: float64(to.Unix()), Totals: map[string]float64{}}}
	var minutes []archiveMinute
	params := dbx.Params{"sn": sn, "live": m.From, "from": m.From, "to": m.To}
	if err := s.query(energyMinuteRows + " ORDER BY ts").Bind(params).All(&minutes); err != nil {
		return nil, err
	}
	hours, days := map[float64]*archiveGroup{}, map[string]*archiveGroup{}
	dayOf := func(ts float64) string { return time.Unix(int64(ts), 0).In(opt.Loc).Format("2006-01-02") }
	for _, row := range minutes {
		_, offset := time.Unix(int64(row.TS), 0).In(opt.Loc).Zone()
		// The first hour can start at the cutoff instead of on the hour.
		start := math.Max(m.From, math.Floor((row.TS+float64(offset))/3600)*3600-float64(offset))
		if hours[start] == nil {
			hours[start] = newArchiveGroup(start)
			m.hours = append(m.hours, hours[start])
		}
		hours[start].add(row, opt.HighOutputW)
		date := dayOf(row.TS)
		if days[date] == nil {
			t := time.Unix(int64(row.TS), 0).In(opt.Loc)
			midnight := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, opt.Loc)
			days[date] = newArchiveGroup(math.Max(m.From, float64(midnight.Unix())))
			m.days = append(m.days, days[date])
		}
		days[date].add(row, opt.HighOutputW)
	}
	sort.Slice(m.hours, func(i, j int) bool { return m.hours[i].start < m.hours[j].start })

	// Pack-weighted battery % needs pack detail, so save it per hour.
	weighted := make([]map[string]any, len(m.hours))
	for i, h := range m.hours {
		weighted[i] = map[string]any{"ts": h.start, "battery_pct": h.average("soc"), "system_soc": h.average("system_soc")}
	}
	if err := s.DecorateHistorySOC(sn, weighted, opt.MainWh, opt.PackWh); err != nil {
		return nil, err
	}
	for i, h := range m.hours {
		delete(h.v, "system_soc")
		n := h.v["system_soc_n"]
		delete(h.v, "system_soc_n")
		if weighted[i]["system_soc"] == nil {
			continue
		}
		v := num.FloatFrom(weighted[i], "system_soc")
		if n == 0 {
			n = h.v["soc_n"]
		}
		h.v["system_soc"], h.v["system_soc_n"] = v*n, n
		day := days[dayOf(h.start)]
		lower(&day.minSys, &v)
		raise(&day.maxSys, &v)
	}

	// Quarter hours fall inside one local day in every timezone.
	var extras []struct {
		TS      float64  `db:"ts"`
		MinTemp *float64 `db:"min_temp"`
		MaxTemp *float64 `db:"max_temp"`
		Codes   *string  `db:"codes"`
	}
	if err := s.query(`SELECT ts,min(temp) AS min_temp,max(temp) AS max_temp,
 json_group_array(DISTINCT code) FILTER (WHERE code IS NOT NULL AND code NOT IN (0,'','0')) AS codes
 FROM (SELECT cast(ts/900 AS INTEGER)*900 AS ts,json_extract(payload,'$.battery_temp_c') AS temp,json_extract(payload,'$.error_code') AS code
 FROM samples WHERE device_sn={:sn} AND ts>={:from} AND ts<{:to}) GROUP BY ts`).Bind(params).All(&extras); err != nil {
		return nil, err
	}
	for _, e := range extras {
		day := days[dayOf(e.TS)]
		if day == nil {
			continue
		}
		lower(&day.minTemp, e.MinTemp)
		raise(&day.maxTemp, e.MaxTemp)
		if e.Codes != nil {
			var codes []any
			if err := json.Unmarshal([]byte(*e.Codes), &codes); err != nil {
				return nil, err
			}
			for _, c := range codes {
				day.codes[text(c)] = true
			}
		}
	}

	m.Days, m.Hours = len(m.days), len(m.hours)
	for _, h := range m.hours {
		for _, k := range archiveTotals {
			m.Totals[k] += h.v[k]
		}
	}
	return m, m.matches("days", sumGroups(m.days))
}

func sumGroups(groups []*archiveGroup) map[string]float64 {
	out := map[string]float64{}
	for _, g := range groups {
		for _, k := range archiveTotals {
			out[k] += g.v[k]
		}
	}
	return out
}

// matches compares totals with the month's, allowing only rounding noise.
func (m *monthArchive) matches(what string, got map[string]float64) error {
	for _, k := range archiveTotals {
		if want := m.Totals[k]; math.Abs(got[k]-want) > 1e-6*math.Max(1, math.Abs(want)) {
			return fmt.Errorf("archive %s %s: %s %s is %v, want %v", m.DeviceSN, m.Month, what, k, got[k], want)
		}
	}
	return nil
}

func archiveSum(columns []string) string {
	out := make([]string, len(columns))
	for i, c := range columns {
		out[i] = "coalesce(sum(" + c + "),0) AS " + c
	}
	return strings.Join(out, ",")
}

// verify compares the month's totals with what SQL sums from table.
func (m *monthArchive) verify(s *Store, table string) error {
	ts, columns := "ts", archiveSum(archiveTotals)
	if table == "energy_minutes" {
		columns = archiveSum(archiveTotals[:len(archiveTotals)-1]) + ",count(*) AS minutes"
	} else if table == "energy_daily" {
		ts = "day_start"
	}
	row := dbx.NullStringMap{}
	if err := s.query("SELECT " + columns + " FROM " + table + " WHERE device_sn={:sn} AND " + ts + ">={:from} AND " + ts + "<{:to}").
		Bind(dbx.Params{"sn": m.DeviceSN, "from": m.From, "to": m.To}).One(row); err != nil {
		return err
	}
	got := map[string]float64{}
	for _, k := range archiveTotals {
		v, ok := num.Parse(row[k].String)
		if !ok {
			return fmt.Errorf("archive %s: unreadable %s total", table, k)
		}
		got[k] = v
	}
	return m.matches(table, got)
}

// archiveReady refuses months whose minutes are missing or about to change.
func (s *Store) archiveReady(sn string, to float64) error {
	ready, err := s.Get("settings", "energy_ready:"+sn)
	if err != nil && !missing(err) {
		return err
	}
	dirty, err := s.Get("settings", "energy_dirty:"+sn)
	if err != nil && !missing(err) {
		return err
	}
	if !rollupsReady(ready) || (dirty != nil && num.FloatFrom(dirty, "since") < to) {
		return ErrEnergyBuilding
	}
	if packs, err := s.packMinutesReady(sn); err != nil {
		return err
	} else if !packs {
		return ErrEnergyBuilding
	}
	return nil
}

// ArchiveMonth saves [from, to) as permanent hourly and daily summaries and
// moves the device's cutoff to to. Nothing is deleted. The slow reads happen
// before the transaction, so live readings aren't held up.
func (s *Store) ArchiveMonth(sn string, from, to time.Time, opt ArchiveOptions) (*ArchivedMonth, error) {
	if opt.Loc == nil {
		return nil, errors.New("archive needs a timezone")
	}
	if opt.HighOutputW <= 0 {
		return nil, errors.New("archive needs a high output threshold")
	}
	if err := s.archiveReady(sn, float64(to.Unix())); err != nil {
		return nil, err
	}
	m, err := s.buildMonth(sn, from, to, opt)
	if err != nil {
		return nil, err
	}
	if err := m.verify(s, "energy_minutes"); err != nil {
		return nil, err
	}
	m.Detail = map[string]int{}
	for _, table := range []string{"samples", "battery_packs", "energy_minutes", "pack_minutes"} {
		size := "0"
		if table == "samples" || table == "battery_packs" {
			size = "coalesce(sum(length(payload)),0)"
		}
		var n int
		var bytes int64
		if err := s.query("SELECT count(*),"+size+" FROM "+table+" WHERE device_sn={:sn} AND ts>={:from} AND ts<{:to}").
			Bind(dbx.Params{"sn": sn, "from": m.From, "to": m.To}).Row(&n, &bytes); err != nil {
			return nil, err
		}
		m.Detail[table] = n
		m.DetailBytes += bytes
	}
	if opt.DryRun {
		return &m.ArchivedMonth, nil
	}
	err = s.App.RunInTransaction(func(app core.App) error {
		tx := &Store{App: app, ctx: s.ctx}
		cutoff, err := tx.EnergyCutoff(sn)
		if err != nil {
			return err
		}
		if cutoff > m.From {
			return fmt.Errorf("archive %s %s: already archived", sn, m.Month)
		}
		// A reading may have arrived since the summary was computed.
		if err := tx.archiveReady(sn, m.To); err != nil {
			return err
		}
		if err := m.verify(tx, "energy_minutes"); err != nil {
			return err
		}
		if opt.BeforeCutoff != nil {
			if err := opt.BeforeCutoff(tx, m.From, m.To); err != nil {
				return err
			}
		}
		if err := tx.insertArchive(m, opt); err != nil {
			return err
		}
		for _, table := range []string{"energy_hours", "energy_daily"} {
			if err := m.verify(tx, table); err != nil {
				return err
			}
		}
		return tx.Put("settings", energyCutoffKey(sn), sn, map[string]any{"until": m.To, "timezone": opt.Loc.String(), "ts": float64(time.Now().Unix())})
	})
	if err != nil {
		return nil, err
	}
	return &m.ArchivedMonth, nil
}

func (s *Store) insertArchive(m *monthArchive, opt ArchiveOptions) error {
	or0 := func(v *float64) float64 {
		if v == nil {
			return 0
		}
		return *v
	}
	row := func(g *archiveGroup) dbx.Params {
		p := dbx.Params{"id": ID()[:15], "device_sn": m.DeviceSN, "min_soc": or0(g.minSOC), "max_soc": or0(g.maxSOC),
			"peak_solar_w": g.v["peak_solar_w"], "peak_output_w": g.v["peak_output_w"]}
		for _, k := range archiveTotals {
			p[k] = g.v[k]
		}
		return p
	}
	insert := func(table string, p dbx.Params) error {
		_, err := s.App.DB().Insert(table, p).WithContext(s.context()).Execute()
		return err
	}
	for _, h := range m.hours {
		p := row(h)
		p["ts"] = h.start
		p["high_output_wh"], p["high_output_minutes"] = h.v["high_output_wh"], h.v["high_output_minutes"]
		for _, k := range archiveAverages {
			p[k] = num.FloatValue(h.average(k))
			p[k+"_n"] = h.v[k+"_n"]
		}
		if err := insert("energy_hours", p); err != nil {
			return err
		}
	}
	for _, d := range m.days {
		codes := make([]string, 0, len(d.codes))
		for c := range d.codes {
			codes = append(codes, c)
		}
		sort.Strings(codes)
		encoded, _ := json.Marshal(codes)
		p := row(d)
		for k, v := range map[string]any{
			"date": time.Unix(int64(d.start), 0).In(opt.Loc).Format("2006-01-02"), "day_start": d.start, "timezone": opt.Loc.String(),
			"has_soc": d.minSOC != nil, "avg_soc": num.FloatValue(d.average("soc")),
			"has_system_soc": d.minSys != nil, "min_system_soc": or0(d.minSys), "max_system_soc": or0(d.maxSys),
			"has_battery_temp": d.minTemp != nil, "min_battery_temp_c": or0(d.minTemp), "max_battery_temp_c": or0(d.maxTemp),
			"error_codes": string(encoded), "high_output_min_w": opt.HighOutputW,
			"archived_at": float64(time.Now().Unix()), "version": EnergyArchiveVersion,
		} {
			p[k] = v
		}
		if err := insert("energy_daily", p); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) context() context.Context {
	if s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// Battery % at a smart-charge decision's sunrise, for the main unit and
// weighted with expansion packs.
const (
	SunriseSOCKey       = "actual_sunrise_soc_pct"
	SunriseSystemSOCKey = "actual_sunrise_system_soc_pct"
)

// SaveSunriseSOC stores the battery % at each smart-charge decision's sunrise
// in [from, to), so results outlive the readings.
func (s *Store) SaveSunriseSOC(sn string, from, to, mainWh, packWh float64) error {
	var rows []struct {
		ID      string  `db:"id"`
		Sunrise float64 `db:"sunrise"`
	}
	// Decisions look at most two days ahead.
	err := s.query(`SELECT id,json_extract(payload,'$.sunrise_ts') AS sunrise FROM automation_decisions
 WHERE device_sn={:sn} AND ts>={:from}-172800 AND ts<{:to}
 AND (json_extract(payload,'$.controller')='smart_charge' OR json_extract(payload,'$._legacy_table')='smart_charge_decisions')
 AND json_extract(payload,'$.sunrise_ts')>={:from} AND json_extract(payload,'$.sunrise_ts')<{:to}`).
		Bind(dbx.Params{"sn": sn, "from": from, "to": to}).All(&rows)
	if err != nil {
		return err
	}
	type reading struct{ soc, system *float64 }
	known := map[float64]reading{} // many decisions share one sunrise
	for _, r := range rows {
		at, ok := known[r.Sunrise]
		if !ok {
			if at.soc, err = s.SystemSOCAt(sn, r.Sunrise, 0, 0); err != nil {
				return err
			}
			if at.system, err = s.SystemSOCAt(sn, r.Sunrise, mainWh, packWh); err != nil {
				return err
			}
			known[r.Sunrise] = at
		}
		if at.soc == nil {
			continue
		}
		if _, err := s.query(`UPDATE automation_decisions SET payload=json_set(payload,'$.` + SunriseSOCKey + `',{:soc},'$.` + SunriseSystemSOCKey + `',{:system}) WHERE id={:id}`).
			Bind(dbx.Params{"id": r.ID, "soc": *at.soc, "system": *at.system}).Execute(); err != nil {
			return err
		}
	}
	return nil
}
