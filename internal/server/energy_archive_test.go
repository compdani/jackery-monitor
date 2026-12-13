package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/compdani/jackery-monitor/internal/store"
)

// archiveServer has October and November 2026 minutes for one battery.
func archiveServer(t *testing.T) (*Server, time.Time) {
	t.Helper()
	s, _ := testServer(t)
	if err := s.Store.SaveSecret(s.Key, "location", map[string]any{"timezone": "America/Chicago"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put("devices", "SN1", "SN1", map[string]any{"device": map[string]any{"device_sn": "SN1", "name": "Delta"}}); err != nil {
		t.Fatal(err)
	}
	november := time.Date(2026, 11, 1, 0, 0, 0, 0, s.energyLocation())
	// Two hours either side of the cutoff, alternating car charging and house load.
	for i := -120; i < 120; i++ {
		ts := float64(november.Unix() + int64(i)*60)
		w := 300.0
		if i%3 != 0 {
			w = 1440
		}
		row := map[string]any{"ts": ts, "bucket": ts, "output_wh": w / 60, "last_output_w": w, "last_battery_pct": 60.0, "battery_pct": 60.0}
		if err := s.Store.Put("samples", store.SampleKey("SN1", ts), "SN1", row); err != nil {
			t.Fatal(err)
		}
	}
	for s.Store.EnsureEnergyRollups("SN1") != nil || s.Store.EnsurePackMinutes("SN1") != nil {
	}
	return s, november
}

func archiveAll(t *testing.T, s *Server) []store.ArchivedMonth {
	t.Helper()
	months := []store.ArchivedMonth{}
	err := s.ArchiveEnergy(context.Background(), time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC), ArchiveRun{Apply: true, Progress: func(m store.ArchivedMonth) { months = append(months, m) }})
	if err != nil {
		t.Fatal(err)
	}
	return months
}

func TestArchiveKeepsTeslaChargeLog(t *testing.T) {
	s, november := archiveServer(t)
	mid := float64(november.Unix())
	entries := []chargeEntry{
		// Both start mid-hour and cross the cutoff.
		{ID: "detected", StartTS: mid - 5*1000, EndTS: mid + 5000, ChargedKWh: 4},
		{ID: "known", StartTS: mid - 100*60 + 7, EndTS: mid - 600, ChargedKWh: 2, SourceSN: "SN1"},
	}
	for _, e := range entries {
		m, _ := toMap(e)
		m["ts"] = e.StartTS
		if err := s.Store.Put(chargeEntries, e.ID, e.SourceSN, m); err != nil {
			t.Fatal(err)
		}
	}
	read := func() map[string]any {
		t.Helper()
		list, err := s.loadChargeEntries()
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]any{}
		// Everything, then October alone as a monthly report asks for it.
		for name, p := range map[string][2]float64{"all": {0, 1e12}, "october": {mid - 31*86400, mid}} {
			total, rows, err := s.chargeOverPeriod(list, p[0], p[1])
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal([]any{total, rows})
			out[name] = string(raw)
		}
		return out
	}
	before := read()
	if months := archiveAll(t, s); len(months) != 1 || months[0].Month != "2026-10" {
		t.Fatal(months)
	}
	if _, err := s.Store.App.DB().NewQuery(fmt.Sprintf(`DELETE FROM energy_minutes WHERE ts<%f`, mid)).Execute(); err != nil {
		t.Fatal(err)
	}
	if after := read(); !reflect.DeepEqual(before, after) {
		t.Fatalf("split changed:\n%v\n%v", before, after)
	}

	// Editing the kWh keeps the saved output, and a request can't supply its own.
	save := func(body map[string]any) chargeEntry {
		t.Helper()
		w := httptest.NewRecorder()
		s.teslaSaveChargeEntry(w, body)
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		list, _ := s.loadChargeEntries()
		for _, e := range list {
			if e.ID == "known" {
				return e
			}
		}
		t.Fatal("entry lost")
		return chargeEntry{}
	}
	if err := s.Store.Delete(chargeEntries, "detected"); err != nil { // overlaps
		t.Fatal(err)
	}
	known := entries[1]
	body, _ := toMap(known)
	body["charged_kwh"] = 3.0
	body["archived"] = []any{map[string]any{"device_sn": "SN1", "from": known.StartTS, "to": known.EndTS, "output_wh": 9e9}}
	if e := save(body); e.ChargedKWh != 3 || len(e.Archived) != 1 || e.Archived[0].OutputWH > 1e5 {
		t.Fatalf("%+v", e)
	}
	// New dates drop it and fall back to archived hours.
	body["start_ts"] = known.StartTS + 60
	if e := save(body); len(e.Archived) != 0 {
		t.Fatalf("%+v", e)
	}
}

func TestArchiveKeepsSunriseResults(t *testing.T) {
	s, november := archiveServer(t)
	sunrise := float64(november.Unix()) - 3600
	if err := s.Store.Put("automation_decisions", "d1", "SN1", map[string]any{"ts": sunrise - 7200, "decided_at": sunrise - 7200, "controller": "smart_charge", "sunrise_ts": sunrise, "target_sunrise_soc_pct": 50.0}); err != nil {
		t.Fatal(err)
	}
	archiveAll(t, s)
	if _, err := s.Store.App.DB().NewQuery(`DELETE FROM samples`).Execute(); err != nil {
		t.Fatal(err)
	}
	d, err := s.Store.Get("automation_decisions", "d1")
	if err != nil {
		t.Fatal(err)
	}
	for _, capacity := range []float64{0, 5000} {
		if v, err := s.sunriseSOC("SN1", d, capacity, capacity); err != nil || v == nil || *v != 60 {
			t.Fatal(v, err)
		}
	}
}

func TestArchiveNeedsTimezone(t *testing.T) {
	s, _ := archiveServer(t)
	if err := s.Store.Delete("credentials", "location"); err != nil {
		t.Fatal(err)
	}
	if err := s.ArchiveEnergy(context.Background(), time.Now(), ArchiveRun{Apply: true}); err == nil {
		t.Fatal("archived in UTC without a configured timezone")
	}
	if cutoff, _ := s.Store.EnergyCutoff("SN1"); cutoff != 0 {
		t.Fatal(cutoff)
	}
}
