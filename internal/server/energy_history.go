package server

import (
	"errors"
	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/store"
	"math"
	"net/http"
	"strconv"
	"time"
)

func (s *Server) energySerial(r *http.Request, b map[string]any) string {
	sn := r.URL.Query().Get("device_sn")
	if sn == "" {
		sn = str(b, "device_sn")
	}
	if sn == "" {
		sn = s.selectedSerial(r)
	}
	return sn
}

// energyLocation is the timezone for days and months, or UTC when none is set.
// EnergyLocation is the configured energy timezone, for commands.
func (s *Server) EnergyLocation() *time.Location { return s.energyLocation() }

func (s *Server) energyLocation() *time.Location {
	loc, _ := s.energyZone()
	return loc
}

// energyZone also reports whether a timezone is configured.
func (s *Server) energyZone() (*time.Location, bool) {
	loc, _, _ := s.savedLocation()
	zone := str(loc, "timezone")
	if zone == "" {
		if v, ok := loc["utc_offset_seconds"].(float64); ok {
			return time.FixedZone("configured", int(v)), true
		}
		if creds, err := s.siseliCreds(); err == nil && creds != nil {
			zone = creds.TimeZone
		}
	}
	if tz, err := time.LoadLocation(zone); err == nil && zone != "" {
		return tz, true
	}
	return time.UTC, false
}
func (s *Server) energyOffset() int {
	_, offset := time.Now().In(s.energyLocation()).Zone()
	return offset
}

func (s *Server) energyReadNow(w http.ResponseWriter, r *http.Request) bool {
	sn := s.energySerial(r, nil)
	path := r.URL.Path
	offset := s.energyOffset()
	now := float64(time.Now().Unix())
	if sn == "" {
		out := map[string]any{"device_sn": nil}
		switch path {
		case "/api/energy/totals":
			for k, v := range store.EnergyTotals(nil, now, offset) {
				out[k] = v
			}
		case "/api/energy/daily":
			out["daily"] = []any{}
			out["days"] = 0
			out["tz_offset_s"] = 0
		default:
			out["history"] = []any{}
		}
		jsonOut(w, 200, out)
		return true
	}
	// Bound history/daily reads before decoding samples; totals alone need lifetime data.
	since := 0.0
	if path == "/api/energy/history" {
		hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
		if hours == 0 {
			hours = 24
		}
		since = now - float64(max(1, min(8760, hours)))*3600
	} else if path == "/api/energy/daily" {
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		if days == 0 {
			days = 90
		}
		since = now - float64(max(1, min(365, days)))*86400
	}
	if path == "/api/energy/totals" {
		st := s.Store.WithContext(r.Context())
		out, err := s.energyTotalsWithStore(st, sn, now, offset)
		if err == nil {
			// Calendar months are opt-in (?months=N): the tab polls totals.
			months := 0
			if v, e := strconv.Atoi(r.URL.Query().Get("months")); e == nil {
				months = max(0, min(36, v))
			}
			if months > 0 {
				var list []map[string]any
				if list, err = s.energyMonths(st, sn, months, time.Unix(int64(now), 0)); err == nil {
					out["months"] = list
				}
			}
		}
		if errors.Is(err, store.ErrEnergyBuilding) {
			jsonOut(w, 202, map[string]any{"building": true, "device_sn": sn})
		} else if err != nil {
			storageError(w, err)
		} else {
			jsonOut(w, 200, out)
		}
		return true
	}
	if path == "/api/energy/daily" {
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		if days == 0 {
			days = 90
		}
		days = max(1, min(365, days))
		daily, err := s.Store.WithContext(r.Context()).EnergyDailyAtLocation(sn, since, s.energyLocation())
		if errors.Is(err, store.ErrEnergyBuilding) {
			jsonOut(w, 202, map[string]any{"building": true, "device_sn": sn})
		} else if err != nil {
			storageError(w, err)
		} else {
			jsonOut(w, 200, map[string]any{"device_sn": sn, "days": days, "tz_offset_s": offset, "daily": daily})
		}
		return true
	}

	hours, _ := strconv.Atoi(r.URL.Query().Get("hours"))
	if hours == 0 {
		hours = 24
	}
	hours = max(1, min(8760, hours))
	bucket, _ := strconv.Atoi(r.URL.Query().Get("bucket_s"))
	if bucket != 900 && bucket != 1800 && bucket != 3600 {
		bucket = 900
	}
	bucket = max(bucket, hours*3600/1500)
	bucket, err := s.Store.EnergyHistoryBucket(sn, since, bucket)
	if err != nil {
		storageError(w, err)
		return true
	}
	history, err := s.Store.WithContext(r.Context()).EnergyHistoryFromRollups(sn, since, bucket)
	if errors.Is(err, store.ErrEnergyBuilding) {
		jsonOut(w, 202, map[string]any{"building": true, "device_sn": sn})
		return true
	} else if err != nil {
		storageError(w, err)
		return true
	}
	device, _ := s.Store.Get("devices", sn)
	d, _ := device["device"].(map[string]any)
	model, _ := d["model_code"].(float64)
	if err := s.Store.WithContext(r.Context()).DecorateHistorySOC(sn, history, forecast.BatteryCapacity(int(model)), forecast.ExpansionCapacity(int(model))); err != nil {
		storageError(w, err)
		return true
	}
	jsonOut(w, 200, map[string]any{"device_sn": sn, "hours": hours, "bucket_s": bucket, "history": history})
	return true
}

// energyBuckets is bucketed history that still answers, from raw samples, while
// rollups are being prepared. Use it where a "building" reply is not possible.
func (s *Server) energyBuckets(sn string, since float64, bucket int, now float64) ([]map[string]any, error) {
	rows, err := s.Store.EnergyHistoryFromRollups(sn, since, bucket)
	if !errors.Is(err, store.ErrEnergyBuilding) {
		return rows, err
	}
	minutes, err := s.Store.EnergyMinutesFallback(sn, since, now)
	if err != nil {
		return nil, err
	}
	return store.EnergyHistory(minutes, since, bucket), nil
}
func (s *Server) energyMutation(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	if r.URL.Path == "/api/energy/correct_output" {
		if r.Method != "POST" {
			fail(w, 405, "method not allowed")
			return true
		}
		sn := s.energySerial(r, b)
		start, ok := b["start_ts"].(float64)
		end, ok2 := b["end_ts"].(float64)
		power, ok3 := b["output_w"].(float64)
		if !ok || !ok2 || !ok3 {
			fail(w, 400, "start_ts, end_ts and output_w are required numbers")
			return true
		}
		out, err := s.Store.CorrectOutput(sn, start, end, power)
		if err != nil {
			fail(w, 400, err.Error())
		} else {
			out["ok"] = true
			out["device_sn"] = sn
			out["live_points_patched"] = 0
			s.energyReads.invalidate()
			s.liveHistories.invalidate()
			s.invalidateForecastCache()
			jsonOut(w, 200, out)
		}
		return true
	}
	if r.URL.Path != "/api/devices/capacity" {
		return false
	}
	if r.Method == "GET" {
		rows, err := s.Store.List("devices", "", 0, 0)
		if err != nil {
			storageError(w, err)
			return true
		}
		devices := []any{}
		for _, row := range rows {
			d, _ := row["device"].(map[string]any)
			sn := str(d, "device_sn")
			model, _ := d["model_code"].(float64)
			main, pack := forecast.BatteryCapacity(int(model)), forecast.ExpansionCapacity(int(model))
			var auto any
			count, err := s.Store.LatestPackCount(sn)
			if err != nil {
				storageError(w, err)
				return true
			}
			effective := main
			if count > 0 {
				effective += float64(count) * pack
				auto = effective
			}
			override := row["capacity_wh_override"]
			if override == nil {
				override = d["capacity_wh_override"]
			}
			if n, ok := override.(float64); ok {
				effective = n
			}
			devices = append(devices, map[string]any{"device_sn": sn, "name": d["name"], "model_code": d["model_code"], "default_capacity_wh": main, "capacity_wh_override": override, "auto_capacity_wh": auto, "pack_count": count, "effective_capacity_wh": effective})
		}
		jsonOut(w, 200, map[string]any{"devices": devices})
		return true
	}
	if r.Method != "POST" {
		fail(w, 405, "method not allowed")
		return true
	}
	v := b["capacity_wh"]
	if v == "" || v == float64(0) {
		v = nil
	}
	if v != nil {
		n, ok := v.(float64)
		if !ok || math.IsNaN(n) {
			fail(w, 400, "invalid capacity")
			return true
		}
	}
	if err := s.Store.SetCapacity(str(b, "device_sn"), v); err != nil {
		fail(w, 400, err.Error())
	} else {
		s.invalidateForecastCache()
		jsonOut(w, 200, map[string]any{"ok": true, "device_sn": str(b, "device_sn"), "capacity_wh_override": v})
	}
	return true
}
