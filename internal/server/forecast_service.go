package server

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/compdani/jackery-monitor/internal/num"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/compdani/jackery-monitor/internal/weatherstore"
)

// forecastRuntime coordinates the shared weather clients and caches API responses.
type forecastRuntime struct {
	// Weather and SolarForecast are injectable for fixture HTTP tests.
	Weather       *forecast.WeatherClient
	SolarForecast *forecast.SolarClient
	once          sync.Once
	fetch         sync.Mutex
	locationMu    sync.Mutex
	cacheMu       sync.Mutex
	cache         map[forecastCacheKey]*forecastCacheEntry
}

type forecastCacheKey struct {
	serial  string
	preview bool
}

type forecastCacheEntry struct {
	ready   chan struct{}
	expires time.Time
	value   map[string]any
}

const forecastCacheTTL = 60 * time.Second

func (s *Server) invalidateForecastCache() {
	s.forecasts.cacheMu.Lock()
	s.forecasts.cache = nil
	s.forecasts.cacheMu.Unlock()
}

// cachedForecast coalesces concurrent /api/forecast reads for the same device
// and reuses recent responses for 60s so tab switches don't recompute or write.
func (s *Server) cachedForecast(ctx context.Context, sn string, preview bool) map[string]any {
	resolvedSN := sn
	if resolvedSN == "" {
		resolvedSN = s.live.activeSerial()
	}
	if resolvedSN == "" {
		return s.buildForecastWithMode(ctx, sn, time.Now().Unix(), true, preview)
	}
	key := forecastCacheKey{serial: resolvedSN, preview: preview}
	s.forecasts.cacheMu.Lock()
	if s.forecasts.cache == nil {
		s.forecasts.cache = map[forecastCacheKey]*forecastCacheEntry{}
	}
	now := time.Now()
	if preview {
		full := s.forecasts.cache[forecastCacheKey{serial: resolvedSN}]
		if full != nil && now.Before(full.expires) {
			s.forecasts.cacheMu.Unlock()
			return full.value
		}
	}
	entry := s.forecasts.cache[key]
	leader := entry == nil || (!entry.expires.IsZero() && !now.Before(entry.expires))
	if leader {
		entry = &forecastCacheEntry{ready: make(chan struct{})}
		s.forecasts.cache[key] = entry
	}
	s.forecasts.cacheMu.Unlock()
	if leader {
		val := s.buildForecastWithMode(ctx, resolvedSN, now.Unix(), true, preview)
		s.forecasts.cacheMu.Lock()
		entry.value = val
		if val["error"] == nil && val["ready"] == true {
			entry.expires = time.Now().Add(forecastCacheTTL)
		} else if s.forecasts.cache[key] == entry {
			delete(s.forecasts.cache, key)
		}
		s.forecasts.cacheMu.Unlock()
		close(entry.ready)
		return val
	}
	select {
	case <-entry.ready:
		return entry.value
	case <-ctx.Done():
		return map[string]any{"error": "request canceled", "configured": true}
	}
}

var errNoLocation = errors.New("location not set")

func (s *Server) forecastClients() (*forecast.WeatherClient, *forecast.SolarClient) {
	s.forecasts.once.Do(func() {
		if s.forecasts.Weather == nil {
			s.forecasts.Weather = &forecast.WeatherClient{}
		}
		if s.forecasts.Weather.Store == nil {
			s.forecasts.Weather.Store = weatherstore.PocketWeatherStore{Store: s.Store}
		}
		if s.forecasts.SolarForecast == nil {
			s.forecasts.SolarForecast = &forecast.SolarClient{}
		}
	})
	return s.forecasts.Weather, s.forecasts.SolarForecast
}
func (s *Server) weatherStore() weatherstore.PocketWeatherStore {
	return weatherstore.PocketWeatherStore{Store: s.Store}
}

// savedLocation returns the decrypted location and whether it holds usable
// coordinates (location.py's _validate rules).
func (s *Server) savedLocation() (map[string]any, bool, error) {
	v, err := s.Store.Secret(s.Key, "location")
	if isMissing(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if v["latitude"] == nil || v["longitude"] == nil {
		return v, false, nil
	}
	return v, forecast.ValidLocation(num.FloatFrom(v, "latitude"), num.FloatFrom(v, "longitude")), nil
}

// weatherNow fetches irradiance for the saved location. Successful live
// responses merge Open-Meteo's timezone into the location record, matching
// location.update_timezone.
func (s *Server) weatherNow(ctx context.Context) (forecast.Weather, error) {
	loc, ok, err := s.savedLocation()
	if err != nil {
		return forecast.Weather{}, err
	}
	if !ok {
		return forecast.Weather{}, errNoLocation
	}
	return s.weatherAt(ctx, loc)
}

func (s *Server) weatherAt(ctx context.Context, loc map[string]any) (forecast.Weather, error) {
	client, _ := s.forecastClients()
	s.forecasts.fetch.Lock()
	client.Offset = int(num.FloatFrom(loc, "utc_offset_seconds"))
	w, err := client.Fetch(ctx, num.FloatFrom(loc, "latitude"), num.FloatFrom(loc, "longitude"))
	s.forecasts.fetch.Unlock()
	if err == nil && !w.Synthetic && !w.Stale && w.Timezone != "" && (loc["utc_offset_seconds"] == nil || int(num.FloatFrom(loc, "utc_offset_seconds")) != w.Offset || str(loc, "timezone") != w.Timezone) {
		if e := s.updateLocationMetadata(loc, map[string]any{"utc_offset_seconds": w.Offset, "timezone": w.Timezone}); e != nil {
			s.Store.App.Logger().Warn("location timezone update", "error", e)
		}
	}
	return w, err
}

func (s *Server) updateLocationMetadata(original, fields map[string]any) error {
	s.forecasts.locationMu.Lock()
	defer s.forecasts.locationMu.Unlock()
	current, ok, err := s.savedLocation()
	if err != nil || !ok {
		return err
	}
	for _, key := range []string{"latitude", "longitude", "updated_at"} {
		if num.FloatFrom(current, key) != num.FloatFrom(original, key) {
			return nil
		}
	}
	for key, value := range fields {
		current[key] = value
	}
	return s.Store.SaveSecret(s.Key, "location", current)
}

func (s *Server) packCount(sn string) int {
	n, err := s.Store.LatestPackCount(sn)
	if err != nil {
		return 0
	}
	return n
}

func (s *Server) applyStoredParamOverrides(sn string, opts *forecast.BuildOptions) {
	read := func(key string) *float64 {
		row, err := s.storedParam(sn, key)
		if err != nil || row == nil || row["value"] == nil {
			return nil
		}
		v := num.FloatFrom(row, "value")
		return &v
	}
	opts.SolarCoeffOverride = read("solar_coefficient")
	opts.ParasiticOverride = read("parasitic_w")
	opts.OverheadOverride = read("inverter_overhead_pct")
	opts.ChargeEffOverride = read("charge_efficiency")
}
func (s *Server) carLoad(sn string) float64 {
	c, err := s.solarConfig(sn)
	if err != nil || c.CarLoadW <= 0 {
		return 1400
	}
	return c.CarLoadW
}

// buildForecast mirrors server.py's _build_and_record_forecast: one path for
// /api/forecast and the hourly recorder, so both persist identical rows.
func (s *Server) buildForecast(ctx context.Context, sn string, now int64, record bool) map[string]any {
	return s.buildForecastWithMode(ctx, sn, now, record, false)
}

func (s *Server) buildForecastWithMode(ctx context.Context, sn string, now int64, record, preview bool) map[string]any {
	loc, ok, err := s.savedLocation()
	if err != nil {
		return map[string]any{"error": "location unavailable", "error_detail": err.Error(), "configured": false}
	}
	if !ok {
		return map[string]any{"error": "location not set", "configured": false}
	}
	if sn == "" {
		sn = s.live.activeSerial()
	}
	if sn == "" {
		return map[string]any{"error": "no active device", "configured": true}
	}
	site := forecastSite{lat: num.FloatFrom(loc, "latitude"), lon: num.FloatFrom(loc, "longitude"), savedOffset: int(num.FloatFrom(loc, "utc_offset_seconds"))}
	site.plane, site.hasPlane, err = s.weatherStore().Plane(sn)
	if err != nil {
		return map[string]any{"error": "solar array unavailable", "error_detail": err.Error(), "configured": true}
	}
	site.apiKey, site.keyErr = s.weatherStore().SolarKey(s.Key)

	in := s.fetchForecastInputs(ctx, sn, now, loc, site, preview)
	if in.wxErr != nil || len(in.wx.Hourly) == 0 {
		detail := in.wx.Error
		if in.wxErr != nil {
			detail = in.wxErr.Error()
		}
		return map[string]any{"error": "Weather service unreachable (Open-Meteo)", "error_detail": detail, "configured": true}
	}
	wx := in.wx
	wx.Hourly = slices.Clone(wx.Hourly)
	sort.Slice(wx.Hourly, func(i, j int) bool { return num.FloatFrom(wx.Hourly[i], "ts") < num.FloatFrom(wx.Hourly[j], "ts") })
	offset := wx.Offset
	if wx.Timezone == "" && offset == 0 {
		offset = site.savedOffset
	}
	if in.histErr != nil {
		return map[string]any{"error": "history unavailable", "error_detail": in.histErr.Error(), "configured": true}
	}
	mainSOC, start, capacity := s.forecastStart(sn, s.resolvedCapacity(sn, in.capacity), in.soc)
	solar := s.forecastSolar(ctx, sn, site, in, offset, now, preview)
	sched, err := s.loadSchedule(sn)
	if err != nil {
		return map[string]any{"error": "load schedule unavailable", "error_detail": err.Error(), "configured": true}
	}
	opts := s.forecastOptions(sn, now, offset, site, sched, solar)
	result := forecast.Build(in.history, wx.Hourly, start, capacity, opts)
	if result["ready"] == true && record && solar.meta["pending"] != true {
		s.recordForecastResult(sn, result, now, offset)
	}
	threshold := any(20)
	if values, _, e := s.settingValues(); e == nil {
		threshold = values["low_battery_threshold"]
	}
	out := map[string]any{"device_sn": sn, "low_battery_threshold": threshold, "main_soc_pct": mainSOC, "system_soc_pct": start, "pack_count": opts.Packs, "today_actual_solar_wh": s.todayActualSolar(sn, now, offset), "weather_synthetic": wx.Synthetic, "weather_stale": wx.Stale, "forecast_solar": solar.meta, "solar_array": solar.planeOut, "forecast_solar_has_key": site.keyErr == nil && site.apiKey != "", "load_schedule": sched}
	for k, v := range result {
		out[k] = v
	}
	out["configured"] = true
	return out
}

// forecastSite is the saved location and the device's solar array.
type forecastSite struct {
	lat, lon    float64
	savedOffset int
	plane       forecast.Plane
	hasPlane    bool
	apiKey      string
	keyErr      error
}

// forecastInputs are the slow inputs fetched in parallel.
type forecastInputs struct {
	wx       forecast.Weather
	wxErr    error
	history  []forecast.Row
	capacity float64
	soc      *float64
	histErr  error
	// est is the Forecast.Solar estimate when solarReady (fetched with the
	// saved offset alongside the other inputs).
	est        forecast.SolarEstimate
	solarReady bool
}

// fetchForecastInputs fetches weather, 14-day energy history and (unless
// previewing) Forecast.Solar in parallel.
func (s *Server) fetchForecastInputs(ctx context.Context, sn string, now int64, loc map[string]any, site forecastSite, preview bool) forecastInputs {
	var in forecastInputs
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if s.charge.Forecast != nil {
			in.wx.Hourly, in.wxErr = s.charge.Forecast.Weather(ctx, sn, now)
		} else {
			in.wx, in.wxErr = s.weatherAt(ctx, loc)
		}
	}()
	go func() {
		defer wg.Done()
		in.history, in.capacity, in.soc, in.histErr = s.energyInputs(sn, now, 14*24)
	}()
	if !preview && site.hasPlane && loc["utc_offset_seconds"] != nil {
		in.solarReady = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, solar := s.forecastClients()
			in.est = solar.Fetch(ctx, site.lat, site.lon, int(site.plane.Declination), int(site.plane.Azimuth), site.plane.KWP, site.savedOffset, site.apiKey)
		}()
	}
	wg.Wait()
	return in
}

// forecastStart resolves the main-unit SOC, the system SOC the simulation
// starts from and the capacity, applying a Siseli seed when present.
func (s *Server) forecastStart(sn string, capacity float64, soc *float64) (mainSOC, start, outCapacity float64) {
	mainSOC = 50.0
	if cached, e := s.Store.Get("devices", sn); e == nil {
		if t, ok := cached["telemetry"].(map[string]any); ok && t["battery_percent"] != nil {
			mainSOC = num.FloatFrom(t, "battery_percent")
		}
	}
	start = mainSOC
	if soc != nil {
		start = *soc
	}
	if seed, seedCap := s.siseliSeed(sn); seed != nil || seedCap > 0 {
		if seed != nil {
			start = *seed
		}
		if cached, _ := s.Store.Get("devices", sn); seedCap > 0 && num.FloatFrom(cached, "capacity_wh_override") <= 0 {
			capacity = max(capacity, seedCap)
		}
	}
	return mainSOC, start, capacity
}

// forecastSolarResult is the Forecast.Solar contribution to a build.
type forecastSolarResult struct {
	meta     map[string]any
	planeOut any
	planeOpt *forecast.Plane
	hourly   map[int64]float64
	history  map[int64]float64
}

// forecastSolar resolves the Forecast.Solar estimate for the array (cached
// only when previewing; refetched when the weather's offset differs from
// the saved one) and records/loads its history.
func (s *Server) forecastSolar(ctx context.Context, sn string, site forecastSite, in forecastInputs, offset int, now int64, preview bool) forecastSolarResult {
	out := forecastSolarResult{meta: map[string]any{"configured": false}, hourly: map[int64]float64{}}
	if !site.hasPlane {
		return out
	}
	plane, est := site.plane, in.est
	pCopy := plane
	out.planeOpt = &pCopy
	out.planeOut = map[string]any{"declination": plane.Declination, "azimuth": plane.Azimuth, "kwp": plane.KWP}
	out.meta["configured"] = true
	if preview {
		_, solar := s.forecastClients()
		var cached bool
		est, cached = solar.Cached(site.lat, site.lon, plane.Declination, plane.Azimuth, plane.KWP, offset)
		out.meta["pending"] = !cached
	} else if !in.solarReady || offset != site.savedOffset {
		_, solar := s.forecastClients()
		est = solar.Fetch(ctx, site.lat, site.lon, int(plane.Declination), int(plane.Azimuth), plane.KWP, offset, site.apiKey)
	}
	out.meta["error"] = nil
	if est.Error != "" {
		out.meta["error"] = est.Error
	}
	out.meta["stale"] = est.Stale
	for _, r := range est.Hourly {
		out.hourly[int64(num.FloatFrom(r, "ts"))] = num.FloatFrom(r, "watts")
	}
	ws := weatherstore.SolarSite{Lat: site.lat, Lon: site.lon, Plane: plane}
	if !preview && !est.Stale && len(est.Hourly) > 0 {
		if e := s.weatherStore().SaveSolarHistory(sn, ws, est.Hourly, now); e != nil {
			s.Store.App.Logger().Debug("save solar history", "device", sn, "error", e)
		}
	}
	if sh, e := s.weatherStore().LoadSolarHistory(sn, ws, now-14*86400); e == nil {
		out.history = sh
	}
	return out
}

// forecastOptions assembles the simulation options for sn.
func (s *Server) forecastOptions(sn string, now int64, offset int, site forecastSite, sched map[string]any, solar forecastSolarResult) forecast.BuildOptions {
	var windows []automation.Window
	data, _ := json.Marshal(sched["windows"])
	_ = json.Unmarshal(data, &windows)
	opts := forecast.BuildOptions{
		Now:            now,
		Offset:         offset,
		Packs:          s.packCount(sn),
		CarLoad:        s.carLoad(sn),
		Lat:            site.lat,
		Lon:            site.lon,
		Plane:          solar.planeOpt,
		SolarHistory:   solar.history,
		LoadMode:       str(sched, "mode"),
		Windows:        windows,
		SleepStart:     str(sched, "sleep_start"),
		SleepEnd:       str(sched, "sleep_end"),
		DisableCeiling: s.ecoflowBatteryWh(sn) > 0,
	}
	s.applyStoredParamOverrides(sn, &opts)
	if len(solar.hourly) > 0 {
		opts.SolarHourly = solar.hourly
	}
	return opts
}

// recordForecastResult stores the predictions and refreshes the daily
// summary; failures are logged, not returned.
func (s *Server) recordForecastResult(sn string, result map[string]any, now int64, offset int) {
	hours, _ := result["forecast"].([]forecast.Row)
	if _, e := s.Store.RecordForecast(sn, float64(now), hours); e != nil {
		s.Store.App.Logger().Warn("record forecast", "device", sn, "error", e)
	}
	if e := s.updateDailySummary(sn, hours, now, offset); e != nil {
		s.Store.App.Logger().Warn("daily summary", "device", sn, "error", e)
	}
}

// todayActualSolar is today's measured solar energy (Wh) in the forecast's
// time zone, from rollups when ready.
func (s *Server) todayActualSolar(sn string, now int64, offset int) float64 {
	startToday := float64((now+int64(offset))/86400*86400 - int64(offset))
	if v, e := s.Store.SolarSinceFromRollups(sn, startToday); e == nil {
		return v
	}
	if minutes, e := s.Store.EnergyMinutesFallback(sn, startToday, float64(now)); e == nil {
		totals := store.EnergyTotals(minutes, float64(now), offset)
		if t, ok := totals["today"].(map[string]any); ok {
			return num.FloatFrom(t, "solar_wh")
		}
	}
	return 0
}

// sunPhases ports server.py's _find_sun_phases.
func sunPhases(hours []forecast.Row) (sunset, sunrise forecast.Row) {
	if len(hours) == 0 {
		return nil, nil
	}
	inDay := num.FloatFrom(hours[0], "solar_w") > 0
	for i, h := range hours {
		sun := num.FloatFrom(h, "solar_w") > 0
		if inDay && !sun && i > 0 {
			sunset = hours[i-1]
		}
		if !inDay && sun && i > 0 && sunrise == nil {
			sunrise = hours[i-1]
			break
		}
		inDay = sun
	}
	return sunset, sunrise
}

// updateDailySummary ports _update_daily_summary: today's predicted/actual
// sunset/sunrise row followed by a 14-day actual backfill.
func (s *Server) updateDailySummary(sn string, hours []forecast.Row, now int64, offset int) error {
	if len(hours) == 0 {
		return nil
	}
	set, rise := sunPhases(hours)
	main, pack, _, err := s.capacityHints(sn)
	if err != nil {
		return err
	}
	fields := map[string]any{}
	for name, e := range map[string]forecast.Row{"sunset": set, "sunrise": rise} {
		if e == nil {
			continue
		}
		ts := num.FloatFrom(e, "ts")
		fields[name+"_ts"] = ts
		fields["predicted_"+name+"_soc_pct"] = e["predicted_soc"]
		if ts <= float64(now) {
			v, err := s.Store.SystemSOCAt(sn, ts, main, pack)
			if err != nil {
				return err
			}
			if v != nil {
				fields["actual_"+name+"_soc_pct"] = *v
			}
		}
	}
	date := time.Unix(now+int64(offset), 0).UTC().Format("2006-01-02")
	if err = s.Store.UpsertDailySummary(sn, date, float64(now), fields); err != nil {
		return err
	}
	_, err = s.Store.BackfillDailyActuals(sn, now, 14, main, pack)
	return err
}

// recordAllForecasts ports _record_forecasts_for_all_devices; one failing
// device never prevents the others from recording.
func (s *Server) recordAllForecasts(ctx context.Context, now int64) (recorded, skipped int, err error) {
	if _, ok, e := s.savedLocation(); e != nil || !ok {
		return 0, 0, e
	}
	rows, err := s.Store.List("devices", "", 0, 0)
	if err != nil {
		return 0, 0, err
	}
	for _, row := range rows {
		d, _ := row["device"].(map[string]any)
		sn := str(d, "device_sn")
		if sn == "" {
			continue
		}
		res := s.buildForecast(ctx, sn, now, true)
		if hours, _ := res["forecast"].([]forecast.Row); res["ready"] == true && len(hours) > 0 {
			recorded++
		} else {
			skipped++
		}
	}
	return recorded, skipped, nil
}

// ForecastRecorderLoop records predictions hourly (90s after start) so
// accuracy analytics accumulate even when nobody opens the Forecast tab.
func (s *Server) ForecastRecorderLoop(ctx context.Context) {
	s.forecastRecorderLoop(ctx, 90*time.Second, time.Hour)
}
func (s *Server) forecastRecorderLoop(ctx context.Context, initial, interval time.Duration) {
	timer := time.NewTimer(initial)
	defer timer.Stop()
	bo := automation.LoopBackoff{Max: 4 * time.Hour}
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		recorded, skipped, err := s.recordAllForecasts(ctx, time.Now().Unix())
		if err != nil {
			bo.RecordFailure()
			s.Store.App.Logger().Warn("forecast recorder", "error", err)
		} else {
			bo.Reset()
			s.Store.App.Logger().Debug("forecast recorder", "recorded", recorded, "skipped", skipped)
		}
		timer.Reset(bo.NextSleep(interval))
	}
}
