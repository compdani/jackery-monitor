package server

import (
	"encoding/json"
	"testing"
)

func TestRouteTablePrecedenceAndValidation(t *testing.T) {
	_, h := testServer(t)
	setup := request(h, "POST", "/api/auth/setup", `{"username":"admin","password":"secure-pass"}`, "")
	if setup.Code != 200 {
		t.Fatalf("setup = %d %s", setup.Code, setup.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(setup.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	token := res["token"].(string)

	// Overlapping prefix: /api/anthropic/prefs routes to resources (200), not aiRoutes.
	if w := request(h, "GET", "/api/anthropic/prefs", "", token); w.Code != 200 {
		t.Fatalf("GET /api/anthropic/prefs = %d %s", w.Code, w.Body.String())
	}
	// Overlapping prefix: /api/anthropic/key routes to aiRoutes (200).
	if w := request(h, "GET", "/api/anthropic/key", "", token); w.Code != 200 {
		t.Fatalf("GET /api/anthropic/key = %d %s", w.Code, w.Body.String())
	}
	// Overlapping prefix: /api/assistant/conversations falls past assistantRoutes to conversations (200).
	if w := request(h, "GET", "/api/assistant/conversations", "", token); w.Code != 200 {
		t.Fatalf("GET /api/assistant/conversations = %d %s", w.Code, w.Body.String())
	}
	// Overlapping prefix: /api/forecast/accuracy falls past forecastRoutes to predictionRoutes (200).
	if w := request(h, "GET", "/api/forecast/accuracy", "", token); w.Code != 200 {
		t.Fatalf("GET /api/forecast/accuracy = %d %s", w.Code, w.Body.String())
	}
	// Eager JSON body decode still rejects malformed JSON on regular POST routes.
	if w := request(h, "POST", "/api/settings", "{bad", token); w.Code != 400 {
		t.Fatalf("malformed POST /api/settings = %d, want 400", w.Code)
	}
	// Cloud RPC method mismatch still returns 405.
	if w := request(h, "GET", "/api/reconnect", "", token); w.Code != 405 {
		t.Fatalf("GET /api/reconnect = %d, want 405", w.Code)
	}
	// Unknown API path falls through to 501.
	if w := request(h, "GET", "/api/does_not_exist", "", token); w.Code != 501 {
		t.Fatalf("GET /api/does_not_exist = %d, want 501", w.Code)
	}
}
