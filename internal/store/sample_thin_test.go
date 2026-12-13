package store

import (
	"context"
	"fmt"
	"math"
	"testing"

	numutil "github.com/compdani/jackery-monitor/internal/num"
	"github.com/pocketbase/pocketbase/core"
)

// Readings every 5 s with a spike between kept readings, then an outage.
func thinFixture() []map[string]any {
	rows := []map[string]any{}
	start := 1794700800.0
	for i := 0; i < 720; i++ { // one hour
		w := 200.0
		if i%12 == 7 {
			w = 2000 // a 5 s spike inside every minute
		}
		rows = append(rows, map[string]any{"ts": start + float64(i)*5, "output_power_w": w, "solar_input_w": 100.0, "battery_percent": float64(50 + i/72)})
	}
	for i := 0; i < 120; i++ { // after a 20-minute outage
		rows = append(rows, map[string]any{"ts": start + 3600 + 1200 + float64(i)*5, "output_power_w": 500.0, "battery_percent": 60.0})
	}
	return rows
}

func TestSampleThinnerKeepsEnergyAndOutages(t *testing.T) {
	th := &SampleThinner{SN: "ecoflow:T", Interval: ThinInterval}
	kept := []map[string]any{}
	for _, r := range thinFixture() {
		kept = append(kept, th.Add(r)...)
	}
	if last := th.Flush(); last != nil {
		kept = append(kept, last)
	}
	if len(kept) < 65 || len(kept) > 75 {
		t.Fatal("kept", len(kept))
	}
	var energy, gaps float64
	for i := 1; i < len(kept); i++ {
		a, b := kept[i-1], kept[i]
		dt := numutil.FloatFrom(b, "ts") - numutil.FloatFrom(a, "ts")
		if dt <= 0 {
			t.Fatal("not increasing", i)
		}
		if dt > 300 {
			gaps++
			continue
		}
		energy += (numutil.FloatFrom(a, "output_power_w") + numutil.FloatFrom(b, "output_power_w")) / 2 * dt / 3600
	}
	// Exact: before the outage 719 intervals of 5 s, each spike adds two
	// half-intervals of 1800 W; after it 119 intervals at 500 W.
	exact := 719*5*200.0/3600 + 60*5*1800.0/3600 + 119*5*500.0/3600
	if gaps != 1 || math.Abs(energy-exact) > 5 {
		t.Fatal(gaps, energy, exact)
	}
	if kept[len(kept)-1]["battery_percent"] != 60.0 {
		t.Fatal(kept[len(kept)-1])
	}
}

// additional_solar_w is left out of a reading while it is 0, so the
// average treats a missing value as 0 rather than skipping it.
func TestSampleThinnerAveragesLinkedSolar(t *testing.T) {
	th := &SampleThinner{SN: "siseli:T", Interval: ThinInterval}
	kept := []map[string]any{}
	start := 1794700800.0
	for i := 0; i <= 720; i++ { // one hour, 5 s apart: 30 s at 120 W, 30 s missing
		row := map[string]any{"ts": start + float64(i)*5, "solar_input_w": 300.0}
		if i/6%2 == 0 {
			row["additional_solar_w"] = 120.0
		}
		kept = append(kept, th.Add(row)...)
	}
	if last := th.Flush(); last != nil {
		kept = append(kept, last)
	}
	var full, thin float64
	for i := 1; i <= 720; i++ {
		a, b := 0.0, 0.0
		if (i-1)/6%2 == 0 {
			a = 120
		}
		if i/6%2 == 0 {
			b = 120
		}
		full += (a + b) / 2 * 5 / 3600
	}
	for i := 1; i < len(kept); i++ {
		dt := numutil.FloatFrom(kept[i], "ts") - numutil.FloatFrom(kept[i-1], "ts")
		thin += (numutil.FloatFrom(kept[i-1], "additional_solar_w") + numutil.FloatFrom(kept[i], "additional_solar_w")) / 2 * dt / 3600
	}
	if len(kept) > 70 || math.Abs(thin-full) > 1.5 {
		t.Fatal(len(kept), thin, full)
	}
}

func TestThinSamplesDryRunThenApply(t *testing.T) {
	s := predictionStore(t)
	sn := "ecoflow:T"
	for i, r := range thinFixture() {
		if err := s.Put("samples", fmt.Sprintf("observation:%d", i), sn, r); err != nil {
			t.Fatal(err)
		}
	}
	// A Jackery and an imported minute are never touched.
	if err := s.Put("samples", "jk", "SN1", map[string]any{"ts": 1794700800.0, "output_power_w": 1.0}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put("samples", "imported", sn, map[string]any{"ts": 1794690000.0, "bucket": 1794690000.0, "output_wh": 9.0}); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		_ = s.App.DB().NewQuery("SELECT count(*) FROM samples").Row(&n)
		return n
	}
	total := count()
	var months []ThinnedMonth
	opt := ThinOptions{Until: 1794700800 + 86400*2, Progress: func(m ThinnedMonth) { months = append(months, m) }}
	if err := s.ThinSamples(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	if count() != total || len(months) != 1 || months[0].Before != 840 || months[0].After >= 100 || months[0].Skipped != 0 {
		t.Fatal(count(), total, months)
	}
	totals := func() map[string]float64 {
		m, _ := s.energyMinutesRange(sn, 1794700800-86400, 1794700800+86400)
		return dayTotals(m)
	}
	// A dry run only reads, so it works while another writer holds the lock.
	if err := s.App.RunInTransaction(func(app core.App) error {
		if _, err := app.DB().NewQuery("UPDATE samples SET ts=ts WHERE id=''").Execute(); err != nil {
			return err
		}
		months = nil
		return s.ThinSamples(context.Background(), opt)
	}); err != nil || len(months) != 1 {
		t.Fatal(err, months)
	}
	before := totals()
	opt.Apply, months = true, nil
	if err := s.ThinSamples(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	if count() != total-840+months[0].After {
		t.Fatal(count(), months)
	}
	after := totals()
	if math.Abs(after["output_wh"]-before["output_wh"]) > 5 || after["output_wh"] < 9 {
		t.Fatal(before, after)
	}
	// Running again finds nothing more to remove.
	months = nil
	if err := s.ThinSamples(context.Background(), opt); err != nil || months[0].Before != months[0].After {
		t.Fatal(err, months)
	}
}
