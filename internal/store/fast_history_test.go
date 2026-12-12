package store

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	num "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/dbx"
)

func assertHistoryEqual(t *testing.T, want, got []map[string]any) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("rows: want %d got %d", len(want), len(got))
	}
	for i, row := range want {
		if len(row) != len(got[i]) {
			t.Fatalf("fields: %v %v", row, got[i])
		}
		for k, v := range row {
			w := got[i][k]
			if v == nil || w == nil {
				if v != w {
					t.Fatalf("row %d %s: %v != %v", i, k, v, w)
				}
				continue
			}
			if math.Abs(num.FloatValue(v)-num.FloatValue(w)) > 1e-7 {
				t.Fatalf("row %d %s: %v != %v", i, k, v, w)
			}
		}
	}
}
func TestSQLHistoryParityMixedSources(t *testing.T) {
	s := predictionStore(t)
	// UTC midnight, leap-day/year boundaries, both DST changes and half-hour
	// local offsets all use the same integer timestamp bucket convention.
	for _, stamp := range []string{"2024-02-29T23:45:00Z", "2025-12-31T23:45:00Z", "2026-03-08T01:45:00-06:00", "2026-11-01T01:45:00-05:00", "2026-09-01T23:45:00+05:30"} {
		startTime, err := time.Parse(time.RFC3339, stamp)
		if err != nil {
			t.Fatal(err)
		}
		start := float64(startTime.Unix())
		sn := stamp
		fixtures := []map[string]any{
			{"ts": start + 7, "input_power_w": 360.0, "output_power_w": 90.0, "solar_input_w": 250.0, "battery_percent": 51.0},
			{"ts": start + 137, "input_power_w": 300.0, "output_power_w": 120.0, "solar_input_w": 280.0},
			{"ts": start + 600, "input_power_w": 0.0, "battery_percent": 48.0},
			{"ts": start + 900, "bucket": start + 900, "input_wh": 8.0, "output_wh": 2.0, "solar_wh": 4.0, "ac_input_wh": 4.0, "solar_charge_diverted_wh": 3.0, "last_input_w": 480.0, "system_soc": 56.0},
			{"ts": start + 1200, "_energy_kind": "aggregate", "bucket": start + 1200, "output_wh": 6.0, "last_output_w": 360.0},
			{"ts": start + 1800, "_energy_kind": "portal_solar", "interval_s": 1800.0, "solar_wh": 60.0},
			{"ts": start + 10800, "input_power_w": 200.0, "output_power_w": 50.0, "battery_percent": 36.0},
			{"ts": start + 10850, "input_power_w": 180.0, "battery_percent": 35.0},
		}
		for i, p := range fixtures {
			if err := s.Put("samples", fmt.Sprintf("%s:%d", sn, i), sn, p); err != nil {
				t.Fatal(err)
			}
		}
		check := func() {
			t.Helper()
			finishEnergyBuild(t, s, sn)
			for _, since := range []float64{start - 60, start + 53, start + 947, start + 1837} {
				raw, err := s.EnergyMinutes(sn, since)
				if err != nil {
					t.Fatal(err)
				}
				for _, bucket := range []int{60, 600, 900, 1800, 3600, 4204} {
					got, err := s.EnergyHistoryFromRollups(sn, since, bucket)
					if err != nil {
						t.Fatal(err)
					}
					assertHistoryEqual(t, EnergyHistory(raw, since, bucket), got)
				}
			}
		}
		check()
		if _, err := s.CorrectOutput(sn, start+900, start+10800, 175); err != nil {
			t.Fatal(err)
		}
		check()
	}
}
func TestDirtyMultiDayHistoryReportsBuilding(t *testing.T) {
	s := predictionStore(t)
	sn := "dirty"
	start := 1794700800.0
	for i := 0; i < 3; i++ {
		ts := start + float64(i)*86400
		if err := s.Put("samples", fmt.Sprint(i), sn, map[string]any{"ts": ts, "bucket": ts, "input_wh": 1.0}); err != nil {
			t.Fatal(err)
		}
	}
	finishEnergyBuild(t, s, sn)
	for i := 0; i < 3; i++ {
		ts := start + float64(i)*86400
		if err := s.Put("samples", fmt.Sprint(i), sn, map[string]any{"ts": ts, "bucket": ts, "input_wh": 2.0}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.EnergyHistoryFromRollups(sn, start, 900); !errors.Is(err, ErrEnergyBuilding) {
		t.Fatal(err)
	}
	finishEnergyBuild(t, s, sn)
	raw, _ := s.EnergyMinutes(sn, start)
	got, err := s.EnergyHistoryFromRollups(sn, start, 900)
	if err != nil {
		t.Fatal(err)
	}
	assertHistoryEqual(t, EnergyHistory(raw, start, 900), got)
}
func finishPacks(t *testing.T, s *Store, sn string) {
	t.Helper()
	for i := 0; i < 10000; i++ {
		err := s.EnsurePackMinutes(sn)
		if err == nil {
			return
		}
		if !errors.Is(err, ErrEnergyBuilding) {
			t.Fatal(err)
		}
	}
	t.Fatal("pack backfill did not finish")
}
func TestPackMinutesBackfillResumeLegacyAndLiveWrites(t *testing.T) {
	s := predictionStore(t)
	sn := "packs"
	start := 1794700800.0
	// Bypass the maintained writer to represent a pre-migration database.
	_, err := s.App.DB().NewQuery(`INSERT INTO battery_packs(id,key,device_sn,ts,payload) VALUES
 ('legacy000000001','old:a',{:sn},{:start},json_object('ts',{:start},'packs',json_array(json_object('rb',20,'pack_sn','a')))),
 ('legacy000000002','old:b',{:sn},{:start},json_object('ts',{:start},'packs',json_array(json_object('rb',80,'pack_sn','b'),json_object('pack_sn','missing')))),
 ('legacy000000003','old:last',{:sn},{:end},json_object('ts',{:end},'packs',json_array(json_object('rb',70))))`).Bind(dbx.Params{"sn": sn, "start": start + 10, "end": start + 2*86400 + 10}).Execute()
	if err != nil {
		t.Fatal(err)
	}
	history := func() []map[string]any {
		return []map[string]any{{"ts": start, "battery_pct": 40.0}, {"ts": start + 1800, "battery_pct": 50.0}, {"ts": start + 3600, "battery_pct": 50.0}, {"ts": start + 2*86400, "battery_pct": 90.0}, {"ts": start + 2*86400 + 60, "battery_pct": nil}}
	}
	before := history()
	if err := s.DecorateHistorySOC(sn, before, 2000, 1000); err != nil {
		t.Fatal(err)
	}
	if before[0]["system_soc"] != 45.0 || before[2]["system_soc"] != nil {
		t.Fatal(before)
	}
	if err := s.EnsurePackMinutes(sn); !errors.Is(err, ErrEnergyBuilding) {
		t.Fatal(err)
	}
	during := history()
	if err := s.DecorateHistorySOC(sn, during, 2000, 1000); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, during) {
		t.Fatal("partial backfill changed weighting", before, during)
	}
	progress, _ := s.Get("settings", "pack_ready:"+sn)
	if num.FloatFrom(progress, "cursor") != start+21600 {
		t.Fatal(progress)
	}
	// Change an already-backfilled minute, repeat that import, and add a newer
	// snapshot in a not-yet-backfilled minute. The last timestamp wins, even
	// when an older snapshot is subsequently imported.
	write := func(key string, ts float64, items []any) {
		t.Helper()
		if err := s.Put("battery_packs", key, sn, map[string]any{"ts": ts, "packs": items}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2; i++ {
		write("old:a", start+10, []any{map[string]any{"rb": 40.0, "pack_sn": "a"}})
	}
	write("live", start+2*86400+50, []any{map[string]any{"rb": 60.0}, map[string]any{"rb": 80.0}})
	write("older", start+2*86400+20, []any{map[string]any{"rb": 0.0}})
	restarted := &Store{App: s.App}
	finishPacks(t, restarted, sn)
	after := history()
	if err := s.DecorateHistorySOC(sn, after, 2000, 1000); err != nil {
		t.Fatal(err)
	}
	if after[0]["system_soc"] != 50.0 || after[3]["system_soc"] != 80.0 || after[4]["system_soc"] != nil {
		t.Fatal(after)
	}
	count, err := s.LatestPackCount(sn)
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
	// Latest legacy snapshots merge every row, including packs with missing rb.
	write("new:a", start+3*86400, []any{map[string]any{"rb": 10.0}})
	write("new:b", start+3*86400, []any{map[string]any{"rb": 90.0}})
	latest, err := s.LatestPackSnapshot(sn)
	if err != nil || len(latest["packs"].([]any)) != 2 {
		t.Fatal(latest, err)
	}
	// Completed materialization and the raw fallback agree on equivalent
	// snapshots, including nearest-time ties, missing SOC and clamping.
	targets := []map[string]any{{"ts": start + 3*86400, "battery_pct": 200.0}, {"ts": start + 3*86400 - 1801, "battery_pct": -100.0}, {"ts": start + 3*86400 + 1800, "battery_pct": 30.0}}
	if err := s.DecorateHistorySOC(sn, targets, 2000, 1000); err != nil {
		t.Fatal(err)
	}
	if targets[0]["system_soc"] != 100.0 || targets[1]["system_soc"] != nil || targets[2]["system_soc"] != 40.0 {
		t.Fatal(targets)
	}
}
func TestPackWeightingParityAndReimport(t *testing.T) {
	s := predictionStore(t)
	sn := "parity"
	start := 1794700800.0
	for i := 0; i < 12; i++ {
		ts := start + float64(i)*600
		for pack := 0; pack < 5; pack++ {
			p := map[string]any{"ts": ts, "packs": []any{map[string]any{"rb": float64(i*10 + pack)}}}
			key := fmt.Sprintf("%d:%d", i, pack)
			for n := 0; n < 2; n++ {
				if err := s.Put("battery_packs", key, sn, p); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	history := func() []map[string]any {
		out := []map[string]any{}
		for i := -1; i < 14; i++ {
			out = append(out, map[string]any{"ts": start + float64(i)*600 + 300, "battery_pct": float64(i * 10)})
		}
		out = append(out, map[string]any{"ts": start, "battery_pct": nil})
		return out
	}
	raw := history()
	if err := s.DecorateHistorySOC(sn, raw, 2000, 1000); err != nil {
		t.Fatal(err)
	}
	finishPacks(t, s, sn)
	fast := history()
	if err := s.DecorateHistorySOCMulti(sn, [][]map[string]any{fast[:5], fast[5:]}, 2000, 1000); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(raw, fast) {
		t.Fatal(raw, fast)
	}
}

// Logged timing, without a flaky wall-clock assertion in the normal suite.
func TestThirtyDayHistoryFivePacksTiming(t *testing.T) {
	if testing.Short() {
		t.Skip("30-day timing fixture")
	}
	s := predictionStore(t)
	sn := "thirty"
	start := 1792108800.0
	_, err := s.App.DB().NewQuery(`WITH RECURSIVE n(x) AS (VALUES(0) UNION ALL SELECT x+1 FROM n WHERE x<259200)
 INSERT INTO samples(id,key,device_sn,ts,payload)
 SELECT printf('%015d',x),printf('sample:%d',x),{:sn},{:start}+x*10,json_object('ts',{:start}+x*10,'input_power_w',360,'output_power_w',120,'solar_input_w',300,'battery_percent',49) FROM n`).Bind(dbx.Params{"sn": sn, "start": start}).Execute()
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.App.DB().NewQuery(`WITH RECURSIVE n(x) AS (VALUES(0) UNION ALL SELECT x+1 FROM n WHERE x<43199)
 INSERT INTO battery_packs(id,key,device_sn,ts,payload)
 SELECT printf('%015d',x),printf('pack:%d',x),{:sn},{:start}+x*60,json_object('ts',{:start}+x*60,'packs',json_array(json_object('rb',45),json_object('rb',46),json_object('rb',47),json_object('rb',48),json_object('rb',49))) FROM n`).Bind(dbx.Params{"sn": sn, "start": start}).Execute()
	if err != nil {
		t.Fatal(err)
	}
	finishEnergyBuild(t, s, sn)
	finishPacks(t, s, sn)
	for i := 0; i < 3; i++ {
		began := time.Now()
		history, err := s.EnergyHistoryFromRollups(sn, start, 1800)
		if err != nil {
			t.Fatal(err)
		}
		queryTime := time.Since(began)
		if err := s.DecorateHistorySOC(sn, history, 2042, 2042); err != nil {
			t.Fatal(err)
		}
		t.Logf("30d / 259201 ten-second readings / 5 packs: SQL %s, with pack weighting %s (%d points)", queryTime, time.Since(began), len(history))
	}
}
