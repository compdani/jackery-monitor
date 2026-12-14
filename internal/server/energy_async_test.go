package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/compdani/jackery-monitor/internal/store"
	"github.com/pocketbase/dbx"
	"github.com/pocketbase/pocketbase/apis"
	"github.com/pocketbase/pocketbase/tools/subscriptions"
)

func finishServerEnergyBuild(t *testing.T, s *Server, sn string) {
	t.Helper()
	for i := 0; i < 10000; i++ {
		err := s.Store.EnsureEnergyRollups(sn)
		if err == nil {
			return
		}
		if !errors.Is(err, store.ErrEnergyBuilding) {
			t.Fatal(err)
		}
	}
	t.Fatal("build did not finish")
}
func waitLiveHistory(t *testing.T, s *Server, sn string) {
	t.Helper()
	s.liveHistory(sn)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		s.liveHistories.mu.Lock()
		entry := s.liveHistories.rows[sn]
		done := entry != nil && !entry.refreshing
		s.liveHistories.mu.Unlock()
		if done {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("live history did not finish")
}

// Gate a real SQL chart read after SQLite has selected its rows. This lets the
// tests order refresh, correction and cancellation without timing assumptions.
func gateEnergyChart(t *testing.T, s *Server) (<-chan context.Context, chan struct{}, *atomic.Int32) {
	t.Helper()
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	calls := &atomic.Int32{}
	var once sync.Once
	s.Store.App.ConcurrentDB().(*dbx.DB).QueryLogFunc = func(ctx context.Context, _ time.Duration, query string, _ *sql.Rows, _ error) {
		if strings.Contains(query, "AS battery_pct") {
			calls.Add(1)
			once.Do(func() {
				started <- ctx
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
		}
	}
	// Cleanups run before database shutdown; release a worker even on failure.
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	return started, release, calls
}
func seedAsyncChart(t *testing.T, s *Server) string {
	t.Helper()
	sn := "async"
	now := float64(time.Now().Unix())
	if err := s.Store.Put("samples", "async", sn, map[string]any{"ts": now, "bucket": now, "output_wh": 10.0}); err != nil {
		t.Fatal(err)
	}
	finishServerEnergyBuild(t, s, sn)
	return "/api/energy/history?hours=24&device_sn=" + sn
}
func readChart(s *Server, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	s.energyRead(w, httptest.NewRequest("GET", path, nil))
	return w
}
func cacheEntry(s *Server, path string) *energyReadEntry {
	u, _ := url.Parse(path)
	return s.energyReads.entries[u.Path+"?"+u.Query().Encode()+"|async"]
}

func TestEnergyStaleRefreshAndCap(t *testing.T) {
	for _, age := range []time.Duration{time.Minute, 6 * time.Minute} {
		t.Run(age.String(), func(t *testing.T) {
			s, _ := testServer(t)
			path := seedAsyncChart(t, s)
			if w := readChart(s, path); w.Code != 200 {
				t.Fatal(w.Code)
			}
			s.energyReads.mu.Lock()
			entry := cacheEntry(s, path)
			entry.at = time.Now().Add(-age)
			entry.expires = time.Now().Add(-time.Second)
			s.energyReads.mu.Unlock()
			started, release, calls := gateEnergyChart(t, s)
			done := make(chan *httptest.ResponseRecorder, 1)
			go func() { done <- readChart(s, path) }()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("no refresh")
			}
			if age < energyMaxStale {
				select {
				case w := <-done:
					if w.Code != 200 {
						t.Fatal(w.Code)
					}
				case <-time.After(time.Second):
					t.Fatal("stale blocked")
				}
				for i := 0; i < 10; i++ {
					w := readChart(s, path)
					if w.Code != 200 {
						t.Fatal(w.Code)
					}
				}
				if calls.Load() != 1 {
					t.Fatal("refreshes", calls.Load())
				}
			} else {
				select {
				case <-done:
					t.Fatal("served beyond stale cap")
				default:
				}
			}
			close(release)
			if age > energyMaxStale {
				select {
				case w := <-done:
					if w.Code != 200 {
						t.Fatal(w.Code)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("fresh response blocked")
				}
			}
		})
	}
}
func TestEnergyRefreshSurvivesRequestCancellation(t *testing.T) {
	s, _ := testServer(t)
	path := seedAsyncChart(t, s)
	started, release, _ := gateEnergyChart(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.energyRead(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil).WithContext(ctx))
	}()
	var refreshCtx context.Context
	select {
	case refreshCtx = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no refresh")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled reader blocked")
	}
	if refreshCtx.Err() != nil {
		t.Fatal("request cancelled worker")
	}
	close(release)
	if w := readChart(s, path); w.Code != 200 {
		t.Fatal(w.Code)
	}
}
func TestEnergyInvalidationDiscardsInflightRefresh(t *testing.T) {
	s, _ := testServer(t)
	path := seedAsyncChart(t, s)
	started, release, calls := gateEnergyChart(t, s)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- readChart(s, path) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no refresh")
	}
	now := float64(time.Now().Unix())
	if err := s.Store.Put("samples", "async", "async", map[string]any{"ts": now, "bucket": now, "output_wh": 99.0}); err != nil {
		t.Fatal(err)
	}
	s.energyReads.invalidate()
	close(release)
	select {
	case w := <-done:
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"output_wh":99`) {
			t.Fatal(w.Code, w.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("read blocked")
	}
	if calls.Load() != 2 {
		t.Fatal("obsolete response was reused", calls.Load())
	}
}
func TestRealtimeSlowChartDoesNotBlockStatus(t *testing.T) {
	s, h := testServer(t)
	path := seedAsyncChart(t, s)
	token := contractToken(t, h)
	started, release, _ := gateEnergyChart(t, s)
	req := httptest.NewRequest("GET", "/api/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	client := &bufferedRealtimeClient{subscriptions.NewDefaultClient(), make(chan subscriptions.Message, 10)}
	client.Set(apis.RealtimeClientAuthKey, s.user(req))
	client.Subscribe("monitor.data")
	client.Subscribe("monitor.query." + url.PathEscape(path))
	s.Store.App.SubscriptionsBroker().Register(client)
	defer s.Store.App.SubscriptionsBroker().Unregister(client.Id())
	done := make(chan struct{})
	go func() { s.pushRealtimeData(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cold chart delayed status")
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("chart not scheduled")
	}
	select {
	case <-client.messages:
	case <-time.After(time.Second):
		t.Fatal("no live status")
	}
	// A second device's cold live history and another push also stay nonblocking.
	s.liveHistory("another")
	s.pushRealtimeData(context.Background())
	close(release)
}

func TestEnergyFailedRefreshKeepsStalenessCap(t *testing.T) {
	s, _ := testServer(t)
	path := seedAsyncChart(t, s)
	if w := readChart(s, path); w.Code != 200 {
		t.Fatal(w.Code)
	}
	s.energyReads.mu.Lock()
	entry := cacheEntry(s, path)
	entry.at = time.Now().Add(-6 * time.Minute)
	original := entry.at
	entry.expires = time.Now().Add(-time.Second)
	s.energyReads.mu.Unlock()
	// Only this test's temporary materialization is removed.
	if _, err := s.Store.App.DB().NewQuery("DROP TABLE energy_minutes").Execute(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if w := readChart(s, path); w.Code != 500 {
			t.Fatal("served over-age data after error", w.Code, w.Body.String())
		}
	}
	s.energyReads.mu.Lock()
	defer s.energyReads.mu.Unlock()
	if !entry.at.Equal(original) {
		t.Fatal("failed refresh extended successful-data age")
	}
}
func TestLiveHistorySlowDeviceDoesNotBlockOtherDevices(t *testing.T) {
	s, _ := testServer(t)
	seedAsyncChart(t, s)
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	var once sync.Once
	s.Store.App.ConcurrentDB().(*dbx.DB).QueryLogFunc = func(ctx context.Context, _ time.Duration, q string, _ *sql.Rows, _ error) {
		if strings.Contains(q, "CASE WHEN has_input_w THEN input_w END") {
			once.Do(func() {
				started <- ctx
				select {
				case <-release:
				case <-ctx.Done():
				}
			})
		}
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	s.liveHistory("async")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("live query not scheduled")
	}
	done := make(chan struct{})
	go func() { s.liveHistory("another"); s.liveHistory("async"); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("a live query held the cache mutex")
	}
	close(release)
}
func TestEnergyShutdownCancelsRefresh(t *testing.T) {
	s, _ := testServer(t)
	path := seedAsyncChart(t, s)
	started, _, _ := gateEnergyChart(t, s)
	w := httptest.NewRecorder()
	s.energyReadAvailable(w, httptest.NewRequest("GET", path, nil))
	if w.Code != 202 {
		t.Fatal(w.Code)
	}
	var workerCtx context.Context
	select {
	case workerCtx = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("worker not scheduled")
	}
	done := make(chan struct{})
	go func() { s.stopEnergyWorkers(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not stop worker")
	}
	if workerCtx.Err() == nil {
		t.Fatal("refresh survived shutdown")
	}
}

// Opening many ranges must not grow the cache forever, nor drop active ones.
func TestEnergyCachePrunesIdleEntries(t *testing.T) {
	s, _ := testServer(t)
	path := seedAsyncChart(t, s)
	for _, hours := range []string{"6", "168"} {
		if w := readChart(s, "/api/energy/history?hours="+hours+"&device_sn=async"); w.Code != 200 {
			t.Fatal(w.Code)
		}
	}
	s.energyReads.mu.Lock()
	cacheEntry(s, "/api/energy/history?hours=6&device_sn=async").expires = time.Now().Add(-time.Hour)
	s.energyReads.mu.Unlock()
	if w := readChart(s, path); w.Code != 200 {
		t.Fatal(w.Code)
	}
	s.energyReads.mu.Lock()
	defer s.energyReads.mu.Unlock()
	if len(s.energyReads.entries) != 2 || cacheEntry(s, "/api/energy/history?hours=168&device_sn=async") == nil {
		t.Fatal(len(s.energyReads.entries))
	}
}

// A multi-day dirty range must not turn decision details or AI samples into errors.
func TestEnergyBucketsAnswerWhileBuilding(t *testing.T) {
	s, _ := testServer(t)
	const start = 1794700800.0
	for i, wh := range []float64{1, 2, 3} {
		ts := start + float64(i)*86400
		if err := s.Store.Put("samples", store.SampleKey("build", ts), "build", map[string]any{"ts": ts, "bucket": ts, "output_wh": wh}); err != nil {
			t.Fatal(err)
		}
	}
	building, err := s.energyBuckets("build", start, 600, start+2*86400+60)
	if err != nil || len(building) != 3 {
		t.Fatal(building, err)
	}
	if err := s.Store.EnsureEnergyRollups("build"); !errors.Is(err, store.ErrEnergyBuilding) {
		t.Fatal("fixture finished building too early", err)
	}
}

func TestPackMinutesLoopBackfillsAndStops(t *testing.T) {
	s, _ := testServer(t)
	const start = 1794700800.0
	for i, sn := range []string{"known", "orphan"} {
		for _, ts := range []float64{start, start + 86400} {
			if err := s.Store.Put("battery_packs", sn+time.Unix(int64(ts), 0).String(), sn, map[string]any{"ts": ts, "packs": []any{map[string]any{"rb": float64(i)}}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := s.Store.Put("devices", "known", "known", map[string]any{"device": map[string]any{"device_sn": "known"}}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { s.PackMinutesLoop(ctx); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for _, sn := range []string{"known", "orphan"} {
		for {
			if state, err := s.Store.Get("settings", "pack_ready:"+sn); err == nil && state["ready"] == true {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("not backfilled", sn)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not stop")
	}
}

// A calendar-months read shares the totals path but must not replace the
// totals pushed to dashboards.
func TestMonthsReadDoesNotReplacePushedTotals(t *testing.T) {
	s, _ := testServer(t)
	now := float64(time.Now().Unix())
	if err := s.Store.Put("samples", "months", "M", map[string]any{"ts": now, "bucket": now, "output_wh": 10.0, "transfer_in_wh": 4.0}); err != nil {
		t.Fatal(err)
	}
	read := func(query string) map[string]any {
		t.Helper()
		for i := 0; i < 100; i++ {
			w := httptest.NewRecorder()
			s.energyRead(w, httptest.NewRequest("GET", "/api/energy/totals?device_sn=M"+query, nil))
			if w.Code == 202 {
				continue
			}
			var v map[string]any
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
				t.Fatal(w.Code, w.Body.String())
			}
			return v
		}
		t.Fatal("still building")
		return nil
	}
	read("")
	months, _ := read("&months=2")["months"].([]any)
	if len(months) != 2 || months[0].(map[string]any)["transfer_in_wh"] != 4.0 {
		t.Fatal(months)
	}
	s.energyReads.mu.Lock()
	defer s.energyReads.mu.Unlock()
	if body := string(s.energyReads.lastTotals["M"]); body == "" || strings.Contains(body, `"months"`) {
		t.Fatal("pushed totals:", body)
	}
}
