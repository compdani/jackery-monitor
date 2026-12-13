package store

import (
	"errors"
	"math"

	num "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/dbx"
)

// ErrEnergyArchived rejects changes to readings from archived months: their
// permanent summaries are never recalculated.
var ErrEnergyArchived = errors.New("that date is in an archived month and can't be changed")

func energyCutoffKey(sn string) string { return "energy_archived_until:" + sn }

// EnergyCutoff is where sn's archive ends: hourly summaries before it, minute
// detail from it on. 0 means nothing is archived.
func (s *Store) EnergyCutoff(sn string) (float64, error) {
	row, err := s.Get("settings", energyCutoffKey(sn))
	if missing(err) {
		return 0, nil
	}
	return num.FloatFrom(row, "until"), err
}

const (
	energyMinuteRows = `SELECT ts,input_wh,output_wh,solar_wh,ac_input_wh,solar_charge_diverted_wh,transfer_in_wh,solar_coverage_s,
 1 AS minutes,solar_w AS peak_solar_w,output_w AS peak_output_w,
 CASE WHEN has_soc THEN soc END AS min_soc,CASE WHEN has_soc THEN soc END AS max_soc,
 CASE WHEN has_input_w THEN input_w END AS input_w,has_input_w AS input_w_n,
 CASE WHEN has_output_w THEN output_w END AS output_w,has_output_w AS output_w_n,
 CASE WHEN has_solar_w THEN solar_w END AS solar_w,has_solar_w AS solar_w_n,
 CASE WHEN has_ac_input_w THEN ac_input_w END AS ac_input_w,has_ac_input_w AS ac_input_w_n,
 CASE WHEN has_soc THEN soc END AS soc,has_soc AS soc_n,
 CASE WHEN has_system_soc THEN system_soc END AS system_soc,has_system_soc AS system_soc_n
 FROM energy_minutes WHERE device_sn={:sn} AND ts>={:live} AND ts<{:to}`
	// share is the part of the hour inside [from, to), for ranges that start
	// or end mid-hour.
	energyHourRows = `SELECT ts,input_wh*share,output_wh*share,solar_wh*share,ac_input_wh*share,solar_charge_diverted_wh*share,transfer_in_wh*share,solar_coverage_s*share,
 minutes*share,peak_solar_w,peak_output_w,
 CASE WHEN soc_n THEN min_soc END,CASE WHEN soc_n THEN max_soc END,
 CASE WHEN input_w_n THEN input_w END,input_w_n,CASE WHEN output_w_n THEN output_w END,output_w_n,
 CASE WHEN solar_w_n THEN solar_w END,solar_w_n,CASE WHEN ac_input_w_n THEN ac_input_w END,ac_input_w_n,
 CASE WHEN soc_n THEN soc END,soc_n,CASE WHEN system_soc_n THEN system_soc END,system_soc_n
 FROM (SELECT *,` + hourShare + ` AS share FROM energy_hours WHERE device_sn={:sn} AND ts>{:from}-3600 AND ts<{:archived})`
	hourShare = `(min(ts+3600,{:to})-max(ts,{:from}))/3600.0`
)

// energyRows is a FROM clause covering [from, to) once, whichever side of the
// archive cutoff it falls on. Rows are minutes, or whole hours when archived:
// weight averages by their *_n column and never count rows. to=0 is open-ended.
func (s *Store) energyRows(sn string, from, to float64) (string, dbx.Params, error) {
	cutoff, err := s.EnergyCutoff(sn)
	if err != nil {
		return "", nil, err
	}
	if to <= 0 {
		to = 1e12
	}
	params := dbx.Params{"sn": sn, "from": from, "to": to, "live": math.Max(from, cutoff)}
	if cutoff <= from {
		return "(" + energyMinuteRows + ")", params, nil
	}
	params["archived"] = math.Min(cutoff, to)
	return "(" + energyMinuteRows + " UNION ALL " + energyHourRows + ")", params, nil
}

// average is the minute-weighted mean of an energyRows column, NULL without readings.
func average(column string) string {
	// 1.0 avoids integer division: SQLite stores whole watts as integers.
	return "1.0*sum(" + column + "*" + column + "_n)/nullif(sum(" + column + "_n),0)"
}
