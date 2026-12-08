package server

import (
	"fmt"
	"maps"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/num"
)

func (s *Server) requestSerial(r *http.Request, b map[string]any) string {
	if sn := str(b, "device_sn"); sn != "" {
		return sn
	}
	if sn := r.URL.Query().Get("device_sn"); sn != "" {
		return sn
	}
	return s.live.activeSerial()
}

// forecastRoutes serves the Forecast tab, Device tab parameter and diagnostic
// endpoints with server.py's paths, status codes and wrappers.
func (s *Server) forecastRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	p, m := r.URL.Path, r.Method
	switch {
	case p == "/api/forecast" && m == "GET":
		s.forecastGet(w, r)
	case p == "/api/location" && m == "GET":
		s.locationGet(w, r)
	case p == "/api/location" && m == "POST":
		s.locationPost(w, r, b)
	case p == "/api/location/geocode" && m == "GET":
		s.locationGeocode(w, r)
	case p == "/api/forecast/solar_array" && m == "GET":
		s.solarArrayGet(w, r)
	case p == "/api/forecast/solar_array" && m == "POST":
		s.solarArrayPost(w, r, b)
	case p == "/api/forecast/solar_array/infer" && m == "POST":
		s.solarArrayInfer(w, r)
	case p == "/api/forecast/solar_key":
		s.solarKeyRoute(w, r, b)
	case p == "/api/forecast/load_schedule" && m == "GET":
		s.loadScheduleGet(w, r)
	case p == "/api/forecast/load_schedule" && m == "POST":
		s.loadSchedulePost(w, r, b)
	case p == "/api/devices/params" && m == "GET":
		s.paramsGet(w, r)
	case strings.HasPrefix(p, "/api/devices/params") && m == "POST":
		s.paramsPost(w, r, b)
	case p == "/api/diagnostics/row_soc" && m == "GET":
		s.rowSOCDiagnostics(w)
	case p == "/api/diagnostics/parasitic_fit_windows" && m == "GET":
		s.parasiticWindows(w, r)
	default:
		return false
	}
	return true
}

// forecastGet serves GET /api/forecast (with an idle-window diagnosis when _diag is set).
func (s *Server) forecastGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()
	sn := q.Get("device_sn")
	var out map[string]any
	if q.Get("_diag") != "" && q.Get("_diag") != "0" && sn != "" {
		out = s.buildForecast(ctx, sn, time.Now().Unix(), true)
		h, _, _, err := s.energyInputs(sn, time.Now().Unix(), 14*24)
		if err != nil {
			out["idle_window_diag"] = map[string]any{"error": err.Error()}
		} else {
			out["idle_window_diag"] = diagnoseIdleWindows(h)
		}
	} else {
		out = s.cachedForecast(ctx, sn, q.Get("preview") == "1")
	}
	jsonOut(w, 200, typedForecast(out))
}

// typedForecast returns the forecast response with its hour rows as
// forecast.HourRow (the canonical wire shape). The cached result is shared,
// so it is copied, never modified; rows that do not fit HourRow pass through.
func typedForecast(out map[string]any) map[string]any {
	rows, isRows := out["forecast"].([]forecast.Row)
	if !isRows {
		return out
	}
	typed, ok := forecast.HourRows(rows)
	if !ok {
		return out
	}
	res := maps.Clone(out)
	res["forecast"] = typed
	return res
}

// locationGet returns the saved location, backfilling its label once.
func (s *Server) locationGet(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	loc, ok, err := s.savedLocation()
	if err != nil {
		storageError(w, err)
		return
	}
	if !ok {
		jsonOut(w, 200, map[string]any{"latitude": nil, "longitude": nil})
		return
	}
	if str(loc, "label") == "" {
		client, _ := s.forecastClients()
		if label := client.ReverseGeocode(ctx, num.FloatFrom(loc, "latitude"), num.FloatFrom(loc, "longitude")); label != "" {
			loc["label"] = string([]rune(label)[:min(200, len([]rune(label)))])
			if err := s.updateLocationMetadata(loc, map[string]any{"label": loc["label"]}); err != nil {
				s.Store.App.Logger().Debug("location label backfill", "error", err)
			}
		}
	}
	jsonOut(w, 200, loc)
}

// locationPost saves the location and drops every forecast cache.
func (s *Server) locationPost(w http.ResponseWriter, r *http.Request, b map[string]any) {
	lat, ok1 := num.Parse(b["latitude"])
	lon, ok2 := num.Parse(b["longitude"])
	if !ok1 || !ok2 || !forecast.ValidLocation(lat, lon) {
		fail(w, 400, "latitude/longitude out of range")
		return
	}
	rec := map[string]any{"latitude": lat, "longitude": lon, "updated_at": float64(time.Now().UnixNano()) / 1e9}
	if label, ok := b["label"].(string); ok && strings.TrimSpace(label) != "" {
		runes := []rune(strings.TrimSpace(label))
		rec["label"] = string(runes[:min(200, len(runes))])
	}
	s.forecasts.locationMu.Lock()
	err := s.Store.SaveSecret(s.Key, "location", rec)
	s.forecasts.locationMu.Unlock()
	if err != nil {
		storageError(w, err)
		return
	}
	weather, solar := s.forecastClients()
	weather.ClearCache()
	solar.ClearCache()
	s.invalidateForecastCache()
	jsonOut(w, 200, rec)
}

// locationGeocode searches place names.
func (s *Server) locationGeocode(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()
	count := 5
	if v, e := strconv.Atoi(q.Get("count")); e == nil {
		count = v
	}
	client, _ := s.forecastClients()
	jsonOut(w, 200, client.Geocode(ctx, q.Get("q"), count))
}

// solarArrayGet returns the device's solar plane.
func (s *Server) solarArrayGet(w http.ResponseWriter, r *http.Request) {
	sn := s.requestSerial(r, nil)
	if sn == "" {
		fail(w, 400, "device_sn required")
		return
	}
	plane, ok, err := s.weatherStore().Plane(sn)
	if err != nil {
		storageError(w, err)
		return
	}
	key, _ := s.weatherStore().SolarKey(s.Key)
	var array any
	if ok {
		array = map[string]any{"declination": plane.Declination, "azimuth": plane.Azimuth, "kwp": plane.KWP}
	}
	jsonOut(w, 200, map[string]any{"device_sn": sn, "array": array, "has_key": key != ""})
}

// solarArrayPost saves the device's solar plane.
func (s *Server) solarArrayPost(w http.ResponseWriter, r *http.Request, b map[string]any) {
	sn := s.requestSerial(&http.Request{URL: r.URL}, b)
	if str(b, "device_sn") == "" {
		sn = s.live.activeSerial()
	}
	if sn == "" {
		fail(w, 400, "device_sn required")
		return
	}
	dec, ok1 := num.Parse(b["declination"])
	az, ok2 := num.Parse(b["azimuth"])
	kwp, ok3 := num.Parse(b["kwp"])
	if _, valid := forecast.ValidatePlane(dec, az, kwp); !ok1 || !ok2 || !ok3 || !valid {
		fail(w, 400, "declination 0-90, azimuth -180-180 (0=south), kwp 0.01-100")
		return
	}
	plane, err := s.weatherStore().SavePlane(sn, dec, az, kwp)
	if err != nil {
		storageError(w, err)
		return
	}
	_, solar := s.forecastClients()
	solar.ClearCache()
	s.invalidateForecastCache()
	jsonOut(w, 200, map[string]any{"device_sn": sn, "declination": plane.Declination, "azimuth": plane.Azimuth, "kwp": plane.KWP})
}

// solarArrayInfer fits a solar plane from two weeks of history and weather.
func (s *Server) solarArrayInfer(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()
	loc, ok, err := s.savedLocation()
	if err != nil || !ok {
		fail(w, 400, "location not set")
		return
	}
	sn := q.Get("device_sn")
	if sn == "" {
		sn = s.live.activeSerial()
	}
	if sn == "" {
		fail(w, 400, "device_sn required")
		return
	}
	now := time.Now().Unix()
	hist, _, _, err := s.energyInputs(sn, now, 14*24)
	if err != nil {
		storageError(w, err)
		return
	}
	wx := s.fitWeather(ctx, now, 14*24)
	out := forecast.InferPlane(hist, wx, num.FloatFrom(loc, "latitude"), num.FloatFrom(loc, "longitude"))
	if out["error"] != nil && out["declination"] == nil {
		peak := 0.0
		for _, h := range hist {
			peak = math.Max(peak, num.FloatFrom(h, "solar_w"))
		}
		fail(w, 400, fmt.Sprintf("%v (paired hours=%v, weather=%d, energy hours=%d, peak solar=%d W)", out["error"], valueOr(out["n_samples"], 0), len(wx), len(hist), int(math.Round(peak))))
		return
	}
	jsonOut(w, 200, out)
}

// solarKeyRoute reads, saves or clears the Forecast.Solar API key.
func (s *Server) solarKeyRoute(w http.ResponseWriter, r *http.Request, b map[string]any) {
	m := r.Method
	ws := s.weatherStore()
	_, solar := s.forecastClients()
	switch m {
	case "GET":
		key, _ := ws.SolarKey(s.Key)
		jsonOut(w, 200, map[string]any{"has_key": key != ""})
	case "POST":
		key, _ := b["api_key"].(string)
		if strings.TrimSpace(key) == "" {
			fail(w, 400, "api_key required")
			return
		}
		if err := ws.SaveSolarKey(s.Key, key); err != nil {
			fail(w, 500, "failed to save key")
			return
		}
		solar.ClearCache()
		s.invalidateForecastCache()
		jsonOut(w, 200, map[string]any{"ok": true})
	case "DELETE":
		if err := ws.ClearSolarKey(); err != nil {
			storageError(w, err)
			return
		}
		solar.ClearCache()
		s.invalidateForecastCache()
		jsonOut(w, 200, map[string]any{"ok": true})
	default:
		fail(w, 405, "method not allowed")
	}
}

// loadScheduleGet returns the load schedule with the learned profile.
func (s *Server) loadScheduleGet(w http.ResponseWriter, r *http.Request) {
	sn := s.requestSerial(r, nil)
	if sn == "" {
		fail(w, 400, "device_sn required")
		return
	}
	sched, err := s.loadSchedule(sn)
	if err != nil {
		storageError(w, err)
		return
	}
	learned := []map[string]any{}
	now := time.Now().Unix()
	if h, _, _, err := s.energyInputs(sn, now, 14*24); err == nil {
		learned = learnedProfile(forecast.FitLoadProfileOffset(h, now, s.carLoad(sn), 3600, s.tzOffset()))
	}
	out := map[string]any{"device_sn": sn, "learned_profile": learned}
	for k, v := range sched {
		out[k] = v
	}
	jsonOut(w, 200, out)
}

// loadSchedulePost saves the load schedule (optionally copied from the learned profile).
func (s *Server) loadSchedulePost(w http.ResponseWriter, r *http.Request, b map[string]any) {
	q := r.URL.Query()
	sn := str(b, "device_sn")
	if sn == "" {
		sn = s.live.activeSerial()
	}
	if sn == "" {
		fail(w, 400, "device_sn required")
		return
	}
	payload := map[string]any{}
	for k, v := range b {
		payload[k] = v
	}
	if v := q.Get("copy_learned"); v != "" && v != "0" {
		now := time.Now().Unix()
		h, _, _, err := s.energyInputs(sn, now, 14*24)
		if err != nil {
			fail(w, 400, "could not copy learned profile: "+err.Error())
			return
		}
		payload["windows"] = windowsFromProfile(forecast.FitLoadProfileOffset(h, now, s.carLoad(sn), 3600, s.tzOffset()))
		payload["mode"] = "scheduled"
	}
	rec := NormalizeLoadSchedule(payload)
	if err := s.Store.Put("settings", "load_schedule:"+sn, sn, rec); err != nil {
		storageError(w, err)
		return
	}
	s.invalidateForecastCache()
	out := map[string]any{"device_sn": sn}
	for k, v := range rec {
		out[k] = v
	}
	jsonOut(w, 200, out)
}
func valueOr(v any, d any) any {
	if v == nil {
		return d
	}
	return v
}
func (s *Server) tzOffset() int {
	loc, _, _ := s.savedLocation()
	return int(num.FloatFrom(loc, "utc_offset_seconds"))
}
func (s *Server) paramsGet(w http.ResponseWriter, r *http.Request) {
	sn := s.requestSerial(r, nil)
	if sn == "" {
		fail(w, 400, "no active device")
		return
	}
	rows, err := s.resolveDeviceParams(r.Context(), sn, 14*24)
	if err != nil {
		storageError(w, err)
		return
	}
	out := map[string]any{"device_sn": sn, "params": rows, "tz_offset_seconds": s.tzOffset()}
	if r.URL.Query().Get("debug_key") == "max_charge_w" {
		now := time.Now().Unix()
		h, _, _, err := s.energyInputs(sn, now, 14*24)
		if err != nil {
			out["debug"] = map[string]any{"key": "max_charge_w", "error": err.Error()}
		} else {
			wx := s.fitWeather(r.Context(), now, 14*24)
			v, n := forecast.FitMaxCharge(h, wx, s.tzOffset(), 100, 6, .95)
			var value any
			if v != nil {
				value = *v
			}
			// The Go fit does not expose per-sample candidates; counts and the
			// resulting value are reported instead of Python's sample list.
			out["debug"] = map[string]any{"key": "max_charge_w", "tz_offset_seconds": s.tzOffset(), "weather_observations": len(wx), "n_used_in_fit": n, "value": value, "samples": []any{}}
		}
	}
	jsonOut(w, 200, out)
}
func (s *Server) paramsPost(w http.ResponseWriter, r *http.Request, b map[string]any) {
	p := r.URL.Path
	if p != "/api/devices/params" && p != "/api/devices/params/refit" && p != "/api/devices/params/fit" {
		fail(w, 404, "not found")
		return
	}
	sn, key := str(b, "device_sn"), str(b, "key")
	if sn == "" {
		sn = s.live.activeSerial()
	}
	if p == "/api/devices/params/fit" {
		out, status, detail := s.fitDeviceParam(r.Context(), sn, key, b["lookback_hours"], b["apply"] == true)
		if status != 200 {
			fail(w, status, detail)
		} else {
			if b["apply"] == true {
				s.invalidateForecastCache()
			}
			jsonOut(w, 200, out)
		}
		return
	}
	if sn == "" || key == "" {
		fail(w, 400, "device_sn and key required")
		return
	}
	if !knownParam(key) {
		fail(w, 400, fmt.Sprintf("unknown param key: %q", key))
		return
	}
	hours := 14 * 24
	if p == "/api/devices/params" {
		if b["value"] == nil {
			if err := s.setParam(sn, key, nil, nil); err != nil {
				storageError(w, err)
				return
			}
		} else {
			v, ok := num.Parse(b["value"])
			if !ok {
				fail(w, 400, "value must be numeric or null")
				return
			}
			if err := s.setParam(sn, key, &v, map[string]any{"note": "set via Device tab"}); err != nil {
				storageError(w, err)
				return
			}
		}
	} else {
		// Refit drops the stored row, then re-resolves over the optional window.
		if err := s.setParam(sn, key, nil, nil); err != nil {
			storageError(w, err)
			return
		}
		if b["lookback_hours"] != nil {
			hours = clampFitLookback(b["lookback_hours"])
		}
	}
	out := map[string]any{"device_sn": sn, "key": key}
	for k, v := range s.resolveParam(r.Context(), sn, key, hours) {
		out[k] = v
	}
	if p == "/api/devices/params/refit" && b["lookback_hours"] != nil {
		out["lookback_hours"] = hours
	}
	s.invalidateForecastCache()
	jsonOut(w, 200, out)
}

// diagnoseIdleWindows ports forecaster.diagnose_idle_windows.
func diagnoseIdleWindows(history []forecast.Row) map[string]any {
	rows := []forecast.Row{}
	for _, r := range history {
		if r["ts"] != nil {
			rows = append(rows, r)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return num.FloatFrom(rows[i], "ts") < num.FloatFrom(rows[j], "ts") })
	rejected := map[string]int{"missing_soc": 0, "soc_drop_below_min_pp": 0, "solar_above_noise": 0, "ac_input_above_noise": 0, "dt_out_of_range": 0, "out_w_under_50": 0}
	qualifying := 0
	for i := 0; i+1 < len(rows); i++ {
		a, b := rows[i], rows[i+1]
		sa, sb := forecast.RowSOC(a), forecast.RowSOC(b)
		if sa == nil || sb == nil {
			rejected["missing_soc"]++
			continue
		}
		minPP := 2.0
		if a["system_soc"] != nil && b["system_soc"] != nil {
			minPP = .5
		}
		dt := (num.FloatFrom(b, "ts") - num.FloatFrom(a, "ts")) / 3600
		switch {
		case *sa-*sb < minPP:
			rejected["soc_drop_below_min_pp"]++
		case num.FloatFrom(a, "solar_wh") > 50:
			rejected["solar_above_noise"]++
		case num.FloatFrom(a, "ac_input_wh") > 50:
			rejected["ac_input_above_noise"]++
		case dt < .5 || dt > 6:
			rejected["dt_out_of_range"]++
		case num.FloatFrom(a, "output_wh")/dt < 50:
			rejected["out_w_under_50"]++
		default:
			qualifying++
		}
	}
	return map[string]any{"total_pairs": max(0, len(rows)-1), "qualifying_windows": qualifying, "needed_windows": 5, "rejected": rejected}
}

// rowSOCDiagnostics reports system_soc coverage. Python keeps process-global
// counters inside _row_soc; Go computes the same counters on demand from each
// device's 14-day fit window, so lifetime and last-fit windows coincide.
func (s *Server) rowSOCDiagnostics(w http.ResponseWriter) {
	now := time.Now().Unix()
	rows, err := s.Store.List("devices", "", 0, 0)
	if err != nil {
		storageError(w, err)
		return
	}
	hits, fallbacks, none := 0, 0, 0
	devices := []map[string]any{}
	for _, row := range rows {
		d, _ := row["device"].(map[string]any)
		sn := str(d, "device_sn")
		if sn == "" {
			continue
		}
		main, pack, _, _ := s.capacityHints(sn)
		if h, _, _, err := s.energyInputs(sn, now, 14*24); err == nil {
			for _, r := range h {
				switch {
				case r["system_soc"] != nil:
					hits++
				case r["battery_pct"] != nil:
					fallbacks++
				default:
					none++
				}
			}
		}
		packs, _ := s.Store.List("battery_packs", sn, float64(now-14*86400), 0)
		distinct, orders := map[string]bool{}, map[string]bool{}
		var latest any
		for _, p := range packs {
			latest = p["ts"]
			items, _ := p["packs"].([]any)
			for _, it := range items {
				pm, _ := it.(map[string]any)
				for _, k := range []string{"device_sn", "sn", "id"} {
					if v := fmt.Sprint(pm[k]); pm[k] != nil && v != "" {
						distinct[v] = true
						break
					}
				}
				if pm["order"] != nil {
					orders[fmt.Sprint(pm["order"])] = true
				}
			}
		}
		devices = append(devices, map[string]any{"device_sn": sn, "model_code": d["model_code"], "model_name": d["model_name"], "main_capacity_wh": nilZero(main), "pack_capacity_wh": nilZero(pack), "n_pack_snapshots_14d": len(packs), "distinct_packs_seen": len(distinct), "distinct_orders_seen": len(orders), "latest_pack_snapshot_ts": latest})
	}
	total := hits + fallbacks + none
	window := map[string]any{"system_soc_hits": hits, "battery_pct_fallbacks": fallbacks, "none_returns": none}
	stats := map[string]any{"system_soc_hits": hits, "battery_pct_fallbacks": fallbacks, "none_returns": none, "last_fit_at": now, "last_fit_caller": "diagnostics_scan", "last_fit_window": window, "since_ts": now - 14*86400, "last_fit_at_iso": time.Unix(now, 0).UTC().Format("2006-01-02T15:04:05Z")}
	var ratio any
	verdict := "no_data"
	if total > 0 {
		ratio = math.Round(float64(fallbacks)/float64(total)*1e4) / 1e4
		switch {
		case float64(hits)/float64(total) >= .9:
			verdict = "system_soc_dominant"
		case float64(fallbacks)/float64(total) >= .9:
			verdict = "fallback_dominant"
		default:
			verdict = "mixed"
		}
	}
	jsonOut(w, 200, map[string]any{"stats": stats, "interpretation": map[string]any{"fallback_ratio_lifetime": ratio, "fallback_ratio_last_fit": ratio, "verdict": verdict}, "devices": devices})
}
func nilZero(v float64) any {
	if v <= 0 {
		return nil
	}
	return v
}

// parasiticWindows ports /api/diagnostics/parasitic_fit_windows.
func (s *Server) parasiticWindows(w http.ResponseWriter, r *http.Request) {
	sn := s.requestSerial(r, nil)
	if sn == "" {
		fail(w, 400, "no active device")
		return
	}
	hours := 14 * 24
	if v, e := strconv.Atoi(r.URL.Query().Get("hours")); e == nil {
		hours = v
	}
	hours = max(1, min(hours, 30*24))
	h, capacity, _, err := s.energyInputs(sn, time.Now().Unix(), hours)
	if err != nil {
		storageError(w, err)
		return
	}
	capacity = s.resolvedCapacity(sn, capacity)
	sort.Slice(h, func(i, j int) bool { return num.FloatFrom(h[i], "ts") < num.FloatFrom(h[j], "ts") })
	overhead := .10
	windows := []map[string]any{}
	opt := func(ok bool, v float64) any {
		if !ok {
			return nil
		}
		return math.Round(v*10) / 10
	}
	for i := 0; i+1 < len(h); i++ {
		a, b := h[i], h[i+1]
		dt := (num.FloatFrom(b, "ts") - num.FloatFrom(a, "ts")) / 3600
		out := num.FloatFrom(a, "output_wh")
		if num.FloatFrom(a, "solar_wh") > 50 || num.FloatFrom(a, "ac_input_wh") > 50 || dt < .5 || dt > 6 || out/math.Max(dt, 1e-6) < 50 || a["battery_pct"] == nil || b["battery_pct"] == nil {
			continue
		}
		mainDrop := num.FloatFrom(a, "battery_pct") - num.FloatFrom(b, "battery_pct")
		load := out / dt
		drainMain := mainDrop * capacity / 100 / dt
		hasSys := a["system_soc"] != nil && b["system_soc"] != nil
		sysDrop := num.FloatFrom(a, "system_soc") - num.FloatFrom(b, "system_soc")
		drainSys := sysDrop * capacity / 100 / dt
		r2 := func(v any) any {
			if v == nil {
				return nil
			}
			return math.Round(num.FloatFrom(map[string]any{"v": v}, "v")*100) / 100
		}
		var sysDropOut any
		if hasSys {
			sysDropOut = math.Round(sysDrop*100) / 100
		}
		windows = append(windows, map[string]any{"ts_iso": time.Unix(int64(num.FloatFrom(a, "ts")), 0).UTC().Format("2006-01-02T15:04:05Z"), "dt_h": math.Round(dt*100) / 100, "main_soc_a": a["battery_pct"], "main_soc_b": b["battery_pct"], "main_drop_pp": math.Round(mainDrop*100) / 100, "system_soc_a": r2(a["system_soc"]), "system_soc_b": r2(b["system_soc"]), "system_drop_pp": sysDropOut, "load_w": math.Round(load*10) / 10, "observed_drain_w_main": opt(mainDrop > 0, drainMain), "observed_drain_w_system": opt(hasSys && sysDrop > 0, drainSys), "implied_parasitic_w_main": opt(mainDrop > 0, drainMain-load*(1+overhead)), "implied_parasitic_w_system": opt(hasSys && sysDrop > 0, drainSys-load*(1+overhead))})
	}
	median := func(key string, rows []map[string]any) any {
		vals := []float64{}
		for _, r := range rows {
			if r[key] != nil {
				vals = append(vals, num.FloatFrom(r, key))
			}
		}
		if len(vals) == 0 {
			return nil
		}
		sort.Float64s(vals)
		return math.Round(vals[len(vals)/2]*10) / 10
	}
	requireSystem := false
	for _, r := range h {
		requireSystem = requireSystem || r["system_soc"] != nil
	}
	runs := []map[string]any{}
	values, weights := []float64{}, []float64{}
	for _, run := range forecast.CleanDischargeRuns(h, capacity, requireSystem) {
		implied := run.DrainW - run.LoadW*(1+overhead)
		runs = append(runs, map[string]any{"dt_h": math.Round(run.Hours*100) / 100, "load_w": math.Round(run.LoadW*10) / 10, "drain_w": math.Round(run.DrainW*10) / 10, "implied_parasitic_w": math.Round(implied*10) / 10})
		values, weights = append(values, implied), append(weights, run.Hours*run.Hours)
	}
	var weighted any
	if v := forecast.LengthWeightedMedian(values, weights); v != nil {
		weighted = math.Round(*v*10) / 10
	}
	jsonOut(w, 200, map[string]any{"device_sn": sn, "hours": hours, "capacity_wh": capacity, "overhead_pct_assumed": overhead, "n_windows": len(windows), "median_implied_parasitic_w_main": median("implied_parasitic_w_main", windows), "median_implied_parasitic_w_system": median("implied_parasitic_w_system", windows), "n_runs": len(runs), "median_implied_parasitic_w_runs": median("implied_parasitic_w", runs), "weighted_median_implied_parasitic_w_runs": weighted, "runs": runs, "windows": windows})
}
