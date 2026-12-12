package store

import (
	"encoding/json"
	"math"

	num "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
)

// LatestPackSnapshot merges legacy per-pack rows at the newest timestamp.
func (s *Store) LatestPackSnapshot(sn string) (map[string]any, error) {
	var rows []struct {
		TS      float64 `db:"ts"`
		Payload string  `db:"payload"`
	}
	err := s.query(`SELECT ts,payload FROM battery_packs WHERE device_sn={:sn}
 AND ts=(SELECT max(ts) FROM battery_packs WHERE device_sn={:sn}) ORDER BY id`).Bind(dbx.Params{"sn": sn}).All(&rows)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	packs := []any{}
	for _, row := range rows {
		var p map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &p); err != nil {
			return nil, err
		}
		if items, ok := p["packs"].([]any); ok {
			packs = append(packs, items...)
		}
	}
	return map[string]any{"ts": rows[0].TS, "packs": packs}, nil
}

// Recompute from source rows, rather than adding deltas: live arrays, legacy
// per-pack rows and repeat imports all have the same idempotent semantics.
func (s *Store) rebuildPackMinutes(sn string, since, until float64) error {
	_, err := s.query(`INSERT INTO pack_minutes(id,device_sn,minute,ts,soc_sum,pack_count)
 SELECT substr(lower(hex(randomblob(8))),1,15),{:sn},latest.minute,latest.ts,
 coalesce(sum(CASE WHEN json_extract(p.value,'$.rb') IS NOT NULL THEN json_extract(p.value,'$.rb') END),0),
 count(CASE WHEN json_extract(p.value,'$.rb') IS NOT NULL THEN 1 END)
 FROM (SELECT cast(ts/60 AS INTEGER)*60 AS minute,max(ts) AS ts FROM battery_packs
 WHERE device_sn={:sn} AND ts>={:since} AND ts<{:until} GROUP BY cast(ts/60 AS INTEGER)) latest
 JOIN battery_packs b ON b.device_sn={:sn} AND b.ts=latest.ts
 LEFT JOIN json_each(b.payload,'$.packs') p
 GROUP BY latest.minute
 ON CONFLICT(device_sn,minute) DO UPDATE SET ts=excluded.ts,soc_sum=excluded.soc_sum,pack_count=excluded.pack_count`).Bind(dbx.Params{"sn": sn, "since": since, "until": until}).Execute()
	return err
}

// EnsurePackMinutes advances at most six UTC hours in one transaction. The
// persisted cursor is independent of live writes, which recompute their minute
// in the same transaction as the raw snapshot. Reads use raw packs until ready.
func (s *Store) EnsurePackMinutes(sn string) error {
	// Checked on every worker pass: never take the single writer once ready.
	if ready, err := s.packMinutesReady(sn); ready || err != nil {
		return err
	}
	building := false
	err := s.App.RunInTransaction(func(app core.App) error {
		tx := &Store{App: app, ctx: s.ctx}
		key := "pack_ready:" + sn
		state, err := tx.Get("settings", key)
		if err != nil && !missing(err) {
			return err
		}
		if state != nil && state["ready"] == true {
			return nil
		}
		if state == nil {
			var bounds struct {
				First *float64 `db:"first"`
				Last  *float64 `db:"last"`
			}
			if err := tx.query(`SELECT min(ts) AS first,max(ts) AS last FROM battery_packs WHERE device_sn={:sn}`).Bind(dbx.Params{"sn": sn}).One(&bounds); err != nil {
				return err
			}
			first, last := 0.0, 0.0
			if bounds.First != nil {
				first = math.Floor(*bounds.First/60) * 60
				last = math.Floor(*bounds.Last/60)*60 + 60
			}
			state = map[string]any{"cursor": first, "until": last}
		}
		since := num.FloatFrom(state, "cursor")
		until := math.Min(since+21600, num.FloatFrom(state, "until"))
		if until > since {
			if err := tx.rebuildPackMinutes(sn, since, until); err != nil {
				return err
			}
		}
		state["cursor"] = until
		state["ready"] = until >= num.FloatFrom(state, "until")
		building = state["ready"] != true
		return tx.Put("settings", key, sn, state)
	})
	if err != nil {
		return err
	}
	if building {
		return ErrEnergyBuilding
	}
	return nil
}

func (s *Store) packMinutesReady(sn string) (bool, error) {
	state, err := s.Get("settings", "pack_ready:"+sn)
	if missing(err) {
		return false, nil
	}
	return err == nil && state["ready"] == true, err
}

type packSOCSnapshot struct {
	TS    float64 `db:"ts"`
	Sum   float64 `db:"soc_sum"`
	Count float64 `db:"pack_count"`
}

func (s *Store) packSOCSnapshots(sn string, since, until float64) ([]packSOCSnapshot, error) {
	ready, err := s.packMinutesReady(sn)
	if err != nil {
		return nil, err
	}
	if ready {
		var rows []packSOCSnapshot
		err := s.query(`SELECT ts,soc_sum,pack_count FROM pack_minutes WHERE device_sn={:sn} AND ts>={:since} AND ts<{:until} ORDER BY ts`).Bind(dbx.Params{"sn": sn, "since": since, "until": until}).All(&rows)
		return rows, err
	}
	packs, err := s.ListRange("battery_packs", sn, since, until, 0)
	if err != nil {
		return nil, err
	}
	rows := []packSOCSnapshot{}
	for _, row := range packs {
		ts := num.FloatFrom(row, "ts")
		if len(rows) == 0 || rows[len(rows)-1].TS != ts {
			rows = append(rows, packSOCSnapshot{TS: ts})
		}
		snapshot := &rows[len(rows)-1]
		if items, ok := row["packs"].([]any); ok {
			for _, raw := range items {
				if p, ok := raw.(map[string]any); ok && p["rb"] != nil {
					snapshot.Sum += num.FloatFrom(p, "rb")
					snapshot.Count++
				}
			}
		}
	}
	return rows, nil
}

// PackSerials includes disconnected and imported devices without metadata. It
// scans the whole index, so call it once at startup rather than per refresh.
func (s *Store) PackSerials() ([]string, error) {
	var rows []struct {
		SN string `db:"device_sn"`
	}
	err := s.query(`SELECT DISTINCT device_sn FROM battery_packs WHERE device_sn!=''`).All(&rows)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.SN)
	}
	return out, err
}
