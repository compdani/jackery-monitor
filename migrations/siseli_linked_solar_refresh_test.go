package migrations_test

import (
	"errors"
	"math"
	"testing"

	"github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/compdani/jackery-monitor/migrations"
	"github.com/pocketbase/pocketbase"
)

func lifetimeSolar(t *testing.T, st *store.Store, sn string, now float64) float64 {
	t.Helper()
	for {
		rows, err := st.EnergySummary(sn, 0, 0)
		if errors.Is(err, store.ErrEnergyBuilding) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		return num.FloatFrom(store.EnergyTotals(rows, now, 0)["lifetime"].(map[string]any), "solar_wh")
	}
}

// After the first fix deleted the ready marker mid-rebuild, the refresh
// restores it (reads use the existing minutes, never "building") and then
// rebuilds day by day in the background.
func TestScheduleEnergyRefreshKeepsReadsServed(t *testing.T) {
	app := pocketbase.NewWithConfig(pocketbase.Config{DefaultDataDir: t.TempDir()})
	if err := app.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { app.ResetBootstrapState() })
	if err := app.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	st := &store.Store{App: app}
	const sn = "siseli:1"
	start := 1794700800.0 // UTC midnight
	for day := 0.0; day < 2; day++ {
		base := start + day*86400 + 43200
		for i := 0; i <= 30; i++ {
			ts := base + float64(i)*60
			if err := st.Put("samples", store.SampleKey(sn, ts), sn, map[string]any{"ts": ts, "solar_input_w": 300.0, "additional_solar_w": 120.0}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.Put("samples", store.SampleKey(sn, base)+":portal", sn, map[string]any{"ts": base, "interval_s": 1800.0, "solar_wh": 100.0, "_energy_kind": "portal_solar"}); err != nil {
			t.Fatal(err)
		}
	}
	now := start + 2*86400
	want := 2 * (100 + 60.0) // portal + 120 W for half an hour, each day
	if got := lifetimeSolar(t, st, sn, now); math.Abs(got-want) > 1e-6 {
		t.Fatal("built", got)
	}
	// The state the first fix left: stale minutes, no ready marker.
	if _, err := app.DB().NewQuery("UPDATE energy_minutes SET solar_wh=0").Execute(); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB().NewQuery("DELETE FROM settings WHERE key LIKE 'energy_ready:%'").Execute(); err != nil {
		t.Fatal(err)
	}
	if err := migrations.ScheduleEnergyRefresh(app, "siseli:", now); err != nil {
		t.Fatal(err)
	}
	if _, err := st.EnergySummary(sn, 0, 0); err != nil {
		t.Fatal("reads must not wait for the refresh:", err)
	}
	if got := lifetimeSolar(t, st, sn, now); got != 0 {
		t.Fatal("refresh ran early", got)
	}
	passes := 0
	for {
		more, err := st.RefreshEnergyRollups(sn)
		if err != nil {
			t.Fatal(err)
		}
		passes++
		if !more {
			break
		}
	}
	if passes != 2 {
		t.Fatal("one day per pass, got", passes)
	}
	if got := lifetimeSolar(t, st, sn, now); math.Abs(got-want) > 1e-6 {
		t.Fatal("refreshed", got)
	}
	if more, err := st.RefreshEnergyRollups(sn); more || err != nil {
		t.Fatal("marker should be gone", more, err)
	}
}
