package store

import (
	"database/sql"
	"errors"
	numutil "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	"math"
	"time"
)

// EnsureEnergyRollups materializes once, then reconciles only ranges dirtied by
// sample writes. Dirty markers and samples share a transaction, as do rebuilds
// and marker removal, so updates cannot be lost during reconciliation.
func missing(err error) bool { return errors.Is(err, sql.ErrNoRows) }

const EnergyRollupVersion = 4

var ErrEnergyBuilding = errors.New("energy history is being prepared")

func rollupsReady(row map[string]any) bool {
	return row != nil && numutil.FloatFrom(row, "version") == EnergyRollupVersion && row["ready"] == true
}

// One call performs at most one UTC day of work. Cursor state survives restart;
// callers can expose progress while the lifecycle worker advances remaining days.
func (s *Store) EnsureEnergyRollups(sn string) error {
	readyKey, dirtyKey := "energy_ready:"+sn, "energy_dirty:"+sn
	ready, err := s.Get("settings", readyKey)
	if err != nil && !missing(err) {
		return err
	}
	dirty, err := s.Get("settings", dirtyKey)
	if err != nil && !missing(err) {
		return err
	}
	if rollupsReady(ready) && dirty == nil {
		return nil
	}
	building := false
	err = s.App.RunInTransaction(func(app core.App) error {
		tx := &Store{App: app, ctx: s.ctx}
		ready, err := tx.Get("settings", readyKey)
		if err != nil && !missing(err) {
			return err
		}
		dirty, err := tx.Get("settings", dirtyKey)
		if err != nil && !missing(err) {
			return err
		}
		// Archived minutes can't be rebuilt once their readings are deleted.
		cutoff, err := tx.EnergyCutoff(sn)
		if err != nil {
			return err
		}
		if rollupsReady(ready) && dirty == nil {
			return nil
		}
		if ready == nil || numutil.FloatFrom(ready, "version") != EnergyRollupVersion {
			var bounds struct {
				First *float64 `db:"first"`
				Last  *float64 `db:"last"`
			}
			err := tx.query(`SELECT min(first) AS first,max(last) AS last FROM (
 SELECT min(ts) AS first,max(ts) AS last FROM samples WHERE device_sn={:sn}
 UNION ALL SELECT min(ts) AS first,max(ts) AS last FROM energy_minutes WHERE device_sn={:sn})`).Bind(dbx.Params{"sn": sn}).One(&bounds)
			if err != nil {
				return err
			}
			first, last := 0.0, 0.0
			if bounds.First != nil {
				first = math.Max(cutoff, math.Floor(math.Max(0, *bounds.First)/86400)*86400)
				last = math.Ceil((*bounds.Last+1800)/86400) * 86400
			}
			ready = map[string]any{"version": EnergyRollupVersion, "cursor": first, "until": last, "ready": first >= last}
			// Everything committed before this point is covered by the initial cursor.
			if dirty != nil {
				if err := tx.Delete("settings", dirtyKey); err != nil {
					return err
				}
				dirty = nil
			}
		}
		initial := !rollupsReady(ready)
		since, until := 0.0, 0.0
		if initial {
			since = numutil.FloatFrom(ready, "cursor")
			until = math.Min(numutil.FloatFrom(ready, "until"), since+86400)
		} else if dirty != nil {
			since = math.Max(cutoff, math.Floor(numutil.FloatFrom(dirty, "since")/60)*60)
			until = math.Min(math.Ceil(numutil.FloatFrom(dirty, "until")/60)*60, math.Floor(since/86400)*86400+86400)
		}
		if until > since {
			if err := tx.rebuildEnergyMinutes(sn, since, until); err != nil {
				return err
			}
		}
		if initial {
			ready["cursor"] = until
			ready["ready"] = until >= numutil.FloatFrom(ready, "until")
		} else if dirty != nil {
			if until < numutil.FloatFrom(dirty, "until") {
				dirty["since"] = until
				if err := tx.Put("settings", dirtyKey, sn, dirty); err != nil {
					return err
				}
			} else {
				if err := tx.Delete("settings", dirtyKey); err != nil {
					return err
				}
				dirty = nil
			}
		}
		ready["ts"] = float64(time.Now().Unix())
		if err := tx.Put("settings", readyKey, sn, ready); err != nil {
			return err
		}
		building = !rollupsReady(ready) || dirty != nil
		return nil
	})
	if err != nil {
		return err
	}
	if building {
		return ErrEnergyBuilding
	}
	return nil
}

// rebuildEnergyMinutes replaces a device's minutes in [since, until) with
// ones built from its samples. Call it inside a transaction.
func (s *Store) rebuildEnergyMinutes(sn string, since, until float64) error {
	minutes, err := s.energyMinutesRange(sn, since, until)
	if err != nil {
		return err
	}
	_, err = s.query("DELETE FROM energy_minutes WHERE device_sn={:sn} AND ts>={:since} AND ts<{:until}").Bind(dbx.Params{"sn": sn, "since": since, "until": until}).Execute()
	if err != nil {
		return err
	}
	for _, row := range minutes {
		params := dbx.Params{
			"id": ID()[:15], "sn": sn, "ts": numutil.FloatFrom(row, "ts"),
			"input": numutil.FloatFrom(row, "input_wh"), "output": numutil.FloatFrom(row, "output_wh"),
			"solar": numutil.FloatFrom(row, "solar_wh"), "ac": numutil.FloatFrom(row, "ac_input_wh"),
			"diverted": numutil.FloatFrom(row, "solar_charge_diverted_wh"), "coverage": numutil.FloatFrom(row, "solar_coverage_s"),
			"transfer": numutil.FloatFrom(row, "transfer_in_wh"),
		}
		for column, field := range minuteTelemetry {
			params[column] = numutil.FloatFrom(row, field)
			params["has_"+column] = row[field] != nil
		}
		_, err := s.query(`INSERT INTO energy_minutes (
    id,device_sn,ts,input_wh,output_wh,solar_wh,ac_input_wh,solar_charge_diverted_wh,solar_coverage_s,transfer_in_wh,
    input_w,output_w,solar_w,ac_input_w,soc,system_soc,has_input_w,has_output_w,has_solar_w,has_ac_input_w,has_soc,has_system_soc)
    VALUES ({:id},{:sn},{:ts},{:input},{:output},{:solar},{:ac},{:diverted},{:coverage},{:transfer},
    {:input_w},{:output_w},{:solar_w},{:ac_input_w},{:soc},{:system_soc},{:has_input_w},{:has_output_w},{:has_solar_w},{:has_ac_input_w},{:has_soc},{:has_system_soc})`).Bind(params).Execute()
		if err != nil {
			return err
		}
	}
	return nil
}

// energyRefreshKey marks a device whose minutes are rebuilt in the
// background after a calculation change: {cursor, until}.
func energyRefreshKey(sn string) string { return "energy_refresh:" + sn }

// RefreshEnergyRollups rebuilds one UTC day of a device's minutes marked
// for refresh and reports whether days remain. Unlike a version change,
// reads keep using the existing minutes meanwhile, so nothing falls back to
// decoding raw readings.
func (s *Store) RefreshEnergyRollups(sn string) (bool, error) {
	if marker, err := s.Get("settings", energyRefreshKey(sn)); missing(err) || marker == nil {
		return false, nil
	} else if err != nil {
		return false, err
	}
	more := false
	err := s.App.RunInTransaction(func(app core.App) error {
		tx := &Store{App: app, ctx: s.ctx}
		marker, err := tx.Get("settings", energyRefreshKey(sn))
		if missing(err) {
			return nil
		} else if err != nil {
			return err
		}
		cutoff, err := tx.EnergyCutoff(sn)
		if err != nil {
			return err
		}
		since := math.Max(numutil.FloatFrom(marker, "cursor"), cutoff)
		end := numutil.FloatFrom(marker, "until")
		until := math.Min(end, math.Floor(since/86400)*86400+86400)
		if until > since {
			if err := tx.rebuildEnergyMinutes(sn, since, until); err != nil {
				return err
			}
		}
		if until >= end {
			return tx.Delete("settings", energyRefreshKey(sn))
		}
		more = true
		marker["cursor"] = until
		return tx.Put("settings", energyRefreshKey(sn), sn, marker)
	})
	return more, err
}

var minuteTelemetry = map[string]string{
	"input_w": "last_input_w", "output_w": "last_output_w", "solar_w": "last_solar_w",
	"ac_input_w": "last_ac_input_w", "soc": "last_battery_pct", "system_soc": "system_soc",
}

// Small typed SQL rows avoid decoding telemetry JSON during stats requests.
type energySummary struct {
	TS         float64  `db:"ts"`
	Input      float64  `db:"input_wh"`
	Output     float64  `db:"output_wh"`
	Solar      float64  `db:"solar_wh"`
	AC         float64  `db:"ac_input_wh"`
	Diverted   float64  `db:"solar_charge_diverted_wh"`
	PeakSolar  float64  `db:"peak_solar_w"`
	PeakOutput float64  `db:"peak_output_w"`
	MinSOC     *float64 `db:"min_soc"`
	MaxSOC     *float64 `db:"max_soc"`
}

// Coalesced so a window without readings is 0, not a NULL scan error.
const summaryColumns = `coalesce(sum(input_wh),0) AS input_wh,coalesce(sum(output_wh),0) AS output_wh,coalesce(sum(solar_wh),0) AS solar_wh,coalesce(sum(ac_input_wh),0) AS ac_input_wh,coalesce(sum(solar_charge_diverted_wh),0) AS solar_charge_diverted_wh`
const rangeColumns = `max(peak_solar_w) AS peak_solar_w,max(peak_output_w) AS peak_output_w,min(min_soc) AS min_soc,max(max_soc) AS max_soc`

// EnergySummary returns hourly energy for exact window cutoffs and TOU savings.
// SQL scans indexed numeric rollups; Go receives at most 24 rows per day.
func (s *Store) EnergySummary(sn string, since float64, offset int) ([]map[string]any, error) {
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return nil, err
	}
	source, params, err := s.energyRows(sn, since, 0)
	if err != nil {
		return nil, err
	}
	params["offset"] = offset
	var rows []energySummary
	err = s.query("SELECT min(ts) AS ts," + summaryColumns + ` FROM ` + source + `
 GROUP BY cast((ts+{:offset})/3600 AS INTEGER) ORDER BY ts`).Bind(params).All(&rows)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, r := range rows {
		out = append(out, map[string]any{"ts": r.TS, "input_wh": r.Input, "output_wh": r.Output, "solar_wh": r.Solar, "ac_input_wh": r.AC, "solar_charge_diverted_wh": r.Diverted})
	}
	return out, nil
}

func (s *Store) EnergyDailySummary(sn string, since float64, offset int) ([]map[string]any, error) {
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return nil, err
	}
	source, params, err := s.energyRows(sn, since, 0)
	if err != nil {
		return nil, err
	}
	params["offset"] = offset
	var rows []energySummary
	err = s.query(`SELECT cast((ts+{:offset})/86400 AS INTEGER)*86400-{:offset} AS ts,` + summaryColumns + `,` + rangeColumns + `
 FROM ` + source + ` GROUP BY cast((ts+{:offset})/86400 AS INTEGER) ORDER BY ts`).Bind(params).All(&rows)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, r := range rows {
		row := map[string]any{"date": time.Unix(int64(r.TS)+int64(offset), 0).UTC().Format("2006-01-02"), "peak_solar_w": r.PeakSolar, "peak_output_w": r.PeakOutput, "min_soc": nil, "max_soc": nil}
		if r.MinSOC != nil {
			row["min_soc"] = *r.MinSOC
		}
		if r.MaxSOC != nil {
			row["max_soc"] = *r.MaxSOC
		}
		for key, value := range map[string]float64{"charged_kwh": r.Input, "consumed_kwh": r.Output, "solar_kwh": r.Solar, "grid_kwh": r.AC, "diverted_kwh": r.Diverted} {
			row[key] = math.RoundToEven(value/10) / 100
		}
		out = append(out, row)
	}
	return out, nil
}

type energyHourlyRow struct {
	TS         float64  `db:"ts"`
	Input      float64  `db:"input_wh"`
	Output     float64  `db:"output_wh"`
	Solar      float64  `db:"solar_wh"`
	AC         float64  `db:"ac_input_wh"`
	Diverted   float64  `db:"solar_charge_diverted_wh"`
	AvgSolarW  float64  `db:"solar_w"`
	AvgOutputW float64  `db:"output_w"`
	AvgInputW  float64  `db:"input_w"`
	AvgACW     float64  `db:"ac_input_w"`
	AvgSOC     *float64 `db:"battery_pct"`
	SystemSOC  *float64 `db:"system_soc"`
	Coverage   float64  `db:"solar_coverage_s"`
}

// EnergyHourlyFromRollups reads hourly history directly from the indexed
// numeric energy_minutes table, avoiding raw sample JSON decoding. Returns
// ErrEnergyBuilding when initial rollups are not yet materialized.
func (s *Store) EnergyHourlyFromRollups(sn string, since float64) ([]map[string]any, error) {
	return s.EnergyHistoryFromRollups(sn, since, 3600)
}

// EnergyHistoryBucket is the bucket EnergyHistoryFromRollups uses: whole hours
// when the range reaches archived months, which have no finer detail.
func (s *Store) EnergyHistoryBucket(sn string, since float64, bucket int) (int, error) {
	cutoff, err := s.EnergyCutoff(sn)
	if err == nil && since < cutoff {
		bucket = (bucket + 3599) / 3600 * 3600
	}
	return bucket, err
}

// EnergyHistoryFromRollups preserves EnergyHistory bucket alignment and missing values.
func (s *Store) EnergyHistoryFromRollups(sn string, since float64, bucket int) ([]map[string]any, error) {
	if bucket <= 0 {
		return nil, errors.New("bucket must be positive")
	}
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return nil, err
	}
	bucket, err := s.EnergyHistoryBucket(sn, since, bucket)
	if err != nil {
		return nil, err
	}
	source, params, err := s.energyRows(sn, since, 0)
	if err != nil {
		return nil, err
	}
	params["bucket"] = bucket
	var rows []energyHourlyRow
	query := `SELECT cast(ts/{:bucket} AS INTEGER)*{:bucket} AS ts,` + summaryColumns + `,
	 coalesce(` + average("solar_w") + `,0) AS solar_w,
	 coalesce(` + average("output_w") + `,0) AS output_w,
	 coalesce(` + average("input_w") + `,0) AS input_w,
	 coalesce(` + average("ac_input_w") + `,0) AS ac_input_w,
	 ` + average("soc") + ` AS battery_pct,
	 ` + average("system_soc") + ` AS system_soc,
	 sum(solar_coverage_s) AS solar_coverage_s
 FROM ` + source + ` GROUP BY cast(ts/{:bucket} AS INTEGER) ORDER BY ts`
	if err := s.query(query).Bind(params).All(&rows); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		var soc any
		if r.AvgSOC != nil {
			soc = *r.AvgSOC
		}
		var systemSOC any
		if r.SystemSOC != nil {
			systemSOC = *r.SystemSOC
		}
		out = append(out, map[string]any{
			"ts":                       r.TS,
			"input_wh":                 r.Input,
			"output_wh":                r.Output,
			"solar_wh":                 r.Solar,
			"ac_input_wh":              r.AC,
			"solar_charge_diverted_wh": r.Diverted,
			"input_w":                  r.AvgInputW,
			"output_w":                 r.AvgOutputW,
			"solar_w":                  math.Max(r.AvgSolarW, r.Solar*3600/float64(bucket)),
			"ac_input_w":               r.AvgACW,
			"battery_pct":              soc,
			"system_soc":               systemSOC,
			"solar_coverage_s":         r.Coverage,
		})
	}
	return out, nil
}

// SolarSinceFromRollups sums solar_wh from energy_minutes since a timestamp.
func (s *Store) SolarSinceFromRollups(sn string, since float64) (float64, error) {
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return 0, err
	}
	source, params, err := s.energyRows(sn, since, 0)
	if err != nil {
		return 0, err
	}
	var row struct {
		Solar float64 `db:"solar_wh"`
	}
	err = s.query(`SELECT COALESCE(sum(solar_wh), 0) AS solar_wh FROM ` + source).Bind(params).One(&row)
	return row.Solar, err
}

// PeriodTotals is one device's energy over [From, To).
type PeriodTotals struct {
	From       float64 `json:"from" db:"-"`
	To         float64 `json:"to" db:"-"`
	InputWH    float64 `json:"input_wh" db:"input_wh"`
	OutputWH   float64 `json:"output_wh" db:"output_wh"`
	SolarWH    float64 `json:"solar_wh" db:"solar_wh"`
	ACInputWH  float64 `json:"ac_input_wh" db:"ac_input_wh"`
	TransferWH float64 `json:"transfer_in_wh" db:"transfer_in_wh"`
	DivertedWH float64 `json:"solar_charge_diverted_wh" db:"solar_charge_diverted_wh"`
	PeakSolarW float64 `json:"peak_solar_w" db:"peak_solar_w"`
	PeakOutW   float64 `json:"peak_output_w" db:"peak_output_w"`
	Minutes    float64 `json:"minutes" db:"minutes"`
}

// EnergyPeriod sums sn's energy over [from, to).
func (s *Store) EnergyPeriod(sn string, from, to float64) (PeriodTotals, error) {
	out := PeriodTotals{From: from, To: to}
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return out, err
	}
	source, params, err := s.energyRows(sn, from, to)
	if err != nil {
		return out, err
	}
	err = s.query(`SELECT COALESCE(sum(input_wh),0) AS input_wh, COALESCE(sum(output_wh),0) AS output_wh,
 COALESCE(sum(solar_wh),0) AS solar_wh, COALESCE(sum(ac_input_wh),0) AS ac_input_wh,
 COALESCE(sum(solar_charge_diverted_wh),0) AS solar_charge_diverted_wh, COALESCE(sum(transfer_in_wh),0) AS transfer_in_wh,
 COALESCE(max(peak_solar_w),0) AS peak_solar_w, COALESCE(max(peak_output_w),0) AS peak_output_w, COALESCE(round(sum(minutes)),0) AS minutes
 FROM ` + source).Bind(params).One(&out)
	out.From, out.To = from, to
	return out, err
}

// HighOutputEnergy is the energy sn delivered over [from, to) during minutes
// whose output was at least minW: the sustained draw of a large load such as
// a car charger. Archived hours use the minW they were archived with.
func (s *Store) HighOutputEnergy(sn string, from, to, minW float64) (wh float64, minutes int, err error) {
	if err = s.EnsureEnergyRollups(sn); err != nil {
		return 0, 0, err
	}
	var row struct {
		WH      float64 `db:"wh"`
		Minutes int     `db:"minutes"`
	}
	cutoff, err := s.EnergyCutoff(sn)
	if err != nil {
		return 0, 0, err
	}
	err = s.query(`SELECT COALESCE(sum(wh),0) AS wh, CAST(round(COALESCE(sum(minutes),0)) AS INTEGER) AS minutes FROM (
 SELECT output_wh AS wh, 1 AS minutes FROM energy_minutes WHERE device_sn={:sn} AND ts>={:live} AND ts<{:to} AND has_output_w AND output_w>={:min}
 UNION ALL SELECT high_output_wh*` + hourShare + `, high_output_minutes*` + hourShare + `
 FROM energy_hours WHERE device_sn={:sn} AND ts>{:from}-3600 AND ts<{:archived})`).
		Bind(dbx.Params{"sn": sn, "from": from, "to": to, "min": minW, "live": math.Max(from, cutoff), "archived": math.Min(cutoff, to)}).One(&row)
	return row.WH, row.Minutes, err
}

// EnergyWindowTotals aggregates exact minute cutoffs without reading raw JSON.
func (s *Store) EnergyWindowTotals(sn string, now float64, offset int, minSince float64) (map[string]any, error) {
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for label, since := range map[string]float64{"lifetime": 0, "today": math.Floor((now+float64(offset))/86400)*86400 - float64(offset), "last_7d": now - 7*86400, "last_30d": now - 30*86400} {
		source, params, err := s.energyRows(sn, math.Max(since, minSince), 0)
		if err != nil {
			return nil, err
		}
		var r energySummary
		if err := s.query("SELECT " + summaryColumns + " FROM " + source).Bind(params).One(&r); err != nil {
			return nil, err
		}
		row := map[string]any{"input_wh": r.Input, "output_wh": r.Output, "solar_wh": r.Solar, "ac_input_wh": r.AC, "solar_charge_diverted_wh": r.Diverted}
		if label != "lifetime" {
			row["since_ts"] = since
		}
		out[label] = row
	}
	return out, nil
}

// EnergyLiveMinutes preserves missing power readings for the live status chart.
func (s *Store) EnergyLiveMinutes(sn string, since float64) ([]map[string]any, error) {
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return nil, err
	}
	var rows []struct {
		TS     float64  `db:"ts"`
		Input  *float64 `db:"input"`
		Output *float64 `db:"output"`
		SOC    *float64 `db:"soc"`
	}
	err := s.query(`SELECT ts,CASE WHEN has_input_w THEN input_w END AS input,CASE WHEN has_output_w THEN output_w END AS output,CASE WHEN has_soc THEN soc END AS soc FROM energy_minutes WHERE device_sn={:sn} AND ts>={:since} ORDER BY ts`).Bind(dbx.Params{"sn": sn, "since": since}).All(&rows)
	out := []map[string]any{}
	value := func(v *float64) any {
		if v == nil {
			return nil
		}
		return *v
	}
	for _, r := range rows {
		out = append(out, map[string]any{"ts": r.TS, "last_input_w": value(r.Input), "last_output_w": value(r.Output), "last_battery_pct": value(r.SOC)})
	}
	return out, err
}

// LastMainSOCAtLeast finds minute-level full-charge evidence without transferring
// a year of numeric minutes to the controller. Archived evidence is exact to the hour.
func (s *Store) LastMainSOCAtLeast(sn string, since, target float64) (*float64, error) {
	if err := s.EnsureEnergyRollups(sn); err != nil {
		return nil, err
	}
	source, params, err := s.energyRows(sn, since, 0)
	if err != nil {
		return nil, err
	}
	params["target"] = target
	var row struct {
		TS *float64 `db:"ts"`
	}
	err = s.query(`SELECT max(ts) AS ts FROM ` + source + ` WHERE max_soc>={:target}`).Bind(params).One(&row)
	return row.TS, err
}
