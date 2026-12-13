package store

import (
	"errors"
	"fmt"
	numutil "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/pocketbase/core"
	"math"
	"sort"
	"strings"
	"time"
)

// EnergyMinutes keeps imported/corrected accumulated Wh authoritative. Raw
// observations are integrated only with other raw observations, never with an
// aggregate row or across an outage. Aggregate minutes win on overlap.
func (s *Store) EnergyMinutes(sn string, since float64) ([]map[string]any, error) {
	return s.energyMinutesRange(sn, since, 0)
}
func (s *Store) energyMinutesRange(sn string, since, until float64) ([]map[string]any, error) {
	rows, err := s.energyInputRows(sn, since, until)
	if err != nil {
		return nil, err
	}
	return energyMinutesFromRows(sn, since, until, rows), nil
}

// energyInputRows loads the samples energyMinutesFromRows needs for a range:
// the range with half an hour either side, plus the nearest raw reading
// beyond each end.
func (s *Store) energyInputRows(sn string, since, until float64) ([]map[string]any, error) {
	readUntil := until
	if readUntil > 0 {
		readUntil += 1800
	} // include the ending observation of boundary intervals
	rows, err := s.ListRange("samples", sn, math.Max(0, since-1800), readUntil, 0)
	if err != nil {
		return nil, err
	}
	readSince := math.Max(0, since-1800)
	if readSince > 0 {
		neighbor, e := s.rawEnergyNeighbor(sn, readSince, true)
		if e != nil {
			return nil, e
		}
		if neighbor != nil {
			rows = append(rows, neighbor)
		}
	}
	if readUntil > 0 {
		neighbor, e := s.rawEnergyNeighbor(sn, math.Nextafter(readUntil, math.Inf(-1)), false)
		if e != nil {
			return nil, e
		}
		if neighbor != nil {
			rows = append(rows, neighbor)
		}
	}
	return rows, nil
}

func energyMinutesFromRows(sn string, since, until float64, rows []map[string]any) []map[string]any {
	sort.SliceStable(rows, func(i, j int) bool { return numutil.FloatFrom(rows[i], "ts") < numutil.FloatFrom(rows[j], "ts") })
	buckets := map[int64]map[string]any{}
	raw := []map[string]any{}
	portal := []map[string]any{}
	for _, r := range rows {
		if r["_energy_kind"] == "portal_solar" {
			portal = append(portal, r)
			continue
		}
		if r["bucket"] != nil || r["_energy_kind"] == "aggregate" {
			b := int64(numutil.FloatFrom(r, "bucket"))
			if r["bucket"] == nil {
				b = int64(numutil.FloatFrom(r, "ts")) / 60 * 60
			}
			if r["solar_coverage_s"] == nil && (r["last_solar_w"] != nil || r["solar_wh"] != nil) {
				r["solar_coverage_s"] = 60.0
			}
			buckets[b] = r
		} else {
			raw = append(raw, r)
		}
	}
	imported := map[int64]bool{}
	for b := range buckets {
		imported[b] = true
	}
	ensure := func(b int64) map[string]any {
		row := buckets[b]
		if row == nil {
			row = map[string]any{"ts": float64(b), "bucket": float64(b), "sample_count": 0.0}
			for _, f := range energyFields {
				row[f] = 0.0
			}
			buckets[b] = row
		}
		return row
	}
	for i, r := range raw {
		b := int64(numutil.FloatFrom(r, "ts")) / 60 * 60
		if !imported[b] {
			row := ensure(b)
			for dst, src := range map[string]string{"last_input_w": "input_power_w", "last_output_w": "output_power_w", "last_solar_w": "solar_input_w", "last_ac_input_w": "ac_input_w", "last_battery_pct": "battery_percent", "system_soc": "system_soc"} {
				if r[src] != nil {
					row[dst] = r[src]
				}
			}
			row["sample_count"] = numutil.FloatFrom(row, "sample_count") + 1
		}
		if i == 0 {
			continue
		}
		prev := raw[i-1]
		from, to := numutil.FloatFrom(prev, "ts"), numutil.FloatFrom(r, "ts")
		dt := to - from
		if dt <= 0 || dt > energyGap(sn, prev, r) {
			continue
		}
		integrationFrom, integrationTo := math.Max(from, math.Floor(since/60)*60), to
		if until > 0 {
			integrationTo = math.Min(integrationTo, until)
		}
		for cursor := integrationFrom; cursor < integrationTo; {
			minute := int64(math.Floor(cursor/60)) * 60
			end := math.Min(integrationTo, float64(minute+60))
			if !imported[minute] {
				row := ensure(minute)
				if (prev["solar_input_w"] != nil || prev["solar_w"] != nil) && (r["solar_input_w"] != nil || r["solar_w"] != nil) {
					row["solar_coverage_s"] = numutil.FloatFrom(row, "solar_coverage_s") + end - cursor
				}
				for dst, src := range map[string]string{"input_wh": "input_power_w", "output_wh": "output_power_w", "solar_wh": "solar_input_w", "ac_input_wh": "ac_input_w", "solar_charge_diverted_wh": "solar_charge_diverted_w", "transfer_in_wh": "transfer_in_w"} {
					av, zv := numutil.FloatFrom(prev, src), numutil.FloatFrom(r, src)
					if src == "solar_input_w" {
						if prev[src] == nil {
							av = numutil.FloatFrom(prev, "solar_w")
						}
						if r[src] == nil {
							zv = numutil.FloatFrom(r, "solar_w")
						}
					}
					left := av + (zv-av)*(cursor-from)/dt
					right := av + (zv-av)*(end-from)/dt
					row[dst] = numutil.FloatFrom(row, dst) + math.Max(0, (left+right)/2)*(end-cursor)/3600
				}
				row["solar_charge_diverted_wh"] = math.Min(numutil.FloatFrom(row, "solar_charge_diverted_wh"), numutil.FloatFrom(row, "output_wh"))
				// A linked EcoFlow's PV is part of the inverter's solar, but
				// not of its portal production; keep it apart to add back.
				if a, z := numutil.FloatFrom(prev, "additional_solar_w"), numutil.FloatFrom(r, "additional_solar_w"); a > 0 || z > 0 {
					left, right := a+(z-a)*(cursor-from)/dt, a+(z-a)*(end-from)/dt
					row[linkedSolarWh] = numutil.FloatFrom(row, linkedSolarWh) + (left+right)/2*(end-cursor)/3600
				}
			}
			cursor = end
		}
	}
	// Reported interval production replaces only the inverter's own solar
	// energy; a linked EcoFlow's PV measured in the same minutes is added. Keep measured
	// battery charging, consumption and SOC independent. Split uniformly for
	// chart resolution; the interval total remains the portal's exact value.
	for _, p := range portal {
		start := int64(numutil.FloatFrom(p, "ts"))
		seconds := int64(numutil.FloatFrom(p, "interval_s"))
		if seconds != 1800 {
			continue
		}
		for b := start; b < start+seconds; b += 60 {
			row := buckets[b]
			if row == nil {
				row = map[string]any{"ts": float64(b), "bucket": float64(b), "sample_count": 0.0}
				buckets[b] = row
			}
			row["solar_wh"] = numutil.FloatFrom(p, "solar_wh")/30 + numutil.FloatFrom(row, linkedSolarWh)
			row["solar_coverage_s"] = 60.0
			row["solar_energy_source"] = "siseli_portal"
		}
	}
	// A Siseli inverter's "charged" is its solar production: the portal's
	// interval totals, else the live estimate above. Its input_power_w is
	// solar plus grid at the inverter, which includes PV that only passed
	// through to the load, so integrating it overstated charging ~2.5x.
	siseli := strings.HasPrefix(sn, "siseli:")
	out := []map[string]any{}
	for b, row := range buckets {
		delete(row, linkedSolarWh)
		if siseli {
			row["input_wh"] = numutil.FloatFrom(row, "solar_wh")
		}
		if float64(b) >= since && (until == 0 || float64(b) < until) {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return numutil.FloatFrom(out[i], "ts") < numutil.FloatFrom(out[j], "ts") })
	return out
}

// linkedSolarWh is a minute's integrated additional_solar_w: the PV of an
// EcoFlow linked to a Siseli inverter. It only lives while minutes are built.
const linkedSolarWh = "_linked_solar_wh"

// energyGap is the longest interval between two readings that is integrated
// rather than treated as an outage. Cloud polling explicitly supplies its
// expected gap; other sources keep the short cutoff.
func energyGap(sn string, prev, r map[string]any) float64 {
	baseGap := 300.0
	// Historical Siseli observations predate the explicit cadence field.
	// Allow the default five-minute poll plus network overhead for those.
	if strings.HasPrefix(sn, "siseli:") {
		baseGap = 480
	}
	return math.Min(MaxEnergyGapSeconds, math.Max(baseGap, math.Max(numutil.FloatFrom(prev, "energy_max_gap_s"), numutil.FloatFrom(r, "energy_max_gap_s"))))
}
func (s *Store) CorrectOutput(sn string, start, end, power float64) (map[string]any, error) {
	if sn == "" || math.IsNaN(start) || math.IsNaN(end) || math.IsNaN(power) || math.IsInf(start, 0) || math.IsInf(end, 0) || math.IsInf(power, 0) || start < 0 || power < 0 || end <= start || end-start > 86400 {
		return nil, errors.New("device_sn and finite nonnegative power/timestamps required; range must be positive and at most 24 hours")
	}
	first := math.Floor(start/60) * 60
	last := first
	count := 0
	err := s.App.RunInTransaction(func(app core.App) error {
		tx := &Store{App: app}
		if cutoff, err := tx.EnergyCutoff(sn); err != nil {
			return err
		} else if first < cutoff {
			return ErrEnergyArchived
		}
		minutes, err := tx.EnergyMinutes(sn, first)
		if err != nil {
			return err
		}
		byBucket := map[float64]map[string]any{}
		for _, r := range minutes {
			byBucket[numutil.FloatFrom(r, "ts")] = r
		}
		for b := first; b < end; b += 60 {
			row := byBucket[b]
			if row == nil {
				row = map[string]any{"input_wh": 0.0, "solar_wh": 0.0, "ac_input_wh": 0.0, "sample_count": 1.0, "solar_coverage_s": 0.0}
			}
			row["ts"] = b
			row["bucket"] = b
			row["device_sn"] = sn
			row["output_wh"] = power / 60
			row["last_output_w"] = math.RoundToEven(power)
			row["solar_coverage_s"] = numutil.FloatFrom(row, "solar_coverage_s")
			row["_corrected_output"] = true
			row["_energy_kind"] = "aggregate"
			if err := tx.Put("samples", SampleKey(sn, b), sn, row); err != nil {
				return err
			}
			last = b
			count++
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"buckets": count, "start_bucket": first, "end_bucket": last, "output_w": math.RoundToEven(power)}, nil
}
func EnergyHistory(minutes []map[string]any, since float64, bucket int) []map[string]any {
	groups := map[int64][]map[string]any{}
	for _, r := range minutes {
		ts := numutil.FloatFrom(r, "ts")
		if ts < since {
			continue
		}
		b := int64(ts) / int64(bucket) * int64(bucket)
		groups[b] = append(groups[b], r)
	}
	out := []map[string]any{}
	for b, rows := range groups {
		p := map[string]any{"ts": float64(b)}
		coverage := 0.0
		for _, row := range rows {
			coverage += numutil.FloatFrom(row, "solar_coverage_s")
		}
		p["solar_coverage_s"] = coverage
		for _, f := range energyFields {
			v := 0.0
			for _, r := range rows {
				v += numutil.FloatFrom(r, f)
			}
			p[f] = v
		}
		for dst, src := range map[string]string{"input_w": "last_input_w", "output_w": "last_output_w", "solar_w": "last_solar_w", "ac_input_w": "last_ac_input_w", "battery_pct": "last_battery_pct", "system_soc": "system_soc"} {
			sum, n := 0.0, 0
			for _, r := range rows {
				if r[src] != nil {
					sum += numutil.FloatFrom(r, src)
					n++
				}
			}
			p[dst] = nil
			if n > 0 {
				p[dst] = sum / float64(n)
			} else if dst != "battery_pct" && dst != "system_soc" {
				p[dst] = 0.0
			}
		}
		p["solar_w"] = math.Max(numutil.FloatFrom(p, "solar_w"), numutil.FloatFrom(p, "solar_wh")*3600/float64(bucket))
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return numutil.FloatFrom(out[i], "ts") < numutil.FloatFrom(out[j], "ts") })
	return out
}
func EnergyTotals(minutes []map[string]any, now float64, offset int) map[string]any {
	startToday := math.Floor((now+float64(offset))/86400)*86400 - float64(offset)
	out := map[string]any{}
	for label, since := range map[string]float64{"lifetime": 0, "today": startToday, "last_7d": now - 7*86400, "last_30d": now - 30*86400} {
		totals := map[string]any{}
		for _, f := range energyFields {
			v := 0.0
			for _, r := range minutes {
				if numutil.FloatFrom(r, "ts") >= since {
					v += numutil.FloatFrom(r, f)
				}
			}
			totals[f] = v
		}
		if label != "lifetime" {
			totals["since_ts"] = since
		}
		out[label] = totals
	}
	return out
}
func EnergyDaily(minutes []map[string]any, offset int) []map[string]any {
	groups := map[string][]map[string]any{}
	for _, r := range minutes {
		date := time.Unix(int64(numutil.FloatFrom(r, "ts"))+int64(offset), 0).UTC().Format("2006-01-02")
		groups[date] = append(groups[date], r)
	}
	out := []map[string]any{}
	for date, rows := range groups {
		r := map[string]any{"date": date, "peak_solar_w": 0.0, "peak_output_w": 0.0, "min_soc": nil, "max_soc": nil}
		for dst, src := range map[string]string{"solar_kwh": "solar_wh", "consumed_kwh": "output_wh", "charged_kwh": "input_wh", "grid_kwh": "ac_input_wh", "diverted_kwh": "solar_charge_diverted_wh"} {
			v := 0.0
			for _, p := range rows {
				v += numutil.FloatFrom(p, src)
			}
			r[dst] = math.RoundToEven(v/10) / 100
		}
		for _, p := range rows {
			r["peak_solar_w"] = math.Max(numutil.FloatFrom(r, "peak_solar_w"), numutil.FloatFrom(p, "last_solar_w"))
			r["peak_output_w"] = math.Max(numutil.FloatFrom(r, "peak_output_w"), numutil.FloatFrom(p, "last_output_w"))
			if v := p["last_battery_pct"]; v != nil {
				if r["min_soc"] == nil || numutil.FloatValue(v) < numutil.FloatFrom(r, "min_soc") {
					r["min_soc"] = v
				}
				if r["max_soc"] == nil || numutil.FloatValue(v) > numutil.FloatFrom(r, "max_soc") {
					r["max_soc"] = v
				}
			}
		}
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return text(out[i]["date"]) < text(out[j]["date"]) })
	return out
}
func (s *Store) SetCapacity(sn string, capacity any) error {
	if sn == "" {
		return errors.New("device_sn required")
	}
	if capacity != nil && (numutil.FloatValue(capacity) < 500 || numutil.FloatValue(capacity) > 200000) {
		return errors.New("capacity must be null or 500..200000 Wh")
	}
	row, err := s.Get("devices", sn)
	if err != nil {
		return err
	}
	device, _ := row["device"].(map[string]any)
	if device == nil {
		return fmt.Errorf("device metadata missing")
	}
	device["capacity_wh_override"] = capacity
	row["capacity_wh_override"] = capacity
	row["_capacity_corrected"] = true
	return s.Put("devices", sn, sn, row)
}

// DecorateHistorySOC uses the nearest complete pack snapshot within 30 minutes.
// Separate imported pack rows at the same timestamp form one snapshot.
func (s *Store) DecorateHistorySOC(sn string, history []map[string]any, mainCapacity, packCapacity float64) error {
	return s.DecorateHistorySOCMulti(sn, [][]map[string]any{history}, mainCapacity, packCapacity)
}

// DecorateHistorySOCMulti shares one bounded battery_packs range read across
// multiple history slices (e.g. 14-day hourly history and 10-minute fresh SOC).
func (s *Store) DecorateHistorySOCMulti(sn string, groups [][]map[string]any, mainCapacity, packCapacity float64) error {
	if mainCapacity <= 0 || packCapacity <= 0 {
		return nil
	}
	// Archived hours already hold their pack-weighted battery %.
	cutoff, err := s.EnergyCutoff(sn)
	if err != nil {
		return err
	}
	minTS, maxTS := math.Inf(1), math.Inf(-1)
	for _, history := range groups {
		for _, row := range history {
			if row["battery_pct"] == nil || numutil.FloatFrom(row, "ts") < cutoff {
				continue
			}
			ts := numutil.FloatFrom(row, "ts")
			if ts < minTS {
				minTS = ts
			}
			if ts > maxTS {
				maxTS = ts
			}
		}
	}
	if math.IsInf(minTS, 1) {
		return nil
	}
	snapshots, err := s.packSOCSnapshots(sn, math.Max(0, minTS-1800), maxTS+1801)
	if err != nil {
		return err
	}
	if len(snapshots) == 0 {
		return nil
	}
	times := make([]float64, len(snapshots))
	for i, p := range snapshots {
		times[i] = p.TS
	}
	for _, history := range groups {
		for _, row := range history {
			if row["battery_pct"] == nil || numutil.FloatFrom(row, "ts") < cutoff {
				continue
			}
			target := numutil.FloatFrom(row, "ts")
			idx := sort.SearchFloat64s(times, target)
			nearest := -1
			distance := math.Inf(1)
			for _, i := range []int{idx - 1, idx} {
				if i >= 0 && i < len(times) {
					d := math.Abs(times[i] - target)
					if d <= 1800 && d <= distance {
						distance = d
						nearest = i
					}
				}
			}
			if nearest < 0 {
				continue
			}
			sum, capacity := numutil.FloatFrom(row, "battery_pct")*mainCapacity, mainCapacity
			snapshot := snapshots[nearest]
			sum += snapshot.Sum * packCapacity
			capacity += snapshot.Count * packCapacity
			row["system_soc"] = math.Max(0, math.Min(100, sum/capacity))
		}
	}
	return nil
}

// LatestPackCount returns the expansion-pack count from the latest timestamped
// snapshot using idx_battery_packs_device_ts instead of scanning lifetime rows.
func (s *Store) LatestPackCount(sn string) (int, error) {
	if sn == "" {
		return 0, nil
	}
	snapshot, err := s.LatestPackSnapshot(sn)
	if err != nil {
		return 0, err
	}
	packs, _ := snapshot["packs"].([]any)
	return len(packs), nil
}
