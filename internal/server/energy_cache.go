package server

import (
	"bytes"
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/pocketbase/pocketbase/core"
)

const energyFreshFor = 30 * time.Second
const energyMaxStale = 5 * time.Minute

type energyReadCache struct {
	mu         sync.Mutex
	entries    map[string]*energyReadEntry
	lastTotals map[string][]byte
	generation uint64
}
type energyReadEntry struct {
	expires time.Time
	at      time.Time
	value   *energyValue
	failure *energyValue
	flight  *energyFlight
}
type energyValue struct {
	status int
	header http.Header
	body   []byte
}
type energyFlight struct {
	done       chan struct{}
	value      *energyValue
	generation uint64
}
type energyResponse struct {
	header http.Header
	bytes.Buffer
	status int
}

func (w *energyResponse) Header() http.Header    { return w.header }
func (w *energyResponse) WriteHeader(status int) { w.status = status }
func (w *energyResponse) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.Buffer.Write(b)
}

// Workers outlive an individual HTTP request, but not the server. The wait
// group also lets shutdown finish active transactions before closing SQLite.
type energyWorkers struct {
	once    sync.Once
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	stopped bool
}

func (s *Server) initEnergyWorkers() {
	s.energyWork.once.Do(func() {
		s.energyWork.ctx, s.energyWork.cancel = context.WithCancel(context.Background())
		s.Store.App.OnTerminate().BindFunc(func(e *core.TerminateEvent) error { s.stopEnergyWorkers(); return e.Next() })
	})
}
func (s *Server) stopEnergyWorkers() {
	s.initEnergyWorkers()
	c := &s.energyWork
	c.mu.Lock()
	c.stopped = true
	c.cancel()
	c.mu.Unlock()
	c.wg.Wait()
}
func (s *Server) startEnergyWork(work func(context.Context)) bool {
	s.initEnergyWorkers()
	c := &s.energyWork
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return false
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		ctx, cancel := context.WithTimeout(c.ctx, 2*time.Minute)
		defer cancel()
		work(ctx)
	}()
	return true
}

func (s *Server) energyRead(w http.ResponseWriter, r *http.Request) bool {
	return s.readEnergy(w, r, false)
}

// Realtime always uses available data, including on a cold cache.
func (s *Server) energyReadAvailable(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/energy/devices" || r.URL.Path == "/api/devices" {
		return s.energy(w, r)
	}
	return s.readEnergy(w, r, true)
}
func (s *Server) readEnergy(w http.ResponseWriter, r *http.Request, available bool) bool {
	sn := s.energySerial(r, nil)
	key := r.URL.Path + "?" + r.URL.Query().Encode() + "|" + sn
	c := &s.energyReads
	for {
		c.mu.Lock()
		if c.entries == nil {
			c.entries = map[string]*energyReadEntry{}
		}
		entry := c.entries[key]
		if entry == nil {
			// Drop idle ranges and devices; active ones refresh well within this.
			for k, e := range c.entries {
				if e.flight == nil && time.Since(e.expires) > energyMaxStale {
					delete(c.entries, k)
				}
			}
			entry = &energyReadEntry{}
			c.entries[key] = entry
		}
		now := time.Now()
		if entry.flight == nil && (entry.expires.IsZero() || now.After(entry.expires) || (!available && entry.value == nil && entry.failure != nil && entry.failure.status == http.StatusAccepted)) {
			flight := &energyFlight{done: make(chan struct{}), generation: c.generation}
			entry.flight = flight
			copy := r.Clone(context.Background())
			u := *r.URL
			copy.URL = &u
			q := u.Query()
			if sn != "" {
				q.Set("device_sn", sn)
			}
			copy.URL.RawQuery = q.Encode()
			if !s.startEnergyWork(func(ctx context.Context) {
				response := &energyResponse{header: make(http.Header)}
				s.energyReadNow(response, copy.WithContext(ctx))
				value := &energyValue{status: response.status, header: response.header, body: append([]byte(nil), response.Bytes()...)}
				if ctx.Err() != nil {
					value = &energyValue{status: http.StatusServiceUnavailable}
				}
				c.mu.Lock()
				flight.value = value
				valid := c.generation == flight.generation && c.entries[key] == entry
				if valid {
					entry.flight = nil
					if value.status == http.StatusOK {
						entry.value = value
						entry.at = time.Now()
						entry.expires = entry.at.Add(energyFreshFor)
					} else {
						// Last good data remains usable to realtime and within the HTTP stale cap.
						// Backoff failed refreshes so repeated status ticks cannot pile up work.
						entry.expires = time.Now().Add(time.Second)
						entry.failure = value

					}
					// Only the plain totals are pushed; a ?months=N body is a larger,
					// on-demand variant of the same path.
					if value.status == http.StatusOK && copy.URL.Path == "/api/energy/totals" && q.Get("months") == "" {
						if c.lastTotals == nil {
							c.lastTotals = map[string][]byte{}
						}
						c.lastTotals[sn] = value.body
						s.publishEnergy(sn, value.body)
					}
				}
				close(flight.done)
				c.mu.Unlock()
				if valid {
					s.wakeRealtime()
				}
			}) {
				entry.flight = nil
				flight.value = &energyValue{status: http.StatusServiceUnavailable}
				entry.failure = flight.value
				entry.expires = now.Add(time.Second)
				close(flight.done)
			}
		}
		flight := entry.flight
		value := entry.value
		if value != nil && (available || now.Sub(entry.at) <= energyMaxStale) {
			c.mu.Unlock()
			return writeEnergyValue(w, value)
		}
		if available {
			c.mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			return true
		}
		if flight == nil {
			// A failed refresh has a short retry backoff. Never serve data beyond
			// the HTTP stale cap, even when that refresh failed.
			failure := entry.failure
			c.mu.Unlock()
			return writeEnergyValue(w, failure)
		}
		c.mu.Unlock()
		select {
		case <-r.Context().Done():
			return true
		case <-flight.done:
		}
		c.mu.Lock()
		valid := c.generation == flight.generation
		value = flight.value
		c.mu.Unlock()
		if valid {
			return writeEnergyValue(w, value)
		}
		// Invalidated in-flight data is discarded, even for its original waiters.
	}
}
func writeEnergyValue(w http.ResponseWriter, value *energyValue) bool {
	if value == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return true
	}
	for k, vs := range value.header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(value.status)
	_, _ = w.Write(value.body)
	return true
}
func (c *energyReadCache) invalidate() {
	c.mu.Lock()
	c.generation++
	c.entries = nil
	c.lastTotals = nil
	c.mu.Unlock()
}
