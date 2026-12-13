package server

import (
	"net/http"
	"slices"
	"strings"
)

type apiRoute struct {
	methods  []string // empty delegates method validation (e.g. 405 responses) to handle
	exact    []string
	prefixes []string
	handle   func(s *Server, w http.ResponseWriter, r *http.Request, b map[string]any) bool
}

func (rt apiRoute) matches(method, path string) bool {
	if len(rt.methods) > 0 && !slices.Contains(rt.methods, method) {
		return false
	}
	if slices.Contains(rt.exact, path) {
		return true
	}
	for _, pre := range rt.prefixes {
		if strings.HasPrefix(path, pre) {
			return true
		}
	}
	return false
}

type cloudRPCRoute struct {
	method string
	rpc    string
}

// cloudRPCRoutes maps Jackery cloud RPC paths to their expected HTTP
// method and Cloud.Call method name. Method mismatches return 405.
var cloudRPCRoutes = map[string]cloudRPCRoute{
	"/api/reconnect":             {method: "POST", rpc: "connect"},
	"/api/set_output":            {method: "POST", rpc: "set_output"},
	"/api/pause_polling":         {method: "POST", rpc: "pause_polling"},
	"/api/resume_polling":        {method: "POST", rpc: "resume_polling"},
	"/api/select_device":         {method: "POST", rpc: "select_device"},
	"/api/auth/status":           {method: "GET", rpc: "auth_status"},
	"/api/auth/credentials":      {method: "POST", rpc: "set_credentials"},
	"/api/auth/forget":           {method: "POST", rpc: "clear_credentials"},
	"/api/events":                {method: "GET", rpc: "get_events"},
	"/api/debug/raw_props":       {method: "GET", rpc: "get_raw_props"},
	"/api/devices/probe_results": {method: "GET", rpc: "probe_results"},
	"/api/devices/probe_now":     {method: "POST", rpc: "cloud_probe"},
	"/api/debug/cloud_probe":     {method: "GET", rpc: "cloud_probe"},
}

// rawBodyRoutes run before ServeHTTP's eager JSON object decode because they
// consume raw/multipart request bodies or own custom status codes.
var rawBodyRoutes = []apiRoute{
	{
		prefixes: []string{"/api/ble/"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
			s.bmsInit().sessions.Handler().ServeHTTP(w, r)
			return true
		},
	},
	{
		exact:    []string{"/api/ota/updates"},
		prefixes: []string{"/api/ota/updates/"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
			return s.otaRoutes(w, r)
		},
	},
	{
		methods: []string{"POST"},
		exact:   []string{"/api/assistant/attachments"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
			s.uploadAttachment(w, r)
			return true
		},
	},
}

// apiRoutes is the ordered dispatch table for authenticated /api/* endpoints
// after eager JSON body decoding. Order is significant where prefixes overlap
// (e.g. /api/forecast/* -> forecastRoutes then predictionRoutes;
// /api/anthropic/prefs -> resources before aiRoutes;
// /api/assistant/* -> assistantRoutes before conversations).
var apiRoutes = []apiRoute{
	{
		prefixes: []string{"/api/tesla/"},
		handle:   (*Server).teslaRoutes,
	},
	{
		prefixes: []string{"/api/route/"},
		handle:   (*Server).routePlanRoutes,
	},
	{
		prefixes: []string{"/api/solar_charge/"},
		handle:   (*Server).solarChargeRoutes,
	},
	{
		prefixes: []string{"/api/smart_charge/"},
		handle:   (*Server).smartChargeRoutes,
	},
	{
		prefixes: []string{"/api/rescue/"},
		handle:   (*Server).rescueRoutes,
	},
	{
		exact:  []string{"/api/f7_ac_reset/config"},
		handle: (*Server).f7Routes,
	},
	{
		prefixes: []string{"/api/inverter_watchdog/"},
		handle:   (*Server).watchdogRoutes,
	},
	{
		prefixes: []string{"/api/siseli/"},
		handle:   (*Server).siseliRoutes,
	},
	{
		prefixes: []string{"/api/ecoflow/"},
		handle:   (*Server).ecoflowRoutes,
	},
	{
		prefixes: []string{"/api/bms/"},
		handle:   (*Server).bmsRoutes,
	},
	{
		prefixes: []string{"/api/kasa/"},
		handle:   (*Server).kasaRoutes,
	},
	{
		prefixes: []string{"/api/automation/rules"},
		handle:   (*Server).automationRoutes,
	},
	{
		prefixes: []string{"/api/automation/topology"},
		handle:   (*Server).topologyRoutes,
	},
	{
		prefixes: []string{"/api/reports/"},
		handle:   (*Server).reportRoutes,
	},
	{
		prefixes: []string{"/api/forecast", "/api/location", "/api/devices/params", "/api/diagnostics/"},
		handle:   (*Server).forecastRoutes,
	},
	{
		methods: []string{"GET"},
		exact:   []string{"/api/forecast/accuracy", "/api/daily_summary"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
			return s.predictionRoutes(w, r)
		},
	},
	{
		exact:  []string{"/api/settings", "/api/device_prefs", "/api/cost/plan", "/api/anthropic/prefs", "/api/ai/provider"},
		handle: (*Server).resources,
	},
	{
		exact: []string{"/api/devices/battery_packs"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
			return s.packRoutes(w, r)
		},
	},
	{
		exact:  []string{"/api/energy/correct_output", "/api/devices/capacity"},
		handle: (*Server).energyMutation,
	},
	{
		exact:  []string{"/api/devices", "/api/energy/devices", "/api/energy/history", "/api/energy/totals", "/api/energy/daily"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool { return s.energy(w, r) },
	},
	{
		prefixes: []string{"/api/algorithm/"},
		handle: func(s *Server, w http.ResponseWriter, r *http.Request, _ map[string]any) bool {
			return s.advisorRoutes(w, r)
		},
	},
	{
		prefixes: []string{"/api/assistant/"},
		handle:   (*Server).assistantRoutes,
	},
	{
		prefixes: []string{"/api/openai/", "/api/anthropic/"},
		handle:   (*Server).aiRoutes,
	},
	{
		prefixes: []string{"/api/assistant/conversations"},
		handle:   (*Server).conversations,
	},
	{
		prefixes: []string{"/api/backup/"},
		handle:   (*Server).backupRoutes,
	},
	{
		exact:  []string{"/api/raw_capture", "/api/raw_capture/export"},
		handle: (*Server).rawCaptureRoutes,
	},
}

func (s *Server) dispatchTable(routes []apiRoute, w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	p := r.URL.Path
	for _, rt := range routes {
		if rt.matches(r.Method, p) && rt.handle(s, w, r, b) {
			return true
		}
	}
	return false
}
