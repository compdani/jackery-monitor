package server

import (
	"encoding/json"
	"sync/atomic"

	"github.com/compdani/jackery-monitor/internal/siseli"
)

// StatusSnapshot is the canonical /api/status document, also streamed over
// /ws and the monitor.data realtime topic.
//
// Wire contract: mirrored by StatusSnapshot in ui/src/lib/types.ts; the key
// set is pinned by testdata/wire_contract.json (TestWireContractKeys and
// tests/wire_contract.test.mjs fail when either side drifts).
//
// The envelope is closed and typed. Device, Telemetry, Cloud, Energy,
// DevicePrefs and the history/pack rows are open JSON objects: their keys
// vary by vendor (Jackery, Siseli, EcoFlow, BLE BMS) and stay maps.
type StatusSnapshot struct {
	ConnectionStatus    string           `json:"connection_status"`
	ConnectionError     *string          `json:"connection_error"`
	Source              *string          `json:"source,omitempty"`
	Backend             string           `json:"backend"`
	MockMode            bool             `json:"mock_mode"`
	LastUpdateTS        *float64         `json:"last_update_ts"`
	LowBatteryThreshold *float64         `json:"low_battery_threshold"`
	Device              map[string]any   `json:"device"`
	Telemetry           map[string]any   `json:"telemetry"`
	History             []map[string]any `json:"history"`
	BatteryPacks        []map[string]any `json:"battery_packs"`
	Cloud               map[string]any   `json:"cloud"`
	Energy              map[string]any   `json:"energy"`
	// The per-device details below are present only when a device is viewed.
	DevicePrefs      *map[string]any  `json:"device_prefs,omitempty"`
	SiseliControls   *[]siseli.Values `json:"siseli_controls,omitempty"`
	Siseli           *RuntimeHealth   `json:"siseli,omitempty"`
	Ecoflow          *RuntimeHealth   `json:"ecoflow,omitempty"`
	InverterWatchdog *WatchdogSummary `json:"inverter_watchdog,omitempty"`

	// raw is the pipeline's map, encoded instead of the typed fields when
	// a value did not fit them (never expected; counted in statusFallbacks).
	raw map[string]any
}

// RuntimeHealth is a fleet poller's state in the status document.
//
// Wire contract: mirrored by RuntimeHealth in ui/src/lib/types.ts and pinned by
// internal/server/testdata/wire_contract.json.
type RuntimeHealth struct {
	State      string `json:"state"`
	Error      any    `json:"error"`
	LastPollTS any    `json:"last_poll_ts"`
}

// WatchdogSummary is the AC auto-recovery state in the status document.
//
// Wire contract: mirrored by WatchdogSummary in ui/src/lib/types.ts and pinned by
// internal/server/testdata/wire_contract.json.
type WatchdogSummary struct {
	ConsecutiveAttempts int     `json:"consecutive_attempts"`
	ErrorMessage        *string `json:"error_message"`
	LastAttemptTS       float64 `json:"last_attempt_ts"`
	HWTripActive        bool    `json:"hw_trip_active"`
}

// statusFallbacks counts snapshots encoded from the raw map because the
// pipeline produced a key or value type StatusSnapshot does not model.
var statusFallbacks atomic.Int64

// MarshalJSON encodes the typed fields, or the raw map after a fallback.
func (s StatusSnapshot) MarshalJSON() ([]byte, error) {
	if s.raw != nil {
		return json.Marshal(s.raw)
	}
	type plain StatusSnapshot
	return json.Marshal(plain(s))
}

// newStatusSnapshot types the status pipeline's map. It is lossless: any
// unknown key or unexpected value type keeps the map as the encoding, and
// the offending keys are returned.
func newStatusSnapshot(m map[string]any) (StatusSnapshot, []string) {
	var out StatusSnapshot
	var bad []string
	for k, v := range m {
		if !out.set(k, v) {
			bad = append(bad, k)
		}
	}
	if bad != nil {
		statusFallbacks.Add(1)
		out.raw = m
	}
	return out, bad
}

// set stores one pipeline key; false when it cannot be represented exactly.
func (s *StatusSnapshot) set(k string, v any) bool {
	var ok bool
	switch k {
	case "connection_status":
		s.ConnectionStatus, ok = v.(string)
	case "connection_error":
		s.ConnectionError, ok = optionalString(v)
	case "source":
		var src string
		if src, ok = v.(string); ok {
			s.Source = &src
		}
	case "backend":
		s.Backend, ok = v.(string)
	case "mock_mode":
		s.MockMode, ok = v.(bool)
	case "last_update_ts":
		s.LastUpdateTS, ok = optionalNumber(v)
	case "low_battery_threshold":
		s.LowBatteryThreshold, ok = optionalNumber(v)
	case "device":
		s.Device, ok = optionalObject(v)
	case "telemetry":
		s.Telemetry, ok = optionalObject(v)
	case "cloud":
		s.Cloud, ok = optionalObject(v)
	case "energy":
		s.Energy, ok = optionalObject(v)
	case "history":
		s.History, ok = objectRows(v)
	case "battery_packs":
		s.BatteryPacks, ok = objectRows(v)
	case "device_prefs":
		var prefs map[string]any
		if prefs, ok = v.(map[string]any); ok {
			s.DevicePrefs = &prefs
		}
	case "siseli_controls":
		var controls []siseli.Values
		if controls, ok = v.([]siseli.Values); ok {
			s.SiseliControls = &controls
		}
	case "siseli":
		s.Siseli, ok = runtimeHealth(v)
	case "ecoflow":
		s.Ecoflow, ok = runtimeHealth(v)
	case "inverter_watchdog":
		s.InverterWatchdog, ok = watchdogSummary(v)
	}
	return ok
}

func optionalString(v any) (*string, bool) {
	if v == nil {
		return nil, true
	}
	s, ok := v.(string)
	return &s, ok
}

// optionalNumber accepts the float64 the pipeline carries (JSON-decoded) and
// whole ints, which encode identically as float64.
func optionalNumber(v any) (*float64, bool) {
	switch n := v.(type) {
	case nil:
		return nil, true
	case float64:
		return &n, true
	case int:
		f := float64(n)
		return &f, true
	}
	return nil, false
}

func optionalObject(v any) (map[string]any, bool) {
	if v == nil {
		return nil, true
	}
	m, ok := v.(map[string]any)
	return m, ok
}

// objectRows accepts a JSON array of objects in either Go form; nil stays
// null and an empty array stays [].
func objectRows(v any) ([]map[string]any, bool) {
	switch rows := v.(type) {
	case nil:
		return nil, true
	case []map[string]any:
		if rows == nil {
			return nil, true
		}
		for _, r := range rows {
			if r == nil {
				return nil, false
			}
		}
		return rows, true
	case []any:
		if rows == nil {
			return nil, true
		}
		out := make([]map[string]any, 0, len(rows))
		for _, r := range rows {
			m, ok := r.(map[string]any)
			if !ok || m == nil {
				return nil, false
			}
			out = append(out, m)
		}
		return out, true
	}
	return nil, false
}

func runtimeHealth(v any) (*RuntimeHealth, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 3 {
		return nil, false
	}
	state, ok := m["state"].(string)
	if !ok {
		return nil, false
	}
	if _, ok := m["error"]; !ok {
		return nil, false
	}
	if _, ok := m["last_poll_ts"]; !ok {
		return nil, false
	}
	return &RuntimeHealth{State: state, Error: m["error"], LastPollTS: m["last_poll_ts"]}, true
}

func watchdogSummary(v any) (*WatchdogSummary, bool) {
	m, ok := v.(map[string]any)
	if !ok || len(m) != 4 {
		return nil, false
	}
	var w WatchdogSummary
	var good [4]bool
	w.ConsecutiveAttempts, good[0] = m["consecutive_attempts"].(int)
	w.ErrorMessage, good[1] = m["error_message"].(*string)
	w.LastAttemptTS, good[2] = m["last_attempt_ts"].(float64)
	w.HWTripActive, good[3] = m["hw_trip_active"].(bool)
	for _, g := range good {
		if !g {
			return nil, false
		}
	}
	return &w, true
}
