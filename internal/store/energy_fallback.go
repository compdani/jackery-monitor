package store

import (
	"context"
	"math"

	"github.com/pocketbase/dbx"
)

// rawFallbackSlot lets one raw fallback decode at a time, process-wide.
var rawFallbackSlot = make(chan struct{}, 1)

// EnergyMinutesFallback is EnergyMinutes(sn, since) for callers whose
// rollups are still being prepared. It decodes raw readings one UTC day at a
// time, the way rollups are built, and one caller at a time: days of a
// 5-second device decoded at once can exhaust a small host's memory, while a
// day's minute rows are small. now only sets where the daily chunks end.
func (s *Store) EnergyMinutesFallback(sn string, since, now float64) ([]map[string]any, error) {
	ctx := s.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case rawFallbackSlot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-rawFallbackSlot }()
	out := []map[string]any{}
	for from := since; ; {
		until := math.Floor(from/86400)*86400 + 86400
		if until > now {
			until = 0 // the last chunk is open-ended, like EnergyMinutes
		}
		minutes, err := s.energyMinutesRange(sn, from, until)
		if err != nil {
			return nil, err
		}
		out = append(out, minutes...)
		if until == 0 {
			return out, nil
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		from = until
	}
}

// LastRawSOCAtLeast is LastMainSOCAtLeast read straight from samples, for
// use while rollups are being prepared. SQLite filters the rows, so nothing
// is decoded in Go whatever the range.
func (s *Store) LastRawSOCAtLeast(sn string, since, target float64) (*float64, error) {
	var last *float64
	err := s.query(`SELECT max(ts) FROM samples WHERE device_sn={:sn} AND ts>={:since}
 AND coalesce(json_extract(payload,'$.battery_percent'),json_extract(payload,'$.last_battery_pct'))>={:target}`).
		Bind(dbx.Params{"sn": sn, "since": since, "target": target}).Row(&last)
	return last, err
}
