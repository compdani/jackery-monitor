package server

import (
	"context"
	"testing"
)

func TestHighRateDevicesStoreAboutOneReadingAMinute(t *testing.T) {
	s, _ := testServer(t)
	start := 1794700800.0
	for i := 0; i < 120; i++ { // ten minutes at 5 s
		ts := start + float64(i)*5
		tele := map[string]any{"output_power_w": 300.0, "input_power_w": 0.0, "battery_percent": 50.0}
		s.recordFleet(context.Background(), map[string]any{"device_sn": "ecoflow:T", "source": "ecoflow"}, tele, ts)
		s.recordFleet(context.Background(), map[string]any{"device_sn": "SN1", "source": "jackery"}, tele, ts)
	}
	count := func(sn string) (n int) {
		_ = s.Store.App.DB().NewQuery("SELECT count(*) FROM samples WHERE device_sn={:sn}").Bind(map[string]any{"sn": sn}).Row(&n)
		return n
	}
	if n := count("ecoflow:T"); n < 9 || n > 11 {
		t.Fatal("ecoflow kept", n)
	}
	if n := count("SN1"); n != 120 {
		t.Fatal("jackery kept", n)
	}
}
