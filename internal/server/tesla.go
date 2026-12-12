package server

// HTTP glue for the Tesla integration. Secrets, tokens, the navigation job
// ledger and the charging poller live in internal/tesla/teslasvc.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/num"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/compdani/jackery-monitor/internal/tesla"
	"github.com/compdani/jackery-monitor/internal/tesla/teslasvc"
)

const teslaCallbackPath = "/api/tesla/oauth/callback"

// teslaSvc returns the Tesla service bound to this server's store and key.
func (s *Server) teslaSvc() *teslasvc.Service {
	s.teslaOnce.Do(func() { s.tesla.Store, s.tesla.Key = s.Store, s.Key })
	return &s.tesla
}

// PollTesla records charge state until ctx ends.
func (s *Server) PollTesla(ctx context.Context) { s.teslaSvc().Poll(ctx) }

// teslaPublic serves the two Tesla paths that must work without an app
// session: the hosted public key and the OAuth redirect (validated by its
// one-time state value).
func (s *Server) teslaPublic(w http.ResponseWriter, r *http.Request) bool {
	switch r.URL.Path {
	case tesla.PublicKeyPath:
		k, err := s.teslaSvc().PrivateKey()
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		pemBytes, err := tesla.PublicKeyPEM(k)
		if err != nil {
			http.Error(w, "key unavailable", 500)
			return true
		}
		w.Header().Set("Content-Type", "application/x-pem-file")
		w.Header().Set("Cache-Control", "public, max-age=300")
		_, _ = w.Write(pemBytes)
		return true
	case teslaCallbackPath:
		s.teslaCallback(w, r)
		return true
	}
	return false
}

func teslaPage(w http.ResponseWriter, status int, title, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	fmt.Fprintf(w, `<!doctype html><meta name=viewport content="width=device-width,initial-scale=1"><title>%s</title><body style="font:16px system-ui;padding:24px;max-width:560px;margin:auto"><h2>%s</h2><p>%s</p><p><a href="/">Back to the dashboard</a></p>`, html.EscapeString(title), html.EscapeString(title), html.EscapeString(msg))
}

func (s *Server) teslaCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	svc := s.teslaSvc()
	if !svc.ConsumeOAuthState(q.Get("state")) {
		teslaPage(w, 400, "Tesla sign-in expired", "Start the connection again from the dashboard.")
		return
	}
	if e := q.Get("error"); e != "" {
		teslaPage(w, 400, "Tesla sign-in was cancelled", e+" "+q.Get("error_description"))
		return
	}
	cfg, err := svc.Config()
	if err != nil {
		teslaPage(w, 500, "Tesla not configured", "Save the Tesla configuration first.")
		return
	}
	t, err := svc.CompleteLogin(r.Context(), cfg, q.Get("code"))
	var exchange *teslasvc.ExchangeError
	if errors.As(err, &exchange) {
		s.Store.App.Logger().Error("tesla code exchange", "error", exchange.Err)
		teslaPage(w, 502, "Tesla sign-in failed", exchange.Err.Error())
		return
	}
	if err != nil {
		teslaPage(w, 500, "Could not save Tesla tokens", err.Error())
		return
	}
	teslaPage(w, 200, "Tesla connected", "Scopes: "+t.Scope)
}

func (s *Server) teslaRoutes(w http.ResponseWriter, r *http.Request, b map[string]any) bool {
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/tesla/") {
		return false
	}
	svc := s.teslaSvc()
	route := r.Method + " " + strings.TrimPrefix(p, "/api/tesla")
	if s.teslaSessionRoutes(w, r, route, b) {
		return true
	}
	if id, ok := strings.CutPrefix(route, "DELETE /charge_entries/"); ok {
		s.teslaDeleteChargeEntry(w, id)
		return true
	}
	if id, ok := strings.CutPrefix(route, "DELETE /places/corrections/"); ok {
		if err := s.Store.DeletePlaceCorrection(id); errors.Is(err, sql.ErrNoRows) {
			fail(w, 404, "correction not found")
		} else if err != nil {
			storageError(w, err)
		} else {
			jsonOut(w, 200, map[string]any{"ok": true})
		}
		return true
	}
	switch route {
	case "GET /status":
		jsonOut(w, 200, svc.Status())
	case "GET /config":
		s.teslaGetConfig(w)
	case "POST /config":
		s.teslaSaveConfig(w, b)
	case "POST /key":
		s.teslaKey(w, b)
	case "POST /partner/register":
		s.teslaRegisterPartner(w, r)
	case "GET /oauth/start":
		s.teslaOAuthStart(w, r)
	case "POST /oauth/forget":
		if err := svc.ForgetTokens(); err != nil {
			storageError(w, err)
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true})
	case "POST /wake":
		cfg, err := svc.Config()
		if err != nil {
			fail(w, 409, "tesla not configured")
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
		defer cancel()
		if err := svc.Wake(ctx, cfg); err != nil {
			fail(w, 502, err.Error())
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true, "state": "online"})
	case "POST /charge":
		cmd := str(b, "command")
		pct := int(num.FloatFrom(b, "percent"))
		if err := tesla.ValidChargeCommand(cmd, pct); err != nil {
			fail(w, 400, err.Error())
			return true
		}
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		if err := svc.Charge(ctx, cmd, pct); err != nil {
			fail(w, 502, err.Error())
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true, "command": cmd})
	case "GET /charge_entries":
		s.teslaChargeEntries(w, r)
	case "POST /charge_entries":
		s.teslaSaveChargeEntry(w, b)
	case "POST /charge_detect":
		v, ok := b["min_w"].(float64)
		if !ok || v < 100 || v > 20000 {
			fail(w, 400, "min_w must be 100-20000")
			return true
		}
		if err := s.Store.Put("settings", teslaDetectKey, "", map[string]any{"min_w": v}); err != nil {
			storageError(w, err)
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true, "min_w": v})
	case "POST /navigate":
		s.teslaNavigate(w, b)
	case "POST /navigate/gps":
		fail(w, http.StatusGone, "GPS batch sending was removed; use /api/tesla/navigate for Maps batches or /api/tesla/navigate/one for one GPS stop")
	case "POST /places/resolve":
		s.teslaResolvePlaces(w, r, b)
	case "GET /places/corrections":
		list, err := s.Store.ListPlaceCorrections()
		if err != nil {
			storageError(w, err)
			return true
		}
		jsonOut(w, 200, map[string]any{"corrections": list, "match_m": store.CorrectionMatchM})
	case "POST /places/corrections":
		s.teslaSaveCorrection(w, b)
	case "POST /navigate/one":
		s.teslaNavigateOne(w, b)
	case "GET /navigate/job":
		s.teslaJobLookup(w, r)
	case "GET /navigate/last":
		job := svc.LastJob()
		if job == nil {
			fail(w, 404, "no navigation sent yet")
			return true
		}
		jsonOut(w, 200, job)
	case "GET /commands":
		// The raw commands sent to the car, newest first (in memory only).
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		jsonOut(w, 200, map[string]any{"commands": svc.CommandLog().List(limit)})
	case "POST /commands/clear":
		svc.CommandLog().Clear()
		jsonOut(w, 200, map[string]any{"ok": true})
	case "GET /charging/sessions":
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		if limit <= 0 || limit > 500 {
			limit = 50
		}
		out, err := svc.Sessions(limit)
		if err != nil {
			storageError(w, err)
			return true
		}
		jsonOut(w, 200, out)
	case "POST /charging/poll":
		// A manual check runs now (even with background polling off) and
		// wakes the car unless {"wake": false}.
		wake := b["wake"] != false
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		sample, err := svc.CheckNow(ctx, wake)
		if errors.Is(err, tesla.ErrAsleep) {
			jsonOut(w, 200, map[string]any{"ok": true, "state": "asleep"})
			return true
		}
		if err != nil {
			fail(w, 502, err.Error())
			return true
		}
		jsonOut(w, 200, map[string]any{"ok": true, "state": "online", "charge": sample})
	case "POST /app_token":
		s.teslaAppToken(w, r, b)
	default:
		fail(w, 404, "unknown tesla route: "+route)
	}
	return true
}

func (s *Server) teslaGetConfig(w http.ResponseWriter) {
	cfg, err := s.teslaSvc().Config()
	if errors.Is(err, sql.ErrNoRows) {
		jsonOut(w, 200, map[string]any{"configured": false})
		return
	}
	if err != nil {
		storageError(w, err)
		return
	}
	hasSecret, hasGoogle := cfg.ClientSecret != "", cfg.GoogleAPIKey != ""
	cfg.ClientSecret, cfg.GoogleAPIKey = "", ""
	out, _ := toMap(cfg)
	out["configured"] = true
	out["has_client_secret"] = hasSecret
	out["has_google_api_key"] = hasGoogle
	jsonOut(w, 200, out)
}

// teslaAppToken issues a long-lived token for the TeslaHelper phone app,
// tied to the signed-in user (a password change revokes it).
func (s *Server) teslaAppToken(w http.ResponseWriter, r *http.Request, b map[string]any) {
	u := s.user(r)
	days := 365
	if v, ok := b["days"].(float64); ok && v >= 1 && v <= 730 {
		days = int(v)
	}
	t, err := u.NewStaticAuthToken(time.Duration(days) * 24 * time.Hour)
	if err != nil {
		fail(w, 500, "could not issue token")
		return
	}
	jsonOut(w, 200, map[string]any{"token": t, "expires_in_days": days})
}

func (s *Server) teslaSaveConfig(w http.ResponseWriter, b map[string]any) {
	var next tesla.Config
	if err := fromMap(b, &next); err != nil {
		fail(w, 400, "invalid config: "+err.Error())
		return
	}
	next, err := s.teslaSvc().SaveConfig(next)
	var invalid *teslasvc.ValidationError
	if errors.As(err, &invalid) {
		fail(w, 400, invalid.Error())
		return
	}
	if err != nil {
		storageError(w, err)
		return
	}
	jsonOut(w, 200, map[string]any{"ok": true, "public_key_url": next.PublicKeyURL(), "redirect_uri": next.RedirectURI, "pairing_url": next.PairingURL()})
}

func (s *Server) teslaKey(w http.ResponseWriter, b map[string]any) {
	rotate, _ := b["rotate"].(bool)
	res, err := s.teslaSvc().EnsureKey(rotate, str(b, "private_key_pem"))
	var invalid *teslasvc.ValidationError
	if errors.As(err, &invalid) {
		fail(w, 400, invalid.Error())
		return
	}
	if err != nil {
		storageError(w, err)
		return
	}
	out := map[string]any{"ok": true, "created": res.Created, "public_key_pem": res.PublicKeyPEM}
	if res.Config != nil {
		out["public_key_url"] = res.Config.PublicKeyURL()
		out["pairing_url"] = res.Config.PairingURL()
	}
	jsonOut(w, 200, out)
}

func (s *Server) teslaRegisterPartner(w http.ResponseWriter, r *http.Request) {
	svc := s.teslaSvc()
	cfg, err := svc.Config()
	if err != nil {
		fail(w, 409, "tesla not configured")
		return
	}
	if _, err := svc.PrivateKey(); err != nil {
		fail(w, 409, "generate the key first: Tesla fetches it during registration")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	status, out, err := svc.RegisterPartner(ctx, cfg)
	if err != nil {
		fail(w, 502, err.Error())
		return
	}
	jsonOut(w, status, map[string]any{"ok": status/100 == 2, "status": status, "tesla": out})
}

func (s *Server) teslaOAuthStart(w http.ResponseWriter, r *http.Request) {
	svc := s.teslaSvc()
	cfg, err := svc.Config()
	if err != nil {
		fail(w, 409, "tesla not configured")
		return
	}
	if cfg.ClientSecret == "" {
		fail(w, 409, "client_secret missing")
		return
	}
	u := tesla.AuthCodeURL(cfg, svc.NewOAuthState())
	if r.URL.Query().Get("redirect") == "1" {
		http.Redirect(w, r, u, http.StatusFound)
		return
	}
	jsonOut(w, 200, map[string]any{"url": u, "redirect_uri": cfg.RedirectURI})
}

// teslaNavigate sends a batch as one trip of Google places
// (navigation_waypoints_request).
func (s *Server) teslaNavigate(w http.ResponseWriter, b map[string]any) {
	cfg, stops, ok := s.teslaBatchRequest(w, b)
	if !ok {
		return
	}
	opts := map[string]string{"method": "places", "transport": cfg.NavTransport, "max_distance_m": strconv.FormatFloat(tesla.LimitOrDefault(cfg.PlaceMaxDistanceM), 'f', -1, 64)}
	s.teslaRunJob(w, b, cfg, stops, opts, func(ctx context.Context, c *tesla.Client) ([]tesla.StopResult, error) {
		return c.NavigateWaypoints(ctx, stops)
	})
}

// teslaBatchRequest reads and validates a batch request and applies the
// per-request overrides; it answers the error itself when !ok.
func (s *Server) teslaBatchRequest(w http.ResponseWriter, b map[string]any) (tesla.Config, []tesla.Stop, bool) {
	cfg, err := s.teslaSvc().Config()
	if err != nil {
		fail(w, 409, "tesla not configured")
		return cfg, nil, false
	}
	stops, cfg, ok := teslaStopsRequest(w, cfg, b)
	return cfg, stops, ok
}

// teslaStopsRequest decodes and validates {"stops": [...]} and applies the
// per-request overrides; it answers the error itself when !ok.
func teslaStopsRequest(w http.ResponseWriter, cfg tesla.Config, b map[string]any) ([]tesla.Stop, tesla.Config, bool) {
	var req struct {
		Stops []tesla.Stop `json:"stops"`
	}
	if err := fromMap(b, &req); err != nil {
		fail(w, 400, "invalid stops")
		return nil, cfg, false
	}
	if err := tesla.ValidateStops(req.Stops); err != nil {
		fail(w, 400, err.Error())
		return nil, cfg, false
	}
	cfg, err := teslasvc.NavOverrides(cfg, b)
	if err != nil {
		fail(w, 400, err.Error())
		return nil, cfg, false
	}
	return req.Stops, cfg, true
}

// teslaResolvePlaces looks up each stop's nearby addresses without sending.
func (s *Server) teslaResolvePlaces(w http.ResponseWriter, r *http.Request, b map[string]any) {
	cfg, err := s.teslaSvc().Config()
	if err != nil {
		fail(w, 409, "tesla not configured")
		return
	}
	if cfg.GoogleAPIKey == "" {
		fail(w, 409, "no Google Maps API key in the Tesla settings")
		return
	}
	stops, cfg, ok := teslaStopsRequest(w, cfg, b)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out := s.teslaSvc().ResolvePlaces(ctx, cfg, stops, b["corrections"] != false)
	jsonOut(w, 200, map[string]any{"max_distance_m": tesla.LimitOrDefault(cfg.PlaceMaxDistanceM), "stops": out})
}

// teslaSaveCorrection remembers the address the driver picked for a Flex
// pin: {"pin":{lat,lng},"place":{place_id,address,lat,lng}}.
func (s *Server) teslaSaveCorrection(w http.ResponseWriter, b map[string]any) {
	var req struct {
		Pin   tesla.Stop  `json:"pin"`
		Place tesla.Place `json:"place"`
	}
	if err := fromMap(b, &req); err != nil || tesla.ValidateStops([]tesla.Stop{req.Pin}) != nil {
		fail(w, 400, "pin {lat,lng} and place {place_id,…} required")
		return
	}
	// The place must be one the car can route to (valid ID and location).
	if err := tesla.ValidateStops([]tesla.Stop{{Lat: req.Place.Lat, Lng: req.Place.Lng, PlaceID: req.Place.ID}}); err != nil || req.Place.ID == "" || len(req.Place.Address) > 500 {
		fail(w, 400, "place {place_id, lat, lng} required and valid")
		return
	}
	c, err := s.Store.SavePlaceCorrection(store.PlaceCorrection{
		PinLat: req.Pin.Lat, PinLng: req.Pin.Lng,
		PlaceID: req.Place.ID, Address: req.Place.Address, Lat: req.Place.Lat, Lng: req.Place.Lng,
	})
	if err != nil {
		storageError(w, err)
		return
	}
	jsonOut(w, 200, c)
}

// teslaNavigateOne inserts one GPS stop before the existing route, always order 1.
func (s *Server) teslaNavigateOne(w http.ResponseWriter, b map[string]any) {
	cfg, err := s.teslaSvc().Config()
	if err != nil {
		fail(w, 409, "tesla not configured")
		return
	}
	var stop tesla.Stop
	if err := fromMap(b, &stop); err != nil {
		fail(w, 400, "invalid stop")
		return
	}
	if err := stop.Validate(); err != nil {
		fail(w, 400, err.Error())
		return
	}
	// Legacy position/order inputs are ignored: real-car testing confirmed
	// GPS insertion is only usable as a single stop with order 1.
	if cfg, err = teslasvc.NavOverrides(cfg, b); err != nil {
		fail(w, 400, err.Error())
		return
	}
	opts := map[string]string{"method": "single", "position": "prepend", "transport": cfg.NavTransport}
	s.teslaRunJob(w, b, cfg, []tesla.Stop{stop}, opts, func(ctx context.Context, c *tesla.Client) ([]tesla.StopResult, error) {
		res, err := c.SendOne(ctx, stop)
		return []tesla.StopResult{res}, err
	})
}

// teslaRunJob wakes the car and runs send as the current navigation job,
// in the background when the body has "wait": false.
func (s *Server) teslaRunJob(w http.ResponseWriter, b map[string]any, cfg tesla.Config, stops []tesla.Stop, opts map[string]string, send teslasvc.SendFunc) {
	svc := s.teslaSvc()
	wait := true
	if v, ok := b["wait"].(bool); ok {
		wait = v
	}
	rid := str(b, "request_id")
	if rid != "" && !teslasvc.ValidRequestID(rid) {
		fail(w, 400, "request_id must be 8 to 64 letters, digits, _ or -")
		return
	}
	// A repeated request_id never sends again: it reports the first job.
	if rid != "" {
		if prev := svc.FindJob("", rid); prev != nil {
			status := 200
			if prev.Status == "running" {
				status = 202
			}
			jsonOut(w, status, prev)
			return
		}
	}
	// A batch that replaces an earlier one must not race it: refuse while
	// the earlier send is running, and when its outcome is unknown (the
	// server restarted mid-send) unless the app confirms the replacement.
	sup := str(b, "supersedes_request_id")
	if sup != "" {
		if !teslasvc.ValidRequestID(sup) {
			fail(w, 400, "invalid supersedes_request_id")
			return
		}
		if prev := svc.FindJob("", sup); prev != nil {
			confirmed, _ := b["confirm_unknown"].(bool)
			switch {
			case prev.Status == "running":
				jsonOut(w, 409, map[string]any{"detail": "the previous batch is still being sent", "previous": prev})
				return
			case prev.Status == "unknown" && !confirmed:
				jsonOut(w, 409, map[string]any{"detail": "the previous batch's outcome is unknown; check the car, then confirm to replace it", "previous": prev, "needs_confirm": true})
				return
			}
		}
	}
	started, run, err := svc.Start(cfg, stops, opts, rid, sup, send)
	if errors.Is(err, teslasvc.ErrBusy) {
		fail(w, 409, err.Error())
		return
	}
	if !wait {
		go run()
		jsonOut(w, 202, started)
		return
	}
	out := run()
	status := 200
	if out.Status != "done" {
		status = 502
	}
	jsonOut(w, status, out)
}

// teslaJobLookup answers GET /navigate/job?id=… or ?request_id=…, so the
// app can settle a send whose response it never received.
func (s *Server) teslaJobLookup(w http.ResponseWriter, r *http.Request) {
	id, rid := r.URL.Query().Get("id"), r.URL.Query().Get("request_id")
	if (id == "") == (rid == "") {
		fail(w, 400, "give id or request_id")
		return
	}
	if rid != "" && !teslasvc.ValidRequestID(rid) {
		fail(w, 400, "invalid request_id")
		return
	}
	j := s.teslaSvc().FindJob(id, rid)
	if j == nil {
		fail(w, 404, "no such navigation job")
		return
	}
	jsonOut(w, 200, j)
}
