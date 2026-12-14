package store

import (
	"reflect"
	"testing"
)

// Reading raw readings a day at a time gives the same minutes as one read.
func TestEnergyMinutesFallbackMatchesOneRead(t *testing.T) {
	s := predictionStore(t)
	const sn = "siseli:fallback"
	start := 1794700800.0 + 80000 // a few hours before UTC midnight
	for i := 0; i < 3*24*12; i++ { // three days, every 5 minutes
		ts := start + float64(i)*300
		row := map[string]any{"ts": ts, "solar_input_w": float64(i % 400), "output_power_w": 150.0, "battery_percent": float64(40 + i%50), "energy_max_gap_s": 480.0}
		if i%3 == 0 {
			row["additional_solar_w"] = 50.0
		}
		if err := s.Put("samples", SampleKey(sn, ts), sn, row); err != nil {
			t.Fatal(err)
		}
	}
	now := start + 3*86400
	for _, since := range []float64{start + 1234, start + 86400 + 7} {
		want, err := s.EnergyMinutes(sn, since)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.EnergyMinutesFallback(sn, since, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) < 1000 || !reflect.DeepEqual(want, got) {
			t.Fatal("since", since, len(want), len(got))
		}
	}
	last, err := s.LastRawSOCAtLeast(sn, start, 89)
	// 40 + i%50 reaches 89 last at i = 849.
	if err != nil || last == nil || *last != start+849*300 {
		t.Fatal(last, err)
	}
}
