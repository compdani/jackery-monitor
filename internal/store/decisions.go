package store

import (
	"encoding/json"
	"math"

	"github.com/pocketbase/dbx"
)

// DecisionFilter selects automation_decisions rows. Controllers can log one
// row every 30 seconds, so callers filter here instead of decoding the table.
type DecisionFilter struct {
	DeviceSN string // "" for every device
	// Controller also matches rows imported from LegacyTable.
	Controller, LegacyTable string
	// Rules keeps only rows written by automation rules.
	Rules        bool
	Since, Until float64 // [Since, Until); Until 0 is open-ended
	Limit        int     // 0 for no limit
}

// Decisions returns matching decisions, newest first.
func (s *Store) Decisions(f DecisionFilter) ([]map[string]any, error) {
	sql := `SELECT payload FROM automation_decisions WHERE ts>={:since}`
	params := dbx.Params{"since": f.Since}
	if f.DeviceSN != "" {
		sql += ` AND device_sn={:sn}`
		params["sn"] = f.DeviceSN
	}
	if f.Until > 0 {
		sql += ` AND ts<{:until}`
		params["until"] = f.Until
	}
	if f.Controller != "" {
		sql += ` AND (json_extract(payload,'$.controller')={:controller} OR json_extract(payload,'$._legacy_table')={:legacy})`
		params["controller"], params["legacy"] = f.Controller, f.LegacyTable
	}
	if f.Rules {
		sql += ` AND json_extract(payload,'$.rule_id') IS NOT NULL`
	}
	sql += ` ORDER BY ts DESC,id DESC`
	if f.Limit > 0 {
		sql += ` LIMIT {:limit}`
		params["limit"] = f.Limit
	}
	return s.payloads(sql, params)
}

func (s *Store) payloads(sql string, params dbx.Params) ([]map[string]any, error) {
	var rows []string
	if err := s.query(sql).Bind(params).Column(&rows); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, raw := range rows {
		var p map[string]any
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// AutomationCount is how often one automation acted in a period.
type AutomationCount struct {
	Name  string  `db:"name"`
	Count int     `db:"n"`
	Last  float64 `db:"last"`
}

// AutomationCounts counts what automations did over [from, to), most active
// first, and how many sequence steps failed. A rule counts once per firing and
// the Tesla controller once per sequence. Solar and smart charge log every
// evaluation and repeat commands while a condition holds, so they count only
// when a successful command changed the plug.
func (s *Store) AutomationCounts(from, to float64) ([]AutomationCount, int, error) {
	params := dbx.Params{"from": from, "to": to, "before": math.Max(0, from-86400)}
	counts := []AutomationCount{}
	// The extra day before the period supplies the plug's earlier state.
	err := s.query(`WITH d AS (
 SELECT id,ts,device_sn,
  coalesce(json_extract(payload,'$.controller'),
   CASE json_extract(payload,'$._legacy_table') WHEN 'solar_charge_decisions' THEN 'solar_charge' WHEN 'smart_charge_decisions' THEN 'smart_charge' END,'') AS controller,
  coalesce(json_extract(payload,'$.rule_name'),'') AS rule_name,
  coalesce(json_extract(payload,'$.trigger'),'') AS source,
  json_extract(payload,'$.step') AS step,
  json_extract(payload,'$.action') AS action,
  coalesce(json_extract(payload,'$.executed'),0) AS executed
 FROM automation_decisions WHERE ts>={:before} AND ts<{:to}
), plug AS (
 SELECT ts,controller,action,lag(action) OVER (PARTITION BY controller,device_sn ORDER BY ts,id) AS previous
 FROM d WHERE controller IN ('solar_charge','smart_charge') AND executed AND action IN ('on','off')
), fired AS (
 SELECT ts,CASE controller WHEN 'solar_charge' THEN 'Solar charge' ELSE 'Smart charge' END AS name FROM plug WHERE action IS NOT previous
 UNION ALL
 SELECT ts,CASE WHEN rule_name!='' THEN rule_name ELSE controller END FROM d
 WHERE controller NOT IN ('solar_charge','smart_charge') AND (source!='rule_step' OR (controller='tesla_topology' AND step=1))
)
SELECT name,count(*) AS n,max(ts) AS last FROM fired WHERE ts>={:from} AND name!='' GROUP BY name ORDER BY n DESC,name`).Bind(params).All(&counts)
	if err != nil {
		return nil, 0, err
	}
	var failed int
	err = s.query(`SELECT count(*) FROM automation_decisions WHERE ts>={:from} AND ts<{:to}
 AND json_extract(payload,'$.trigger')='rule_step' AND json_extract(payload,'$.executed')=0`).Bind(dbx.Params{"from": from, "to": to}).Row(&failed)
	return counts, failed, err
}

// ForecastBefore returns the last forecast made at or before ts, limited to
// targets from ts on, oldest target first. made is 0 when there is none.
func (s *Store) ForecastBefore(sn string, ts float64) (made float64, rows []map[string]any, err error) {
	if err = s.query(`SELECT coalesce(max(ts),0) FROM predictions WHERE device_sn={:sn} AND ts<={:ts}`).
		Bind(dbx.Params{"sn": sn, "ts": ts}).Row(&made); err != nil {
		return 0, nil, err
	}
	rows, err = s.payloads(`SELECT payload FROM predictions WHERE device_sn={:sn} AND ts={:made}
 AND json_extract(payload,'$.target')>={:ts} ORDER BY json_extract(payload,'$.target')`, dbx.Params{"sn": sn, "made": made, "ts": ts})
	return made, rows, err
}
