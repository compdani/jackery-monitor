package server

import "github.com/compdani/jackery-monitor/internal/store"

const legacyDeviceKey = "__legacy__"

// These helpers take the store explicitly (callers pass s.Store) so the
// advisor, which runs against a bare *store.Store, shares one implementation.

// deviceSettings loads a per-device settings document. When stored in the
// {"by_device": {...}} shape, by is that map and hasBy is true. Otherwise by
// is nil and legacy is the raw flat document (nil if missing).
func deviceSettings(st *store.Store, docKey string) (by map[string]any, legacy map[string]any, hasBy bool, err error) {
	raw, err := st.Get("settings", docKey)
	if err != nil && !isMissing(err) {
		return nil, nil, false, err
	}
	if m, ok := raw["by_device"].(map[string]any); ok {
		return m, nil, true, nil
	}
	return nil, raw, false, nil
}

// deviceSetting returns one device's entry from a per-device settings document,
// falling back to the raw flat document when no by_device wrapper is present.
func deviceSetting(st *store.Store, docKey, sn string) (map[string]any, error) {
	by, legacy, hasBy, err := deviceSettings(st, docKey)
	if err != nil {
		return nil, err
	}
	if hasBy {
		entry, _ := by[sn].(map[string]any)
		return entry, nil
	}
	return legacy, nil
}

// updateDeviceSetting loads docKey from st, preserves any legacy flat document
// under by_device["__legacy__"], runs update with the current entry at
// by_device[sn] (nil if absent), writes the result back at by_device[sn], and
// persists {"by_device": by}.
func updateDeviceSetting(st *store.Store, docKey, sn string, update func(cur map[string]any) (any, error)) (any, error) {
	by, legacy, hasBy, err := deviceSettings(st, docKey)
	if err != nil {
		return nil, err
	}
	if !hasBy {
		by = map[string]any{}
		if len(legacy) > 0 {
			by[legacyDeviceKey] = legacy
		}
	}
	cur, _ := by[sn].(map[string]any)
	next, err := update(cur)
	if err != nil {
		return nil, err
	}
	by[sn] = next
	if err = st.Put("settings", docKey, "", map[string]any{"by_device": by}); err != nil {
		return nil, err
	}
	return next, nil
}
