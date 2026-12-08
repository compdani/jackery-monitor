package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func fleetSerials(out map[string]any) map[string]bool {
	seen := map[string]bool{}
	cloud, _ := out["cloud"].(map[string]any)
	devices, _ := cloud["devices"].([]map[string]any)
	for _, d := range devices {
		seen[str(d, "device_sn")] = true
	}
	return seen
}

// The cached device rows behind status() must never serve a fleet that
// predates a devices write, and callers mutating rows must not leak into
// the cache.
func TestDeviceRowCacheInvalidatesOnWrite(t *testing.T) {
	s, _ := testServer(t)
	put := func(sn string) {
		t.Helper()
		if err := s.Store.Put("devices", sn, sn, map[string]any{"device": map[string]any{"device_sn": sn, "device_id": "id-" + sn}, "last_update_ts": 1.0}); err != nil {
			t.Fatal(err)
		}
	}
	put("SN-A")
	req := httptest.NewRequest("GET", "/api/status", nil)
	if got := fleetSerials(s.statusMap(req)); !got["SN-A"] || len(got) != 1 {
		t.Fatalf("first status fleet %v", got)
	}
	put("SN-B")
	if got := fleetSerials(s.statusMap(req)); !got["SN-A"] || !got["SN-B"] {
		t.Fatalf("status after write is stale: %v", got)
	}
	if err := s.Store.Delete("devices", "SN-A"); err != nil {
		t.Fatal(err)
	}
	if got := fleetSerials(s.statusMap(req)); got["SN-A"] || !got["SN-B"] {
		t.Fatalf("status after delete is stale: %v", got)
	}

	rows, err := s.deviceRows()
	if err != nil || len(rows) != 1 {
		t.Fatalf("rows %v %v", rows, err)
	}
	rows[0]["device"].(map[string]any)["device_sn"] = "MUTATED"
	again, _ := s.deviceRows()
	if str(again[0]["device"].(map[string]any), "device_sn") != "SN-B" {
		t.Fatalf("caller mutation leaked into the cache: %v", again)
	}
}

// viewedSerial must agree with the device status() reports.
func TestViewedSerialMatchesStatus(t *testing.T) {
	s, _ := testServer(t)
	s.live.snapshot = map[string]any{"device": map[string]any{"device_sn": "SN-LIVE", "device_id": "id-live"}, "cloud": map[string]any{}}
	for _, sn := range []string{"SN-A", "siseli:9"} {
		if err := s.Store.Put("devices", sn, sn, map[string]any{"device": map[string]any{"device_sn": sn, "device_id": "id-" + sn}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, view := range []string{"", "SN-A", "id-siseli:9", "unknown"} {
		req := httptest.NewRequest("GET", "/api/status?view_device_id="+view, nil)
		assertTypedStatus(t, s, req)
		d, _ := s.statusMap(req)["device"].(map[string]any)
		if got, want := s.viewedSerial(req), str(d, "device_sn"); got != want {
			t.Fatalf("view %q: viewedSerial %q, status %q", view, got, want)
		}
	}
}

// assertTypedStatus checks the typed StatusSnapshot boundary encodes exactly
// like the status pipeline's map for r, without falling back to the map.
func assertTypedStatus(t *testing.T, s *Server, r *http.Request) {
	t.Helper()
	before := statusFallbacks.Load()
	typed, err := json.Marshal(s.status(r))
	if err != nil {
		t.Fatal(err)
	}
	if statusFallbacks.Load() != before {
		t.Fatalf("StatusSnapshot fell back to the raw map: %s", typed)
	}
	raw, _ := json.Marshal(s.statusMap(r))
	var a, b map[string]any
	_ = json.Unmarshal(typed, &a)
	_ = json.Unmarshal(raw, &b)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("typed status differs from map:\ntyped %s\nmap   %s", typed, raw)
	}
}

func TestStatusSnapshotFallbackIsLossless(t *testing.T) {
	m := map[string]any{"connection_status": "connected", "surprise": 1.0}
	before := statusFallbacks.Load()
	snap, bad := newStatusSnapshot(m)
	got, _ := json.Marshal(snap)
	want, _ := json.Marshal(m)
	if string(got) != string(want) || statusFallbacks.Load() != before+1 || len(bad) != 1 || bad[0] != "surprise" {
		t.Fatalf("fallback %s != %s", got, want)
	}
}
