package teslasvc

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/compdani/jackery-monitor/internal/tesla"
)

// Job is one navigation batch sent (or being sent) to the car.
type Job struct {
	ID        string `json:"id"`
	RequestID string `json:"request_id,omitempty"` // client's idempotency key
	// Supersedes is the request_id of the batch this one replaces.
	Supersedes string             `json:"supersedes_request_id,omitempty"`
	Status     string             `json:"status"` // running, done, failed; "unknown" if the server restarted mid-send
	Started    int64              `json:"started"`
	Finished   int64              `json:"finished,omitempty"`
	Stops      []tesla.Stop       `json:"stops"`
	Results    []tesla.StopResult `json:"results,omitempty"`
	Error      string             `json:"error,omitempty"`
	Options    map[string]string  `json:"options"`
}

// SendFunc sends a batch with a woken client.
type SendFunc func(context.Context, *tesla.Client) ([]tesla.StopResult, error)

// ErrBusy means another navigation batch is being sent.
var ErrBusy = errors.New("another navigation batch is being sent")

// ValidRequestID reports whether v is an acceptable client idempotency key.
func ValidRequestID(v string) bool {
	if len(v) < 8 || len(v) > 64 {
		return false
	}
	for _, r := range v {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// NavOverrides applies the per-request transport, place distance limit and
// stop delay from a request body.
func NavOverrides(cfg tesla.Config, b map[string]any) (tesla.Config, error) {
	if v, _ := b["transport"].(string); v != "" {
		if v != tesla.TransportSigned && v != tesla.TransportREST {
			return cfg, fmt.Errorf("transport must be one of %s", strings.Join([]string{tesla.TransportSigned, tesla.TransportREST}, ", "))
		}
		cfg.NavTransport = v
	}
	if v, ok := b["max_distance_m"]; ok && v != nil {
		f, ok := v.(float64)
		if !ok || f < 5 || f > 200 {
			return cfg, errors.New("max_distance_m must be from 5 to 200")
		}
		cfg.PlaceMaxDistanceM = f
	}
	if v, ok := b["stop_delay_seconds"]; ok && v != nil {
		f, ok := v.(float64)
		if !ok || f < 0 || f > tesla.MaxStopDelaySeconds || f != float64(int(f)) {
			return cfg, fmt.Errorf("stop_delay_seconds must be a whole number from 0 to %d", tesla.MaxStopDelaySeconds)
		}
		// 0 is allowed here (no pause), unlike the saved setting.
		cfg.NavStopDelaySeconds = int(f)
		if f == 0 {
			cfg.NavStopDelaySeconds = -1
		}
	}
	return cfg, nil
}

// LastJob returns a copy of the most recent job, if any.
func (s *Service) LastJob() *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job == nil {
		return nil
	}
	out := *s.job
	return &out
}

// Track remembers job under its request_id (bounded to ~200 entries), so a
// retried request reports it instead of sending again.
func (s *Service) Track(job *Job) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trackLocked(job)
}

func (s *Service) trackLocked(job *Job) {
	if job.RequestID == "" {
		return
	}
	if s.byRequest == nil || len(s.byRequest) > 200 {
		s.byRequest = map[string]*Job{}
	}
	s.byRequest[job.RequestID] = job
}

// FindJob finds a navigation job by id or request_id: in memory, else in
// the stored events. A stored job still "running" that this process is not
// running was interrupted by a restart; its outcome is "unknown".
func (s *Service) FindJob(id, rid string) *Job {
	s.mu.Lock()
	if j := s.job; j != nil && ((id != "" && j.ID == id) || (rid != "" && j.RequestID == rid)) {
		out := *j
		s.mu.Unlock()
		return &out
	}
	if rid != "" {
		if j, ok := s.byRequest[rid]; ok {
			out := *j
			s.mu.Unlock()
			return &out
		}
	}
	s.mu.Unlock()
	key := "tesla_nav:" + id
	if rid != "" {
		key = "tesla_nav_req:" + rid
	}
	m, err := s.Store.Get("events", key)
	if err != nil {
		return nil
	}
	var j Job
	if FromMap(m, &j) != nil {
		return nil
	}
	if j.Status == "running" {
		j.Status = "unknown"
		j.Error = "the server restarted while sending; check the car before resending"
	}
	return &j
}

// Start reserves the command slot, records job as running (in memory and
// in the store, so a lookup after a restart reports "unknown" rather than
// "never sent") and returns the job and the function that sends it. The
// caller must call run exactly once, inline or in a goroutine; it returns the
// finished job.
func (s *Service) Start(cfg tesla.Config, stops []tesla.Stop, opts map[string]string, rid, supersedes string, send SendFunc) (*Job, func() Job, error) {
	buf := make([]byte, 6)
	_, _ = rand.Read(buf)
	job := &Job{ID: base64.RawURLEncoding.EncodeToString(buf), RequestID: rid, Supersedes: supersedes, Status: "running", Started: time.Now().Unix(), Stops: stops, Options: opts}
	if !s.cmdMu.TryLock() {
		return nil, nil, ErrBusy
	}
	s.mu.Lock()
	s.job = job
	s.trackLocked(job)
	started := *job
	s.mu.Unlock()
	s.recordJob(cfg.VIN, started)
	delay := time.Duration(max(cfg.NavStopDelaySeconds, 0)) * time.Second
	run := func() Job {
		defer s.cmdMu.Unlock()
		// Not tied to the HTTP request: the phone can return to Flex while
		// the car wakes. Allow for the pauses between stops.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute+time.Duration(len(stops))*delay)
		defer cancel()
		results, err := s.send(ctx, cfg, delay, send)
		s.mu.Lock()
		finishJob(job, results, err)
		snapshot := *job
		s.mu.Unlock()
		s.recordJob(cfg.VIN, snapshot)
		return snapshot
	}
	return &started, run, nil
}

// finishJob records the send outcome: done, or failed with the first real
// stop error (stops "not sent" because of another failure are not counted).
func finishJob(job *Job, results []tesla.StopResult, err error) {
	job.Results, job.Finished = results, time.Now().Unix()
	job.Status = "done"
	if err != nil {
		job.Status, job.Error = "failed", err.Error()
		return
	}
	failed := 0
	for _, res := range results {
		if res.OK {
			continue
		}
		job.Status = "failed"
		if strings.HasPrefix(res.Error, "not sent:") {
			continue // a consequence of another stop's failure
		}
		failed++
		if job.Error == "" {
			job.Error = fmt.Sprintf("stop %d: %s", res.Index+1, res.Error)
		}
	}
	if failed > 1 {
		job.Error += fmt.Sprintf(" (and %d more stops)", failed-1)
	}
}

// recordJob stores job by job ID and by request ID, both of which the app
// may look up.
func (s *Service) recordJob(vin string, job Job) {
	m, err := toMap(job)
	if err != nil {
		return
	}
	_ = s.Store.Put("events", "tesla_nav:"+job.ID, vin, m)
	if job.RequestID != "" {
		_ = s.Store.Put("events", "tesla_nav_req:"+job.RequestID, vin, m)
	}
}

func (s *Service) send(ctx context.Context, cfg tesla.Config, delay time.Duration, send SendFunc) ([]tesla.StopResult, error) {
	c, err := s.Client(cfg, cfg.NavTransport == tesla.TransportSigned)
	if err != nil {
		return nil, err
	}
	c.StopDelay = delay
	wctx, cancel := context.WithTimeout(ctx, 75*time.Second)
	err = c.Wake(wctx)
	cancel()
	if err != nil {
		return nil, err
	}
	results, err := send(ctx, c)
	if c.Sessions != nil {
		s.saveSessionCache(c.Sessions)
	}
	return results, err
}

// StopPlaces is one stop's address lookup for the app to confirm.
type StopPlaces struct {
	Index      int           `json:"index"`
	Match      *tesla.Place  `json:"match,omitempty"`
	Candidates []tesla.Place `json:"candidates"`
	Error      string        `json:"error,omitempty"`
	// Source of the match: "correction" (the driver's earlier pick for
	// this pin) or "nearest".
	Source       string `json:"source,omitempty"`
	CorrectionID string `json:"correction_id,omitempty"`
	// Confident: the nearest address is clearly the one; otherwise the
	// app asks the driver to check. Nearby: addresses within the limit.
	Confident bool `json:"confident"`
	Nearby    int  `json:"nearby"`
}

// ResolvePlaces looks up each stop's nearby addresses without sending
// anything: the match a places route would use (if any is within the
// limit) and the nearest candidates, for the app to let the user pick.
func (s *Service) ResolvePlaces(ctx context.Context, cfg tesla.Config, stops []tesla.Stop, useCorrections bool) []StopPlaces {
	limit := tesla.LimitOrDefault(cfg.PlaceMaxDistanceM)
	resolver := s.Places(cfg.GoogleAPIKey)
	out := make([]StopPlaces, len(stops))
	for i, st := range stops {
		out[i] = StopPlaces{Index: i, Candidates: []tesla.Place{}}
		cands, err := resolver.Candidates(ctx, st)
		if err != nil {
			out[i].Error = err.Error()
			continue
		}
		out[i].Candidates = cands
		out[i].Confident, out[i].Nearby = tesla.Confidence(cands, limit)
		if useCorrections {
			if c, err := s.Store.FindPlaceCorrection(st.Lat, st.Lng); err == nil && c != nil {
				pl := tesla.Place{ID: c.PlaceID, Address: c.Address, Lat: c.Lat, Lng: c.Lng,
					DistanceM: math.Round(tesla.DistanceM(st.Lat, st.Lng, c.Lat, c.Lng)*10) / 10}
				out[i].Match, out[i].Source, out[i].CorrectionID, out[i].Confident = &pl, "correction", c.ID, true
				continue
			}
		}
		if m, err := resolver.Match(ctx, st, limit); err == nil {
			out[i].Match, out[i].Source = &m, "nearest"
		} else {
			out[i].Error = err.Error()
			out[i].Confident = false
		}
	}
	return out
}
