package forecast

// HourRow is one simulated forecast hour as Build emits it under
// result["forecast"]: the hourly inputs plus SimulateSOC's prediction.
//
// Wire contract: mirrored by ForecastHour in ui/src/lib/types.ts and
// pinned by internal/server/testdata/wire_contract.json.
type HourRow struct {
	TS                int64   `json:"ts"`
	DurationH         float64 `json:"duration_h"`
	SolarW            float64 `json:"solar_w"`
	GHIWm2            float64 `json:"ghi_w_m2"`
	SolarWRaw         float64 `json:"solar_w_raw"`
	SolarShadeFactor  float64 `json:"solar_shade_factor"`
	SolarWUncapped    float64 `json:"solar_w_uncapped"`
	SolarCapped       bool    `json:"solar_capped"`
	SolarSource       string  `json:"solar_source"`
	LoadW             float64 `json:"load_w"`
	CloudCoverPct     float64 `json:"cloud_cover_pct"`
	PredictedSOC      float64 `json:"predicted_soc"`
	ExtraLoadWApplied float64 `json:"extra_load_w_applied"`
}

// hourRowKeys is HourRow's key set; a row with any other key is not one.
var hourRowKeys = map[string]bool{"ts": true, "duration_h": true, "solar_w": true, "ghi_w_m2": true, "solar_w_raw": true, "solar_shade_factor": true, "solar_w_uncapped": true, "solar_capped": true, "solar_source": true, "load_w": true, "cloud_cover_pct": true, "predicted_soc": true, "extra_load_w_applied": true}

// HourRows converts Build's hour rows to HourRow. ok is false (and the rows
// should be used as-is) unless every row has exactly HourRow's keys with
// the expected value types, so the typed form always encodes identically.
func HourRows(rows []Row) (out []HourRow, ok bool) {
	out = make([]HourRow, 0, len(rows))
	for _, r := range rows {
		if len(r) != len(hourRowKeys) {
			return nil, false
		}
		for k := range r {
			if !hourRowKeys[k] {
				return nil, false
			}
		}
		var h HourRow
		var good bool
		if h.TS, good = r["ts"].(int64); !good {
			return nil, false
		}
		floats := []struct {
			key string
			dst *float64
		}{{"duration_h", &h.DurationH}, {"solar_w", &h.SolarW}, {"ghi_w_m2", &h.GHIWm2}, {"solar_w_raw", &h.SolarWRaw}, {"solar_shade_factor", &h.SolarShadeFactor}, {"solar_w_uncapped", &h.SolarWUncapped}, {"load_w", &h.LoadW}, {"cloud_cover_pct", &h.CloudCoverPct}, {"predicted_soc", &h.PredictedSOC}, {"extra_load_w_applied", &h.ExtraLoadWApplied}}
		for _, f := range floats {
			if *f.dst, good = r[f.key].(float64); !good {
				return nil, false
			}
		}
		if h.SolarCapped, good = r["solar_capped"].(bool); !good {
			return nil, false
		}
		if h.SolarSource, good = r["solar_source"].(string); !good {
			return nil, false
		}
		out = append(out, h)
	}
	return out, true
}
