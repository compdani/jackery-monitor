package blehw

import (
	"errors"
	"sync"
	"testing"
	"time"
)

// A stop that arrives before the scan records its cancel channel is ignored
// by tinygo; the stop must be repeated until the scan returns.
func TestAwaitScanStopRetriesUntilScanReturns(t *testing.T) {
	var mu sync.Mutex
	var cancel chan struct{}
	calls := 0
	stop := func() error {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if cancel == nil {
			return errors.New("not scanning")
		}
		close(cancel)
		cancel = nil
		return nil
	}
	errc := make(chan error, 1)
	go func() {
		time.Sleep(30 * time.Millisecond) // slow D-Bus setup
		c := make(chan struct{})
		mu.Lock()
		cancel = c
		mu.Unlock()
		<-c
		errc <- nil
	}()
	done := make(chan struct{})
	go func() {
		awaitScanStop(stop, errc, 5*time.Millisecond)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("scan never stopped")
	}
	mu.Lock()
	defer mu.Unlock()
	if calls < 2 {
		t.Fatalf("stop called %d times; the early stop must be retried", calls)
	}
}
