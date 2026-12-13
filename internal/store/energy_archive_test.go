package store

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	num "github.com/compdani/jackery-monitor/internal/num"
)

// archiveFixture records a reading every 4 minutes over [from, to), so
// energy needs the neighbour on the other side of each hour and month.
func archiveFixture(t *testing.T, s *Store, sn string, from, to time.Time) {
	t.Helper()
	for at := from; at.Before(to); at = at.Add(4 * time.Minute) {
		// Leave gaps, like an offline device.
		if at.Hour()%7 == 3 {
			continue
		}
		ts := float64(at.Unix())
		x := float64(at.Unix()/240%97) / 97
		row := map[string]any{"ts": ts, "input_power_w": 400 * x, "output_power_w": 1500 * (1 - x), "solar_input_w": 300 * x, "ac_input_w": 100 * x,
			"solar_charge_diverted_w": 10 * x, "transfer_in_w": 20 * x, "battery_percent": math.Round(100 * x), "battery_temp_c": 10 + 10*x, "error_code": 0.0}
		if at.Day() == 5 {
			row["error_code"] = 17.0
		}
		if at.Day() == 6 {
			delete(row, "battery_temp_c")
		}
		if err := s.Put("samples", fmt.Sprintf("%s:%.0f", sn, ts), sn, row); err != nil {
			t.Fatal(err)
		}
		if at.Minute()%20 == 0 {
			if err := s.Put("battery_packs", fmt.Sprintf("p:%s:%.0f", sn, ts), sn, map[string]any{"ts": ts, "packs": []any{map[string]any{"rb": 50.0}, map[string]any{"rb": 100 * x}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	finishEnergyBuild(t, s, sn)
	finishPacks(t, s, sn)
}

func deleteDetail(t *testing.T, s *Store, sn string, cutoff float64) {
	t.Helper()
	for table, keep := range map[string]float64{"samples": MaxEnergyGapSeconds, "battery_packs": 0, "energy_minutes": 0, "pack_minutes": 0} {
		if _, err := s.App.DB().NewQuery(fmt.Sprintf("DELETE FROM %s WHERE device_sn='%s' AND ts<%f", table, sn, cutoff-keep)).Execute(); err != nil {
			t.Fatal(err)
		}
	}
}

func archiveZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestArchiveKeepsTotals(t *testing.T) {
	// Both daylight-saving changes, a leap February and a half-hour timezone.
	for _, c := range []struct {
		zone        string
		year, month int
	}{{"America/Chicago", 2026, 11}, {"America/Chicago", 2026, 3}, {"Asia/Kolkata", 2028, 2}} {
		t.Run(fmt.Sprintf("%s-%d", c.zone, c.month), func(t *testing.T) {
			s, sn, loc := predictionStore(t), "a", archiveZone(t, c.zone)
			from := time.Date(c.year, time.Month(c.month), 1, 0, 0, 0, 0, loc)
			to := from.AddDate(0, 1, 0)
			archiveFixture(t, s, sn, from, from.AddDate(0, 0, 6))
			archiveFixture(t, s, sn, to.AddDate(0, 0, -1), to.AddDate(0, 0, 1))
			opt := ArchiveOptions{Loc: loc, MainWh: 5000, PackWh: 5000, HighOutputW: 1000}

			type reading struct {
				periods []PeriodTotals
				high    []float64
				daily   []map[string]any
				hourly  []map[string]any
			}
			read := func() reading {
				t.Helper()
				var r reading
				// Whole month, whole hours, and a range crossing the cutoff.
				for _, p := range [][2]time.Time{{from, to}, {from.Add(5 * time.Hour), from.Add(77 * time.Hour)}, {to.Add(-7 * time.Hour), to.Add(91 * time.Minute)}} {
					a, b := float64(p[0].Unix()), float64(p[1].Unix())
					total, err := s.EnergyPeriod(sn, a, b)
					if err != nil {
						t.Fatal(err)
					}
					wh, minutes, err := s.HighOutputEnergy(sn, a, b, 1000)
					if err != nil {
						t.Fatal(err)
					}
					r.periods, r.high = append(r.periods, total), append(r.high, wh, float64(minutes))
				}
				var err error
				if r.daily, err = s.EnergyDailyAtLocation(sn, 0, loc); err != nil {
					t.Fatal(err)
				}
				for _, row := range r.daily {
					row["date"] = num.ParseValue(row["date"].(string)[8:])
				}
				if c.zone != "Asia/Kolkata" { // chart hours follow UTC
					if r.hourly, err = s.EnergyHourlyFromRollups(sn, 0); err == nil {
						err = s.DecorateHistorySOC(sn, r.hourly, 5000, 5000)
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				return r
			}
			same := func(want, got reading) {
				t.Helper()
				for i, w := range want.periods {
					g := got.periods[i]
					assertHistoryEqual(t, []map[string]any{{"in": w.InputWH, "out": w.OutputWH, "solar": w.SolarWH, "ac": w.ACInputWH, "div": w.DivertedWH, "xfer": w.TransferWH, "n": w.Minutes, "ps": w.PeakSolarW, "po": w.PeakOutW}},
						[]map[string]any{{"in": g.InputWH, "out": g.OutputWH, "solar": g.SolarWH, "ac": g.ACInputWH, "div": g.DivertedWH, "xfer": g.TransferWH, "n": g.Minutes, "ps": g.PeakSolarW, "po": g.PeakOutW}})
				}
				for i, w := range want.high {
					if math.Abs(w-got.high[i]) > 1e-6 {
						t.Fatalf("high output %d: %v != %v", i, w, got.high[i])
					}
				}
				assertHistoryEqual(t, want.daily, got.daily)
				assertHistoryEqual(t, want.hourly, got.hourly)
			}

			before := read()
			if before.periods[0].SolarWH == 0 || before.high[0] == 0 {
				t.Fatal("empty fixture")
			}
			dry := opt
			dry.DryRun = true
			if _, err := s.ArchiveMonth(sn, from, to, dry); err != nil {
				t.Fatal(err)
			}
			if cutoff, _ := s.EnergyCutoff(sn); cutoff != 0 {
				t.Fatal("dry run moved the cutoff")
			}
			month, err := s.ArchiveMonth(sn, from, to, opt)
			if err != nil {
				t.Fatal(err)
			}
			if month.Days != 7 {
				t.Fatalf("days without readings must stay empty: %d", month.Days)
			}
			same(before, read())
			deleteDetail(t, s, sn, float64(to.Unix()))
			same(before, read())

			// A forced rebuild must not touch archived history.
			if err := s.Delete("settings", "energy_ready:"+sn); err != nil {
				t.Fatal(err)
			}
			finishEnergyBuild(t, s, sn)
			same(before, read())

			if _, err := s.ArchiveMonth(sn, from, to, opt); err == nil {
				t.Fatal("archived twice")
			}

			var day struct {
				Codes   string  `db:"error_codes"`
				MinTemp float64 `db:"min_battery_temp_c"`
				MaxTemp float64 `db:"max_battery_temp_c"`
			}
			at := float64(from.AddDate(0, 0, 4).Unix())
			if err := s.query(fmt.Sprintf(`SELECT error_codes,min_battery_temp_c,max_battery_temp_c FROM energy_daily WHERE day_start=%f AND has_battery_temp`, at)).One(&day); err != nil {
				t.Fatal(err)
			}
			if day.Codes != `["17"]` || day.MinTemp < 10 || day.MaxTemp > 20 || day.MinTemp >= day.MaxTemp {
				t.Fatalf("%+v", day)
			}
			var missing int
			if err := s.query(fmt.Sprintf(`SELECT count(*) FROM energy_daily WHERE day_start=%f AND NOT has_battery_temp AND error_codes='[]'`, float64(from.AddDate(0, 0, 5).Unix()))).Row(&missing); err != nil || missing != 1 {
				t.Fatal("unreported temperature must stay empty", missing, err)
			}
		})
	}
}

func TestArchivedMonthRejectsChanges(t *testing.T) {
	s, sn, loc := predictionStore(t), "a", archiveZone(t, "America/Chicago")
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, loc)
	to := from.AddDate(0, 1, 0)
	archiveFixture(t, s, sn, from, from.AddDate(0, 0, 1))
	archiveFixture(t, s, sn, to, to.AddDate(0, 0, 1))
	if _, err := s.ArchiveMonth(sn, from, to, ArchiveOptions{Loc: loc, HighOutputW: 1000}); err != nil {
		t.Fatal(err)
	}
	old, cutoff := float64(from.Unix())+60, float64(to.Unix())
	for _, table := range []string{"samples", "battery_packs"} {
		if err := s.Put(table, "late", sn, map[string]any{"ts": old}); !errors.Is(err, ErrEnergyArchived) {
			t.Fatal(table, err)
		}
	}
	if _, err := s.CorrectOutput(sn, cutoff-60, cutoff+60, 100); !errors.Is(err, ErrEnergyArchived) {
		t.Fatal(err)
	}
	if _, err := s.CorrectOutput(sn, cutoff, cutoff+60, 100); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("samples", "other", "b", map[string]any{"ts": old}); err != nil {
		t.Fatal("other devices keep their own cutoff", err)
	}
	// Charts reaching the archive use whole hours.
	if b, err := s.EnergyHistoryBucket(sn, cutoff-1, 1728); err != nil || b != 3600 {
		t.Fatal(b, err)
	}
	if b, err := s.EnergyHistoryBucket(sn, cutoff, 1728); err != nil || b != 1728 {
		t.Fatal(b, err)
	}
	// Full-charge evidence outlives the minutes.
	before, err := s.LastMainSOCAtLeast(sn, 0, 95)
	if err != nil || before == nil {
		t.Fatal(before, err)
	}
	if _, err := s.query(`DELETE FROM energy_minutes`).Execute(); err != nil {
		t.Fatal(err)
	}
	after, err := s.LastMainSOCAtLeast(sn, 0, 95)
	if err != nil || after == nil || *after >= cutoff {
		t.Fatal(after, err)
	}
}

func TestArchiveWaitsForMinutes(t *testing.T) {
	s, sn, loc := predictionStore(t), "a", archiveZone(t, "America/Chicago")
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, loc)
	to := from.AddDate(0, 1, 0)
	opt := ArchiveOptions{Loc: loc, HighOutputW: 1000}
	ts := float64(from.Unix()) + 60
	if err := s.Put("samples", "x", sn, map[string]any{"ts": ts, "bucket": ts, "output_wh": 5.0}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArchiveMonth(sn, from, to, opt); !errors.Is(err, ErrEnergyBuilding) {
		t.Fatal(err)
	}
	finishEnergyBuild(t, s, sn)
	finishPacks(t, s, sn)
	if err := s.Put("samples", "x", sn, map[string]any{"ts": ts, "bucket": ts, "output_wh": 6.0}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArchiveMonth(sn, from, to, opt); !errors.Is(err, ErrEnergyBuilding) {
		t.Fatal("pending change", err)
	}
	finishEnergyBuild(t, s, sn)

	// A failure inside the transaction leaves nothing behind.
	opt.BeforeCutoff = func(tx *Store, a, b float64) error { return errors.New("stop") }
	if _, err := s.ArchiveMonth(sn, from, to, opt); err == nil {
		t.Fatal("expected failure")
	}
	// A summary that doesn't match the minutes is rolled back.
	opt.BeforeCutoff = func(tx *Store, a, b float64) error {
		_, err := tx.query(`INSERT INTO energy_hours(device_sn,ts,output_wh) VALUES('a',{:ts},1)`).Bind(map[string]any{"ts": a + 7200}).Execute()
		return err
	}
	if _, err := s.ArchiveMonth(sn, from, to, opt); err == nil {
		t.Fatal("expected mismatch")
	}
	var rows int
	if err := s.query(`SELECT (SELECT count(*) FROM energy_hours)+(SELECT count(*) FROM energy_daily)`).Row(&rows); err != nil || rows != 0 {
		t.Fatal(rows, err)
	}
	if cutoff, _ := s.EnergyCutoff(sn); cutoff != 0 {
		t.Fatal(cutoff)
	}
	opt.BeforeCutoff = nil
	if _, err := s.ArchiveMonth(sn, from, to, opt); err != nil {
		t.Fatal(err)
	}
}

func TestNextArchiveMonth(t *testing.T) {
	s, sn, chicago := predictionStore(t), "a", archiveZone(t, "America/Chicago")
	if got := ArchiveLimit(time.Date(2027, 1, 1, 0, 0, 0, 0, chicago), chicago); got.Format("2006-01-02") != "2026-12-01" {
		t.Fatal(got)
	}
	if got := ArchiveLimit(time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC), chicago); got.Format("2006-01-02") != "2026-11-01" {
		t.Fatal("local month decides", got)
	}
	ts := float64(time.Date(2026, 10, 12, 0, 0, 0, 0, chicago).Unix())
	if err := s.Put("samples", "x", sn, map[string]any{"ts": ts, "bucket": ts, "output_wh": 5.0}); err != nil {
		t.Fatal(err)
	}
	finishEnergyBuild(t, s, sn)
	limit := time.Date(2026, 11, 1, 0, 0, 0, 0, chicago)
	from, to, ok, err := s.NextArchiveMonth(sn, 0, limit)
	if err != nil || !ok || from.Format("2006-01-02") != "2026-10-01" || !to.Equal(limit) {
		t.Fatal(from, to, ok, err)
	}
	if _, _, ok, _ := s.NextArchiveMonth(sn, float64(to.Unix()), limit); ok {
		t.Fatal("last month must stay detailed")
	}
	// After moving west, the next range still starts exactly at the cutoff.
	if err := s.Put("settings", energyCutoffKey(sn), sn, map[string]any{"until": float64(limit.Unix())}); err != nil {
		t.Fatal(err)
	}
	la := archiveZone(t, "America/Los_Angeles")
	from, to, ok, err = s.NextArchiveMonth(sn, 0, time.Date(2026, 12, 1, 0, 0, 0, 0, la))
	if err != nil || !ok || !from.Equal(limit) || to.Format("2006-01-02T15") != "2026-11-01T00" {
		t.Fatal(from, to, ok, err)
	}
}
