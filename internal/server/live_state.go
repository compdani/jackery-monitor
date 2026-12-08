package server

import (
	"net/http"
	"sync"
	"time"
)

// deviceRowsTTL bounds how long cached device rows live even without an
// invalidation (writes from another process, e.g. the import CLI).
const deviceRowsTTL = 5 * time.Second

// liveState owns the latest Jackery cloud snapshot and a short-lived cache
// of the persisted "devices" rows that status() and device selection read
// on every realtime tick.
type liveState struct {
	mu       sync.RWMutex
	snapshot map[string]any

	devMu   sync.Mutex
	devRows []map[string]any // never handed out: callers get deep copies
	devAt   time.Time
	devGen  uint64 // bumped by every invalidation
	devLive bool   // record hooks keep the cache coherent; without them it is bypassed
}

func (l *liveState) setSnapshot(snap map[string]any) {
	l.mu.Lock()
	l.snapshot = snap
	l.mu.Unlock()
}

// snapshotCopy returns a shallow copy of the active snapshot.
func (l *liveState) snapshotCopy() map[string]any {
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make(map[string]any, len(l.snapshot))
	for k, v := range l.snapshot {
		out[k] = v
	}
	return out
}

// activeSerial is the serial of the cloud client's active device.
func (l *liveState) activeSerial() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	d, _ := l.snapshot["device"].(map[string]any)
	return str(d, "device_sn")
}

// activeDevice returns the active snapshot's device map (read-only).
func (l *liveState) activeDevice() map[string]any {
	l.mu.RLock()
	defer l.mu.RUnlock()
	d, _ := l.snapshot["device"].(map[string]any)
	return d
}

// activeSelection returns the active device serial and the cloud's
// selected device id.
func (l *liveState) activeSelection() (active, selectedID string) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	d, _ := l.snapshot["device"].(map[string]any)
	cloud, _ := l.snapshot["cloud"].(map[string]any)
	return str(d, "device_sn"), str(cloud, "selected_device_id")
}

// enableDeviceCache turns on caching once invalidation hooks are bound.
func (l *liveState) enableDeviceCache() {
	l.devMu.Lock()
	l.devLive = true
	l.devMu.Unlock()
}

// invalidateDevices drops cached device rows after a devices write.
func (l *liveState) invalidateDevices() {
	l.devMu.Lock()
	l.devGen++
	l.devRows = nil
	l.devMu.Unlock()
}

// deviceRows returns every persisted devices row, from the cache when it is
// fresh. Rows are deep copies the caller may mutate.
func (s *Server) deviceRows() ([]map[string]any, error) {
	l := &s.live
	l.devMu.Lock()
	if l.devLive && l.devRows != nil && time.Since(l.devAt) < deviceRowsTTL {
		rows := cloneRows(l.devRows)
		l.devMu.Unlock()
		return rows, nil
	}
	gen, cache := l.devGen, l.devLive
	l.devMu.Unlock()
	rows, err := s.Store.List("devices", "", 0, 0)
	if err != nil || !cache {
		return rows, err
	}
	l.devMu.Lock()
	defer l.devMu.Unlock()
	// A write landed while loading: these rows may predate it.
	if gen == l.devGen {
		l.devRows, l.devAt = rows, time.Now()
	}
	return cloneRows(rows), nil
}

// findDeviceRow resolves a view id (serial or cloud device id) to its
// persisted row: by key first, then by device_id/device_sn among rows.
func (s *Server) findDeviceRow(view string, rows []map[string]any) map[string]any {
	if v, e := s.Store.Get("devices", view); e == nil {
		return v
	}
	for _, row := range rows {
		if d, ok := row["device"].(map[string]any); ok && (str(d, "device_id") == view || str(d, "device_sn") == view) {
			return row
		}
	}
	return nil
}

// statusView is the device a status request views: the view_device_id
// query, else its cookie, else the server-side selection.
func (s *Server) statusView(r *http.Request, rows []map[string]any) string {
	view := r.URL.Query().Get("view_device_id")
	if view == "" {
		if c, e := r.Cookie("view_device_id"); e == nil {
			view = c.Value
		}
	}
	if view == "" {
		view = s.selectedSerialFrom(r, rows)
	}
	return view
}

// viewedDevice is the device map status(r) would report (before alias
// decoration), without building the status document. Handlers that only
// need the viewed device or its serial use it.
func (s *Server) viewedDevice(r *http.Request) map[string]any {
	rows, err := s.deviceRows()
	if err != nil {
		rows = nil
	}
	if view := s.statusView(r, rows); view != "" {
		if cached := s.findDeviceRow(view, rows); cached != nil {
			if d, ok := cached["device"]; ok {
				device, _ := d.(map[string]any)
				return device
			}
		}
	}
	return s.live.activeDevice()
}

// viewedSerial is the device_sn status(r) would report.
func (s *Server) viewedSerial(r *http.Request) string {
	return str(s.viewedDevice(r), "device_sn")
}

func cloneRows(rows []map[string]any) []map[string]any {
	out := make([]map[string]any, len(rows))
	for i, row := range rows {
		out[i] = cloneJSONMap(row)
	}
	return out
}

// cloneJSONMap deep-copies a decoded JSON object (maps, slices, scalars).
func cloneJSONMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneJSONValue(v)
	}
	return out
}

func cloneJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneJSONMap(t)
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = cloneJSONValue(x)
		}
		return out
	default:
		return v
	}
}
