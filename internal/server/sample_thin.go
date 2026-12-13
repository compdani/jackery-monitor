package server

import (
	"sync"

	"github.com/compdani/jackery-monitor/internal/store"
)

// sampleThin condenses readings from devices that report every few seconds
// to one stored reading a minute whose power is the average since the last
// one. Live status, rules and controllers still see every reading; only the
// stored history is thinner. Up to a minute of pending averages is lost on
// shutdown.
type sampleThin struct {
	mu sync.Mutex
	m  map[string]*store.SampleThinner
}

func (t *sampleThin) add(sn string, row map[string]any) []map[string]any {
	if !store.ThinnedDevice(sn) {
		return []map[string]any{row}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.m == nil {
		t.m = map[string]*store.SampleThinner{}
	}
	th := t.m[sn]
	if th == nil {
		th = &store.SampleThinner{SN: sn, Interval: store.ThinInterval}
		t.m[sn] = th
	}
	return th.Add(row)
}
