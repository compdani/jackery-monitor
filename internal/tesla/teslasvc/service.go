// Package teslasvc is the monitor's Tesla runtime: encrypted configuration,
// keys and owner tokens in the store, the OAuth state, the navigation job
// ledger, the command log and the charging poller. It does not know about
// HTTP routing; internal/server maps requests and errors onto it.
package teslasvc

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/compdani/jackery-monitor/internal/tesla"
	"github.com/teslamotors/vehicle-command/pkg/cache"
)

// Secret names in the encrypted credentials collection.
const (
	ConfigSecret   = "tesla_config"
	TokensSecret   = "tesla_tokens"
	KeySecret      = "tesla_key"
	SessionsSecret = "tesla_command_sessions"
)

// ErrNotConnected means no owner tokens are stored.
var ErrNotConnected = errors.New("tesla account not connected")

// Service is the in-memory Tesla state. Everything durable lives in the
// store; this only caches what the poller and handlers share.
type Service struct {
	Store *store.Store
	Key   []byte
	// HTTP overrides the Fleet API transport in tests.
	HTTP tesla.HTTPDoer

	tokenMu sync.Mutex // serializes token refresh (refresh tokens are single use)
	cmdMu   sync.Mutex // one command batch at a time

	mu          sync.Mutex
	states      map[string]time.Time // OAuth state -> expiry
	tracker     *tesla.Tracker
	trackerVIN  string
	lastSample  *tesla.ChargeSample
	lastState   string
	lastPoll    time.Time
	nextPoll    time.Time
	lastErr     string
	loginNeeded bool
	job         *Job
	pollNow     chan struct{}
	places      *tesla.PlaceResolver // keeps its lookup cache across batches
	byRequest   map[string]*Job      // recent jobs by client request_id
	cmdLog      *tesla.CommandLog    // recent commands sent to the car
}

func (s *Service) http() tesla.HTTPDoer {
	if s.HTTP != nil {
		return s.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func toMap(v any) (map[string]any, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	return m, json.Unmarshal(raw, &m)
}

// FromMap decodes a JSON-shaped map into v (request bodies, stored rows).
func FromMap(m map[string]any, v any) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, v)
}

// ---------------------------------------------------------------- secrets

// Config returns the saved configuration with defaults applied;
// sql.ErrNoRows when none is saved.
func (s *Service) Config() (tesla.Config, error) {
	m, err := s.Store.Secret(s.Key, ConfigSecret)
	if err != nil {
		return tesla.Config{}, err
	}
	var c tesla.Config
	if err := FromMap(m, &c); err != nil {
		return tesla.Config{}, err
	}
	return c.WithDefaults(), nil
}

// SaveConfig merges next over the stored config (empty secrets keep the
// stored ones; GoogleAPIKey "-" removes it), validates and saves it. A
// validation failure is returned as *ValidationError.
func (s *Service) SaveConfig(next tesla.Config) (tesla.Config, error) {
	prev, err := s.Config()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return next, err
	}
	if next.ClientSecret == "" {
		next.ClientSecret = prev.ClientSecret
	}
	if next.GoogleAPIKey == "" {
		next.GoogleAPIKey = prev.GoogleAPIKey
	} else if next.GoogleAPIKey == "-" { // explicit removal
		next.GoogleAPIKey = ""
	}
	next = next.WithDefaults()
	if err := next.Validate(); err != nil {
		return next, &ValidationError{err}
	}
	m, err := toMap(next)
	if err != nil {
		return next, err
	}
	if err := s.Store.SaveSecret(s.Key, ConfigSecret, m); err != nil {
		return next, err
	}
	s.Kick()
	return next, nil
}

// ValidationError marks caller input the service rejected.
type ValidationError struct{ Err error }

func (e *ValidationError) Error() string { return e.Err.Error() }
func (e *ValidationError) Unwrap() error { return e.Err }

// PrivateKey returns the virtual key's private scalar (hex);
// sql.ErrNoRows when none exists.
func (s *Service) PrivateKey() (string, error) {
	m, err := s.Store.Secret(s.Key, KeySecret)
	if err != nil {
		return "", err
	}
	k, _ := m["private_hex"].(string)
	if k == "" {
		return "", sql.ErrNoRows
	}
	return k, nil
}

// KeyResult describes the virtual key after EnsureKey.
type KeyResult struct {
	Created      bool
	PublicKeyPEM string
	Config       *tesla.Config // set when a configuration exists
}

// EnsureKey returns the existing key, or creates one (generated, or
// imported from importPEM) when none exists or rotate is set. A bad PEM is
// a *ValidationError. Signed-command sessions belong to the old key and are
// dropped on change.
func (s *Service) EnsureKey(rotate bool, importPEM string) (KeyResult, error) {
	existing, err := s.PrivateKey()
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return KeyResult{}, err
	}
	if existing != "" && !rotate && importPEM == "" {
		pub, _ := tesla.PublicKeyPEM(existing)
		return KeyResult{PublicKeyPEM: string(pub)}, nil
	}
	var priv string
	if importPEM != "" {
		priv, err = tesla.ImportPEM([]byte(importPEM))
	} else {
		priv, err = tesla.GenerateKey()
	}
	if err != nil {
		return KeyResult{}, &ValidationError{err}
	}
	if err := s.Store.SaveSecret(s.Key, KeySecret, map[string]any{"private_hex": priv, "created": time.Now().Unix()}); err != nil {
		return KeyResult{}, err
	}
	_ = s.Store.Delete("credentials", SessionsSecret)
	pub, _ := tesla.PublicKeyPEM(priv)
	out := KeyResult{Created: true, PublicKeyPEM: string(pub)}
	if cfg, err := s.Config(); err == nil {
		out.Config = &cfg
	}
	return out, nil
}

// Tokens returns the stored owner tokens; sql.ErrNoRows when not connected.
func (s *Service) Tokens() (tesla.Tokens, error) {
	m, err := s.Store.Secret(s.Key, TokensSecret)
	if err != nil {
		return tesla.Tokens{}, err
	}
	var t tesla.Tokens
	return t, FromMap(m, &t)
}

func (s *Service) saveTokens(t tesla.Tokens) error {
	m, err := toMap(t)
	if err != nil {
		return err
	}
	return s.Store.SaveSecret(s.Key, TokensSecret, m)
}

// ForgetTokens disconnects the owner account.
func (s *Service) ForgetTokens() error {
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	err := s.Store.Delete("credentials", TokensSecret)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// tokenSource refreshes and persists owner tokens.
type tokenSource struct {
	s   *Service
	cfg tesla.Config
}

func (ts tokenSource) AccessToken(ctx context.Context) (string, error) {
	s := ts.s
	s.tokenMu.Lock()
	defer s.tokenMu.Unlock()
	t, err := s.Tokens()
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotConnected
	}
	if err != nil {
		return "", err
	}
	now := time.Now()
	if t.Valid(now, 5*time.Minute) {
		return t.AccessToken, nil
	}
	next, err := tesla.Refresh(ctx, s.http(), ts.cfg, t, now)
	if err != nil {
		var te *tesla.TokenError
		if errors.As(err, &te) && te.LoginRequired() {
			s.mu.Lock()
			s.loginNeeded = true
			s.mu.Unlock()
		}
		return "", err
	}
	// The old refresh token is now spent: save the new one before use.
	if err := s.saveTokens(next); err != nil {
		return "", fmt.Errorf("could not save refreshed tesla tokens: %w", err)
	}
	return next.AccessToken, nil
}

func (s *Service) sessionCache() *cache.SessionCache {
	m, err := s.Store.Secret(s.Key, SessionsSecret)
	if err == nil {
		if raw, ok := m["cache"].(string); ok {
			if c, err := cache.Import(strings.NewReader(raw)); err == nil {
				return c
			}
		}
	}
	return cache.New(4)
}

func (s *Service) saveSessionCache(c *cache.SessionCache) {
	var buf bytes.Buffer
	if c.Export(&buf) == nil {
		_ = s.Store.SaveSecret(s.Key, SessionsSecret, map[string]any{"cache": buf.String()})
	}
}

// Client builds a Fleet API client; withKey loads the virtual key and the
// signed-command session cache.
func (s *Service) Client(cfg tesla.Config, withKey bool) (*tesla.Client, error) {
	c := &tesla.Client{Config: cfg, HTTP: s.http(), Tokens: tokenSource{s: s, cfg: cfg}, Places: s.Places(cfg.GoogleAPIKey), PlaceMaxDistanceM: cfg.PlaceMaxDistanceM}
	if withKey {
		k, err := s.PrivateKey()
		if err != nil {
			return nil, errors.New("no virtual key: POST /api/tesla/key first")
		}
		c.PrivateKeyHex = k
		c.Sessions = s.sessionCache()
	}
	c.Log = s.CommandLog()
	return c, nil
}

// CommandLog returns the shared log of commands sent to the car.
func (s *Service) CommandLog() *tesla.CommandLog {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cmdLog == nil {
		s.cmdLog = tesla.NewCommandLog(0)
	}
	return s.cmdLog
}

// Places returns the shared place resolver for this API key.
func (s *Service) Places(key string) *tesla.PlaceResolver {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A new key starts a fresh cache.
	if s.places == nil || s.places.APIKey != key {
		s.places = &tesla.PlaceResolver{HTTP: s.http(), APIKey: key}
	}
	return s.places
}

// CostRate returns the monitor's home electricity rate function.
func (s *Service) CostRate() (tesla.RateFunc, string) {
	m, err := s.Store.Get("settings", "cost_plan")
	if err != nil {
		return nil, ""
	}
	var p automation.CostPlan
	if FromMap(m, &p) != nil || p.Validate() != nil {
		return nil, ""
	}
	cur := p.Currency
	if cur == "" {
		cur = "USD"
	}
	return func(ts int64) float64 {
		_, offset := time.Unix(ts, 0).In(time.Local).Zone()
		return p.RateAt(ts, offset)
	}, cur
}

func (s *Service) homeCheck(radius float64) func(tesla.ChargeSample) bool {
	m, err := s.Store.Secret(s.Key, "location")
	if err != nil {
		return nil
	}
	lat, ok1 := m["latitude"].(float64)
	lng, ok2 := m["longitude"].(float64)
	if !ok1 || !ok2 {
		return nil
	}
	return func(cs tesla.ChargeSample) bool {
		if cs.Lat == nil || cs.Lng == nil {
			return true // no location scope: assume home for non-fast charging
		}
		return tesla.DistanceM(lat, lng, *cs.Lat, *cs.Lng) <= radius
	}
}

// ---------------------------------------------------------------- OAuth

// NewOAuthState mints a one-time state value valid for 15 minutes.
func (s *Service) NewOAuthState() string {
	buf := make([]byte, 24)
	_, _ = rand.Read(buf)
	state := base64.RawURLEncoding.EncodeToString(buf)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.states == nil {
		s.states = map[string]time.Time{}
	}
	now := time.Now()
	for k, exp := range s.states {
		if now.After(exp) {
			delete(s.states, k)
		}
	}
	s.states[state] = now.Add(15 * time.Minute)
	return state
}

// ConsumeOAuthState reports whether state was minted and unexpired, and
// forgets it either way.
func (s *Service) ConsumeOAuthState(state string) bool {
	s.mu.Lock()
	exp, ok := s.states[state]
	delete(s.states, state)
	s.mu.Unlock()
	return state != "" && ok && !time.Now().After(exp)
}

// CompleteLogin exchanges an OAuth code and stores the owner tokens.
func (s *Service) CompleteLogin(ctx context.Context, cfg tesla.Config, code string) (tesla.Tokens, error) {
	t, err := tesla.ExchangeCode(ctx, s.http(), cfg, code, time.Now())
	if err != nil {
		return t, &ExchangeError{err}
	}
	s.tokenMu.Lock()
	err = s.saveTokens(t)
	s.tokenMu.Unlock()
	if err != nil {
		return t, err
	}
	s.mu.Lock()
	s.loginNeeded = false
	s.mu.Unlock()
	s.Kick()
	return t, nil
}

// ExchangeError is a failed OAuth code exchange with Tesla.
type ExchangeError struct{ Err error }

func (e *ExchangeError) Error() string { return e.Err.Error() }
func (e *ExchangeError) Unwrap() error { return e.Err }

// RegisterPartner registers cfg.Domain with the Fleet API and returns
// Tesla's HTTP status and decoded reply.
func (s *Service) RegisterPartner(ctx context.Context, cfg tesla.Config) (int, any, error) {
	token, err := tesla.PartnerToken(ctx, s.http(), cfg)
	if err != nil {
		return 0, nil, err
	}
	body, _ := json.Marshal(map[string]string{"domain": cfg.Domain})
	req, _ := http.NewRequestWithContext(ctx, "POST", cfg.Audience()+"/api/1/partner_accounts", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.http().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	var out any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out, nil
}

// Wake wakes the configured car.
func (s *Service) Wake(ctx context.Context, cfg tesla.Config) error {
	c, _ := s.Client(cfg, false)
	return c.Wake(ctx)
}

// ---------------------------------------------------------------- status

// Status is the /api/tesla/status document.
func (s *Service) Status() map[string]any {
	out := map[string]any{"configured": false}
	cfg, err := s.Config()
	if err == nil {
		out["configured"] = true
		out["vin"] = cfg.VIN
		out["domain"] = cfg.Domain
		out["region"] = cfg.Region
		out["public_key_url"] = cfg.PublicKeyURL()
		out["pairing_url"] = cfg.PairingURL()
		out["redirect_uri"] = cfg.RedirectURI
		out["nav_transport"] = cfg.NavTransport
		out["nav_order_mode"] = cfg.NavOrderMode
		out["nav_stop_delay_seconds"] = cfg.NavStopDelaySeconds
		out["place_max_distance_m"] = tesla.LimitOrDefault(cfg.PlaceMaxDistanceM)
		out["has_google_api_key"] = cfg.GoogleAPIKey != ""
		out["polling_disabled"] = cfg.PollingDisabled
	}
	_, keyErr := s.PrivateKey()
	out["has_key"] = keyErr == nil
	if t, err := s.Tokens(); err == nil {
		out["connected"] = t.RefreshToken != ""
		out["access_expires_at"] = t.ExpiresAt
		out["refresh_token_issued_at"] = t.RefreshedAt
		// Tesla expires refresh tokens three months after issue.
		out["refresh_token_expires_at"] = t.RefreshedAt + 90*24*3600
		out["scope"] = t.Scope
	} else {
		out["connected"] = false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out["login_required"] = s.loginNeeded
	out["vehicle_state"] = s.lastState
	if !s.lastPoll.IsZero() {
		out["last_poll"] = s.lastPoll.Unix()
	}
	if !s.nextPoll.IsZero() {
		out["next_poll"] = s.nextPoll.Unix()
	}
	if s.lastErr != "" {
		out["last_error"] = s.lastErr
	}
	if s.lastSample != nil {
		out["charge"] = s.lastSample
	}
	// Copies: the poller and job runner keep mutating the live values after
	// this lock is released, while the caller encodes the document.
	if s.tracker != nil && s.tracker.Current != nil {
		cur := *s.tracker.Current
		out["active_session"] = &cur
	}
	if s.job != nil {
		job := *s.job
		out["last_navigation"] = &job
	}
	return out
}

// Charge wakes the car and sends a charge command (see tesla.Client.Charge),
// then asks the poller to refresh charge state.
func (s *Service) Charge(ctx context.Context, cmd string, pct int) error {
	if err := tesla.ValidChargeCommand(cmd, pct); err != nil {
		return err
	}
	cfg, err := s.Config()
	if err != nil || cfg.VIN == "" {
		return errors.New("tesla not configured")
	}
	withKey := cfg.NavTransport != tesla.TransportREST
	c, err := s.Client(cfg, withKey)
	if err != nil {
		return err
	}
	if err := c.Wake(ctx); err != nil {
		return fmt.Errorf("wake: %w", err)
	}
	err = c.Charge(ctx, cmd, pct)
	s.Kick()
	return err
}

// LastSample returns the most recent charge-state reading, or nil.
func (s *Service) LastSample() *tesla.ChargeSample {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastSample == nil {
		return nil
	}
	v := *s.lastSample
	return &v
}
