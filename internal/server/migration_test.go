package server

import (
	"encoding/json"
	"github.com/compdani/jackery-monitor/internal/siseli"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestViewReferenceFallbackAndIsolation(t *testing.T) {
	s, _ := testServer(t)
	s.live.snapshot = map[string]any{"device": map[string]any{"device_id": "id-A", "device_sn": "SN-A"}, "telemetry": map[string]any{"battery_percent": 80.}, "cloud": map[string]any{"selected_device_id": "id-A"}}
	if e := s.Store.Put("devices", "SN-B", "SN-B", map[string]any{"device": map[string]any{"device_id": "id-B", "device_sn": "SN-B", "model_code": 22.}, "telemetry": map[string]any{"battery_percent": 42., "output_power_w": 75.}, "last_update_ts": 1700000000.}); e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		View, SN string
		SOC      float64
	}{{"", "SN-A", 80}, {"unknown", "SN-A", 80}, {"id-A", "SN-A", 80}, {"id-B", "SN-B", 42}, {"SN-B", "SN-B", 42}} {
		out := s.statusMap(httptest.NewRequest("GET", "/api/status?view_device_id="+c.View, nil))
		assertTypedStatus(t, s, httptest.NewRequest("GET", "/api/status?view_device_id="+c.View, nil))
		if out["device"].(map[string]any)["device_sn"] != c.SN || out["telemetry"].(map[string]any)["battery_percent"] != c.SOC {
			t.Fatal(c, out)
		}
	}
	if s.live.snapshot["cloud"].(map[string]any)["selected_device_id"] != "id-A" {
		t.Fatal("view changed active device")
	}
}
func TestMigrationSecretEndpoints(t *testing.T) {
	s, h := testServer(t)
	w := request(h, "POST", "/api/auth/setup", `{"username":"admin","password":"secret-pass"}`, "")
	var setup map[string]any
	json.Unmarshal(w.Body.Bytes(), &setup)
	token := setup["token"].(string)
	status := 200
	s.ai.HTTP = &http.Client{Transport: narrationTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{"content":[{"type":"text","text":"o"}],"choices":[{"message":{"content":"o"}}]}`))}, nil
	})}
	for _, provider := range []string{"openai", "anthropic"} {
		path := "/api/" + provider + "/key"
		prefix := map[string]string{"openai": "sk-", "anthropic": "sk-ant-"}[provider]
		// Keys are validated (prefix, then a one-token call) before saving.
		if w = request(h, "POST", path, `{"api_key":"SENSITIVE"}`, token); w.Code != 400 {
			t.Fatal(w.Code, w.Body.String())
		}
		status = 401
		if w = request(h, "POST", path, `{"api_key":"`+prefix+`SENSITIVE"}`, token); w.Code != 400 || !strings.Contains(w.Body.String(), "key validation failed") {
			t.Fatal(w.Code, w.Body.String())
		}
		status = 200
		if w = request(h, "POST", path, `{"api_key":"`+prefix+`SENSITIVE"}`, token); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		w = request(h, "GET", path, "", token)
		if w.Code != 200 || strings.Contains(w.Body.String(), "SENSITIVE") {
			t.Fatal(w.Body.String())
		}
		m, e := s.Store.Get("credentials", provider)
		if e != nil {
			t.Fatal(e)
		}
		b, _ := json.Marshal(m)
		if strings.Contains(string(b), "SENSITIVE") {
			t.Fatal("unencrypted key")
		}
		if w = request(h, "DELETE", path, "", token); w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
}

func TestAssistantTurnPersistsHistory(t *testing.T) {
	s, h := testServer(t)
	w := request(h, "POST", "/api/auth/setup", `{"username":"admin","password":"secret-pass"}`, "")
	var setup map[string]any
	json.Unmarshal(w.Body.Bytes(), &setup)
	token := setup["token"].(string)
	calls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]any
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		want := 2
		if calls == 2 {
			want = 4
		}
		if len(body["messages"].([]any)) != want {
			t.Error(body)
		}
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("missing key")
		}
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Battery is at 42%."}}]}`))
	}))
	defer provider.Close()
	if e := s.Store.SaveSecret(s.Key, "openai", map[string]any{"api_key": "fixture-key"}); e != nil {
		t.Fatal(e)
	}
	s.Store.Put("settings", "ai_provider", "", map[string]any{"provider": "openai"})
	s.Store.Put("settings", "anthropic_prefs", "", map[string]any{"openai_base_url": provider.URL, "openai_model": "fixture"})
	s.Store.Put("conversations", "chat", "", map[string]any{"id": "chat"})
	for i := 0; i < 2; i++ {
		w = request(h, "POST", "/api/assistant/chat", `{"conversation_id":"chat","message":"SOC?"}`, token)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "42%") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	rows, e := s.Store.List("messages", "chat", 0, 100)
	if e != nil || len(rows) != 4 {
		t.Fatal(rows, e)
	}
}

func TestViewedCloudHealthIndependentOfCloudSnapshot(t *testing.T) {
	s, _ := testServer(t)
	s.live.snapshot = map[string]any{"connection_status": "disconnected", "connection_error": "cloud unavailable"}
	for _, fresh := range []bool{true, false} {
		ts := float64(time.Now().Unix())
		if !fresh {
			ts -= 3600
		}
		err := s.Store.Put("devices", "siseli:99", "siseli:99", map[string]any{"device": map[string]any{"device_id": "siseli:99", "device_sn": "siseli:99", "source": "siseli"}, "last_update_ts": ts})
		if err != nil {
			t.Fatal(err)
		}
		out := s.statusMap(httptest.NewRequest("GET", "/api/status?view_device_id=siseli:99", nil))
		assertTypedStatus(t, s, httptest.NewRequest("GET", "/api/status?view_device_id=siseli:99", nil))
		want := "disconnected"
		if fresh {
			want = "connected"
		}
		if out["connection_status"] != want || out["connection_error"] != nil || out["source"] != "siseli" {
			t.Fatal(out)
		}
	}
}

func TestStoredFleetAndLiveHistoryAvailableBeforeCloudPoll(t *testing.T) {
	s, _ := testServer(t)
	now := float64(time.Now().Unix())
	for _, sn := range []string{"siseli:99", "ecoflow:88"} {
		if err := s.Store.Put("devices", sn, sn, map[string]any{"device": map[string]any{"device_sn": sn, "device_id": sn}, "telemetry": map[string]any{"battery_percent": 49.0}, "last_update_ts": now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Store.Put("samples", "live:99", "siseli:99", map[string]any{"ts": now, "input_power_w": 16.0, "output_power_w": 0.0, "battery_percent": 49.0}); err != nil {
		t.Fatal(err)
	}
	waitLiveHistory(t, s, "siseli:99")
	out := s.statusMap(httptest.NewRequest("GET", "/api/status?view_device_id=siseli:99", nil))
	assertTypedStatus(t, s, httptest.NewRequest("GET", "/api/status?view_device_id=siseli:99", nil))
	cloud := out["cloud"].(map[string]any)
	if len(cloud["devices"].([]map[string]any)) != 2 || cloud["selected_device_id"] != "siseli:99" {
		t.Fatal(cloud)
	}
	overview := cloud["devices_overview"].([]map[string]any)
	if len(overview) != 2 {
		t.Fatal(overview)
	}
	history := out["history"].([]map[string]any)
	if len(history) != 1 || history[0]["input_power_w"] != 16.0 {
		t.Fatal(history)
	}
}

func TestViewedStatusContractWithCachedStats(t *testing.T) {
	s, _ := testServer(t)
	sn := "siseli:99"
	now := float64(time.Now().Unix())
	if err := s.Store.Put("devices", sn, sn, map[string]any{"device": map[string]any{"device_id": sn, "device_sn": sn, "source": "siseli"}, "last_update_ts": now}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.Put("device_prefs", sn, sn, map[string]any{"solar_flow_unified": true}); err != nil {
		t.Fatal(err)
	}
	s.fleet.siseli.settings = map[string][]siseli.Values{sn: {{"canonical": "LoadSwitchSetting", "value": "0"}}}
	w := httptest.NewRecorder()
	s.energyRead(w, httptest.NewRequest("GET", "/api/energy/totals?device_sn="+sn, nil))
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	out := s.statusMap(httptest.NewRequest("GET", "/api/status?view_device_id="+sn, nil))
	assertTypedStatus(t, s, httptest.NewRequest("GET", "/api/status?view_device_id="+sn, nil))
	for _, key := range []string{"energy", "device_prefs", "siseli_controls", "inverter_watchdog", "siseli", "ecoflow", "history"} {
		if out[key] == nil {
			t.Fatal("missing status contract", key)
		}
	}
	prefs := out["device_prefs"].(map[string]any)
	if prefs["solar_flow_unified"] != true || len(prefs["live_controls"].([]string)) != 1 {
		t.Fatal(prefs)
	}
}

func TestStatusAndDefaultEnergyUseSameActiveDevice(t *testing.T) {
	s, _ := testServer(t)
	for _, sn := range []string{"SN-A", "SN-Z"} {
		if err := s.Store.Put("devices", sn, sn, map[string]any{"device": map[string]any{"device_sn": sn, "device_id": "id-" + sn}}); err != nil {
			t.Fatal(err)
		}
	}
	s.live.snapshot = map[string]any{"device": map[string]any{"device_sn": "SN-Z", "device_id": "id-SN-Z"}, "cloud": map[string]any{}}
	r := httptest.NewRequest("GET", "/api/status", nil)
	out := s.statusMap(r)
	assertTypedStatus(t, s, r)
	d := out["device"].(map[string]any)
	if d["device_sn"] != s.energySerial(r, nil) || d["device_sn"] != "SN-Z" {
		t.Fatal(out, s.energySerial(r, nil))
	}
}
