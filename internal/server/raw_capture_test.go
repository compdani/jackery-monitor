package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/compdani/jackery-monitor/internal/ecoflow"
)

func TestRawCaptureRecordsExportsAndClears(t *testing.T) {
	s, h := testServer(t)
	w := request(h, "POST", "/api/auth/setup", `{"username":"admin","password":"secure-pass"}`, "")
	var auth map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &auth)
	token, _ := auth["token"].(string)

	// Off: taps record nothing.
	s.rawJackery("mqtt", "SN1", map[string]any{"ignored": true})
	if s.raw.queue != nil && len(s.raw.queue) != 0 {
		t.Fatal("recorded while off")
	}
	if w := request(h, "POST", "/api/raw_capture", `{"enabled":true,"hours":500}`, token); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := request(h, "POST", "/api/raw_capture", `{"enabled":true,"hours":1}`, token); w.Code != 200 || !strings.Contains(w.Body.String(), `"active":true`) {
		t.Fatal(w.Code, w.Body.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.RawCaptureLoop(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })

	s.rawJackery("property", "SN1", map[string]any{"ip": 120.0, "unknownCounter": 4567.0})
	s.rawJackery("mqtt", "", "not json \xff")
	s.rawEcoFlow("ecoflow:D3", "/app/device/property/D3", []byte{0x0a, 0x02, 0x08, 0x01}, ecoflow.Params{"accu_dsg_energy": 12345.0})
	var body map[string]any
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := request(h, "GET", "/api/raw_capture", "", token)
		body = map[string]any{}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		if body["rows"] == 3.0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(w.Body.String())
		}
		time.Sleep(100 * time.Millisecond)
	}
	if w := request(h, "DELETE", "/api/raw_capture", "", token); w.Code != 409 {
		t.Fatal("deleted while recording", w.Code)
	}

	w = request(h, "GET", "/api/raw_capture/export", "", token)
	if w.Code != 200 || !strings.HasSuffix(strings.Split(w.Header().Get("Content-Disposition"), `"`)[1], ".jsonl.gz") {
		t.Fatal(w.Code, w.Header())
	}
	zr, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatal(string(raw))
	}
	seen := map[string]map[string]any{}
	for _, l := range lines {
		var row map[string]any
		if err := json.Unmarshal([]byte(l), &row); err != nil {
			t.Fatal(err, l)
		}
		seen[row["source"].(string)+"/"+row["kind"].(string)] = row
	}
	if p := seen["jackery/property"]["payload"].(map[string]any); p["unknownCounter"] != 4567.0 || seen["jackery/property"]["device_sn"] != "SN1" {
		t.Fatal(seen)
	}
	if p := seen["ecoflow/mqtt"]["payload"].(map[string]any); p["raw_b64"] != "CgIIAQ==" || p["params"].(map[string]any)["accu_dsg_energy"] != 12345.0 {
		t.Fatal(seen)
	}
	if _, ok := seen["jackery/mqtt"]["payload"].(map[string]any)["raw_b64"]; !ok {
		t.Fatal(seen)
	}

	if w := request(h, "POST", "/api/raw_capture", `{"enabled":false}`, token); w.Code != 200 || !strings.Contains(w.Body.String(), `"active":false`) || !strings.Contains(w.Body.String(), "stopped by you") {
		t.Fatal(w.Code, w.Body.String())
	}
	s.rawJackery("mqtt", "SN1", map[string]any{"late": true})
	if w := request(h, "DELETE", "/api/raw_capture", "", token); w.Code != 200 || !strings.Contains(w.Body.String(), `"rows":0`) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestRawCaptureResumesAfterRestartAndStopsAtTimeLimit(t *testing.T) {
	s, _ := testServer(t)
	until := time.Now().Add(1500*time.Millisecond).Unix() + 1
	if err := s.Store.Put("settings", rawCaptureKey, "", map[string]any{"until": float64(until), "started": float64(time.Now().Unix())}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.RawCaptureLoop(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	deadline := time.Now().Add(10 * time.Second)
	for !s.raw.active() {
		if time.Now().After(deadline) {
			t.Fatal("did not resume")
		}
		time.Sleep(20 * time.Millisecond)
	}
	for {
		st, err := s.rawStatus(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if st["active"] == false && st["stopped_reason"] == "time limit reached" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal(st)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
