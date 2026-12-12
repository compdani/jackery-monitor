package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/compdani/jackery-monitor/internal/store"
)

// seedOutput writes aggregate minutes of constant output for sn over
// [from, from+minutes*60) and waits for the rollups.
func seedOutput(t *testing.T, s *Server, sn string, from float64, minutes int, outputW float64) {
	t.Helper()
	for i := 0; i < minutes; i++ {
		b := from + float64(i*60)
		if err := s.Store.Put("samples", store.SampleKey(sn, b), sn, map[string]any{"ts": b, "bucket": b, "output_wh": outputW / 60, "input_wh": 0.0, "solar_wh": 0.0, "ac_input_wh": 0.0, "_energy_kind": "aggregate"}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 2000; i++ {
		if err := s.Store.EnsureEnergyRollups(sn); !errors.Is(err, store.ErrEnergyBuilding) {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("rollups never finished")
}

func TestSplitChargeHasNoLossFactor(t *testing.T) {
	sp := splitCharge(10, 4, .23)
	if sp.SolarKWh != 4 || sp.WallKWh != 6 || sp.WallCost != 1.38 {
		t.Fatalf("%+v", sp)
	}
	if sp := splitCharge(5, 9, .23); sp.SolarKWh != 5 || sp.WallKWh != 0 {
		t.Fatalf("solar capped at the entered total: %+v", sp)
	}
}

func TestChargeEntriesSplitAndOverlap(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	_ = s.Store.Put("settings", "cost_plan", "", map[string]any{"type": "flat", "rate_per_kwh": .20, "currency": "USD"})
	start := float64(time.Now().Add(-48*time.Hour).Unix() / 3600 * 3600)
	// 2 hours at 1500 W = 3 kWh of Explorer output.
	seedOutput(t, s, "X", start, 120, 1500)
	body := fmt.Sprintf(`{"start_ts":%v,"end_ts":%v,"charged_kwh":5,"source_sn":"X","note":"test"}`, start, start+4*3600)
	v := contractJSON(t, h, "POST", "/api/tesla/charge_entries", body, token, 200)
	sp := v["entry"].(map[string]any)["split"].(map[string]any)
	if sp["charged_kwh"] != 5.0 || sp["from_solar_kwh"] != 3.0 || sp["from_wall_kwh"] != 2.0 || sp["wall_cost"] != 0.4 {
		t.Fatalf("split %v", sp)
	}
	// Overlapping entry for the same battery is rejected; another battery is fine.
	contractJSON(t, h, "POST", "/api/tesla/charge_entries", fmt.Sprintf(`{"start_ts":%v,"end_ts":%v,"charged_kwh":1,"source_sn":"X"}`, start+3600, start+7200), token, 409)
	contractJSON(t, h, "POST", "/api/tesla/charge_entries", fmt.Sprintf(`{"start_ts":%v,"end_ts":%v,"charged_kwh":1,"source_sn":"ecoflow:D"}`, start+3600, start+7200), token, 200)
	contractJSON(t, h, "POST", "/api/tesla/charge_entries", `{"start_ts":10,"end_ts":5,"charged_kwh":1,"source_sn":"X"}`, token, 400)
	list := contractJSON(t, h, "GET", "/api/tesla/charge_entries", "", token, 200)
	if n := len(list["entries"].([]any)); n != 2 {
		t.Fatalf("entries %d", n)
	}

	// A report over the first two hours prorates the 5 kWh entry to 2.5 kWh.
	rep := contractJSON(t, h, "POST", "/api/reports/generate", fmt.Sprintf(`{"from":%v,"to":%v,"devices":["X"],"sections":["tesla","energy"]}`, start, start+2*3600), token, 200)
	tot := rep["tesla"].(map[string]any)["totals"].(map[string]any)
	// X: 2.5 kWh (half of 5, prorated), all covered by its 3 kWh output.
	// D: its whole 1 kWh entry, with no recorded output, so all wall.
	if tot["charged_kwh"] != 3.5 || tot["from_solar_kwh"] != 2.5 || tot["from_wall_kwh"] != 1.0 {
		t.Fatalf("report totals %v", tot)
	}
	w := request(h, "POST", "/api/reports/generate?format=csv", fmt.Sprintf(`{"from":%v,"to":%v,"sections":["tesla"]}`, start, start+4*3600), token)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Content-Type"), "text/csv") || !strings.Contains(w.Body.String(), "from_wall_kwh") {
		t.Fatal(w.Code, w.Body.String())
	}
	contractJSON(t, h, "POST", "/api/reports/generate", `{"month":"bad"}`, token, 400)
}

func TestEnergyMonthsAreCalendarMonths(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	now := time.Now().In(s.energyLocation())
	cur, _ := monthBounds(now)
	prev := cur.AddDate(0, -1, 0)
	seedOutput(t, s, "M", float64(prev.Add(24*time.Hour).Unix()), 60, 600)
	v := contractJSON(t, h, "GET", "/api/energy/totals?device_sn=M&months=3", "", token, 200)
	months := v["months"].([]any)
	if len(months) != 3 {
		t.Fatalf("months %d", len(months))
	}
	m0, m1 := months[0].(map[string]any), months[1].(map[string]any)
	if m0["month"] != cur.Format("2006-01") || m0["partial"] != true || m1["month"] != prev.Format("2006-01") {
		t.Fatal(months)
	}
	if out := m1["output_wh"].(float64); out < 599 || out > 601 {
		t.Fatalf("previous month output %v", out)
	}
	// Without ?months the polled totals stay light.
	if v := contractJSON(t, h, "GET", "/api/energy/totals?device_sn=M", "", token, 200); v["months"] != nil {
		t.Fatal("months should be opt-in")
	}
}

func TestObservationStoresTransferNotSolar(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	jjn := "siseli:525039200608948225"
	contractJSON(t, h, "POST", "/api/automation/topology", `{"tesla_connection":"explorer","explorer_sn":"855125062501989","feeder_sn":"`+jjn+`"}`, token, 200)
	s.fleet.siseli.mu.Lock()
	s.fleet.siseli.loadIntent = map[string]loadIntent{jjn: {On: true, TS: time.Now()}}
	s.fleet.siseli.mu.Unlock()
	s.controllers.latest.put(jjn, map[string]any{"siseli_output_w": 1215.0, "output_power_w": 0.0, "battery_percent": 44.0})
	now := float64(time.Now().Unix())
	s.persistObservation(t.Context(), map[string]any{
		"device":         map[string]any{"device_sn": "855125062501989", "name": "Explorer 2000 Plus"},
		"telemetry":      map[string]any{"battery_percent": 60.0, "solar_input_w": 1182.0, "ac_input_w": 0.0, "input_power_w": 1182.0, "output_power_w": 1650.0},
		"last_update_ts": now,
	})
	rows, err := s.Store.List("samples", "855125062501989", 0, 0)
	if err != nil || len(rows) == 0 {
		t.Fatal(err, rows)
	}
	r := rows[len(rows)-1]
	if r["transfer_in_w"] != 1182.0 || r["solar_input_w"] != 0.0 || r["solar_w"] != 0.0 || r["input_power_w"] != 1182.0 {
		t.Fatalf("sample %v", r)
	}
}

func TestChargeEntryDetectsBatteryFromHistory(t *testing.T) {
	s, h := testServer(t)
	token := contractToken(t, h)
	for sn, name := range map[string]string{"X": "Explorer 2000 Plus", "ecoflow:D": "Delta", "siseli:J": "JJN"} {
		_ = s.Store.Put("devices", sn, sn, map[string]any{"device": map[string]any{"device_sn": sn, "name": name}})
	}
	start := float64(time.Now().Add(-48*time.Hour).Unix() / 3600 * 3600)
	seedOutputW := func(sn string, w float64) {
		for i := 0; i < 120; i++ {
			b := start + float64(i*60)
			_ = s.Store.Put("samples", store.SampleKey(sn, b), sn, map[string]any{"ts": b, "bucket": b, "output_wh": w / 60, "last_output_w": w, "_energy_kind": "aggregate"})
		}
		for i := 0; i < 2000; i++ {
			if err := s.Store.EnsureEnergyRollups(sn); !errors.Is(err, store.ErrEnergyBuilding) {
				break
			}
		}
	}
	seedOutputW("X", 1500)        // the car: 3 kWh
	seedOutputW("ecoflow:D", 300) // a fridge: below the threshold
	seedOutputW("siseli:J", 1500) // JJN feeding X: never counted
	body := fmt.Sprintf(`{"start_ts":%v,"end_ts":%v,"charged_kwh":4}`, start, start+3*3600)
	v := contractJSON(t, h, "POST", "/api/tesla/charge_entries", body, token, 200)
	e := v["entry"].(map[string]any)
	sp := e["split"].(map[string]any)
	if sp["source_output_kwh"] != 3.0 || sp["from_solar_kwh"] != 3.0 || sp["from_wall_kwh"] != 1.0 {
		t.Fatalf("split %v", sp)
	}
	det := e["detected"].([]any)
	if len(det) != 1 || det[0].(map[string]any)["device_sn"] != "X" {
		t.Fatalf("detected %v", det)
	}
	// A detected entry can't share time with any other entry.
	contractJSON(t, h, "POST", "/api/tesla/charge_entries", fmt.Sprintf(`{"start_ts":%v,"end_ts":%v,"charged_kwh":1,"source_sn":"ecoflow:D"}`, start+600, start+1200), token, 409)
	contractJSON(t, h, "POST", "/api/tesla/charge_detect", `{"min_w":200}`, token, 200)
	list := contractJSON(t, h, "GET", "/api/tesla/charge_entries", "", token, 200)
	if list["detect_min_w"] != 200.0 {
		t.Fatal(list)
	}
}
