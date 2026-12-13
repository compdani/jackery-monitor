package migrations

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/core"
	m "github.com/pocketbase/pocketbase/migrations"
)

// A Siseli inverter's half-hours with portal production dropped the PV of
// its linked EcoFlow. Rebuild Siseli minutes in the background so the
// EcoFlow's share is added back, and restore the ready marker the first
// version of this fix deleted. Archived months keep their summaries.
func init() {
	m.Register(func(app core.App) error {
		for _, name := range []string{"settings", "samples", "energy_minutes"} {
			if _, err := app.FindCollectionByNameOrId(name); err != nil {
				return nil
			}
		}
		return ScheduleEnergyRefresh(app, "siseli:", float64(time.Now().Unix()))
	}, nil)
}

// energyRollupVersion is store.EnergyRollupVersion when this was written.
const energyRollupVersion = 4

// ScheduleEnergyRefresh marks every device whose serial starts with prefix
// for a background rebuild of its minutes (Store.RefreshEnergyRollups), from
// its first reading to now. A device left mid-rebuild with no ready marker,
// or one not ready, is marked ready first: its older minutes are still in
// place, so reads use them rather than decoding raw readings, and the
// refresh rebuilds every day anyway.
func ScheduleEnergyRefresh(app core.App, prefix string, now float64) error {
	var serials []string
	err := app.DB().NewQuery(`SELECT device_sn FROM energy_minutes WHERE device_sn LIKE {:p} GROUP BY device_sn
 UNION SELECT device_sn FROM settings WHERE key LIKE {:k}`).Bind(dbx.Params{"p": prefix + "%", "k": "energy_ready:" + prefix + "%"}).Column(&serials)
	if err != nil {
		return err
	}
	until := math.Ceil(now/86400) * 86400
	for _, sn := range serials {
		var first sql.NullFloat64
		if err := app.DB().NewQuery(`SELECT min(first) FROM (SELECT min(ts) AS first FROM samples WHERE device_sn={:sn}
 UNION ALL SELECT min(ts) AS first FROM energy_minutes WHERE device_sn={:sn})`).Bind(dbx.Params{"sn": sn}).Row(&first); err != nil {
			return err
		}
		if !first.Valid {
			continue
		}
		ready, err := settingPayload(app, "energy_ready:"+sn)
		if err != nil {
			return err
		}
		version, _ := ready["version"].(float64)
		if ready == nil || version == energyRollupVersion && ready["ready"] != true {
			if err := putSetting(app, "energy_ready:"+sn, sn, now, map[string]any{"version": energyRollupVersion, "cursor": until, "until": until, "ready": true, "ts": now}); err != nil {
				return err
			}
		}
		if err := putSetting(app, "energy_refresh:"+sn, sn, now, map[string]any{"cursor": math.Floor(first.Float64/86400) * 86400, "until": until}); err != nil {
			return err
		}
	}
	return nil
}

func settingPayload(app core.App, key string) (map[string]any, error) {
	r, err := app.FindFirstRecordByData("settings", "key", key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var p map[string]any
	return p, json.Unmarshal([]byte(r.GetString("payload")), &p)
}

func putSetting(app core.App, key, sn string, ts float64, p map[string]any) error {
	r, err := app.FindFirstRecordByData("settings", "key", key)
	if errors.Is(err, sql.ErrNoRows) {
		c, err := app.FindCollectionByNameOrId("settings")
		if err != nil {
			return err
		}
		r = core.NewRecord(c)
	} else if err != nil {
		return err
	}
	r.Set("key", key)
	r.Set("device_sn", sn)
	r.Set("ts", ts)
	r.Set("payload", p)
	return app.Save(r)
}
