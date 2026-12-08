package automation

import (
	"encoding/json"
	"reflect"
	"testing"
)

// SolarSettings must be an exact typed view of NormalizeSolar: same map and
// same JSON, so typed server code never changes the stored or wire shape.
func TestSolarSettingsMatchesNormalizeSolar(t *testing.T) {
	for _, raw := range []map[string]any{
		nil,
		{},
		{"mode": "active", "kasa_device_host": "10.0.0.5", "car_load_w": 2000.0, "comfort_low_pct": 40.0, "comfort_high_pct": 80.0},
		{"mode": "TEST", "kasa_device_host": "", "min_hold_s": "45", "balance_every_days": 0.0},
		{"mode": "bogus", "comfort_low_pct": 90.0, "comfort_high_pct": 60.0, "max_system_load_w": 1e9},
	} {
		want := NormalizeSolar(raw)
		got := NormalizeSolarSettings(raw)
		if !reflect.DeepEqual(got.Map(), want) {
			t.Fatalf("Map() %v != NormalizeSolar %v", got.Map(), want)
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(want)
		var ma, mb map[string]any
		_ = json.Unmarshal(a, &ma)
		_ = json.Unmarshal(b, &mb)
		if !reflect.DeepEqual(ma, mb) {
			t.Fatalf("JSON differs:\n%s\n%s", a, b)
		}
	}
}
