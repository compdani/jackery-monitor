package server

import (
	"context"
	"github.com/compdani/jackery-monitor/internal/num"
	"sort"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/store"
)

// chargeController is the per-device scaffolding smart-charge and
// solar-charge share: where the config lives, which decisions are theirs,
// which plug an active config owns, and how the loop visits devices. Each
// controller keeps its own plan/evaluation logic (evaluateSmart,
// evaluateSolar).
type chargeController[C any] struct {
	// key is the per-device settings document and the decisions'
	// "controller" value.
	key string
	// legacyTable tags decisions imported from the pre-PocketBase table.
	legacyTable string
	normalize   func(map[string]any) C
	// activeHost is the plug a stored (raw) config drives; ok is false
	// unless the config is active.
	activeHost func(raw map[string]any) (host string, ok bool)
	// logName labels loop failures; interval and maxBackoff pace the loop.
	logName              string
	interval, maxBackoff time.Duration
}

var smartCharge = chargeController[automation.SmartSettings]{
	key:         "smart_charge",
	legacyTable: "smart_charge_decisions",
	normalize:   automation.NormalizeSmart,
	activeHost: func(raw map[string]any) (string, bool) {
		c := automation.NormalizeSmart(raw)
		return c.Host, c.Mode == "active"
	},
	logName:    "smart-charge",
	interval:   5 * time.Minute,
	maxBackoff: 30 * time.Minute,
}

var solarCharge = chargeController[automation.SolarSettings]{
	key:         "solar_charge",
	legacyTable: "solar_charge_decisions",
	normalize:   automation.NormalizeSolarSettings,
	activeHost: func(raw map[string]any) (string, bool) {
		return str(raw, "kasa_device_host"), raw["mode"] == "active"
	},
	logName:    "solar-charge",
	interval:   30 * time.Second,
	maxBackoff: 10 * time.Minute,
}

// config loads and normalizes sn's config (the flat legacy document when
// the store has no per-device map yet).
func (c chargeController[C]) config(s *Server, sn string) (C, error) {
	raw, err := deviceSetting(s.Store, c.key, sn)
	if err != nil {
		var zero C
		return zero, err
	}
	return c.normalize(raw), nil
}

// saveConfig stores next(current raw entry) as sn's config.
func (c chargeController[C]) saveConfig(s *Server, sn string, next func(cur map[string]any) (C, error)) error {
	_, err := updateDeviceSetting(s.Store, c.key, sn, func(cur map[string]any) (any, error) {
		return next(cur)
	})
	return err
}

// ownsHost reports whether any device's active config drives host.
func (c chargeController[C]) ownsHost(s *Server, host string) bool {
	if host == "" {
		return false
	}
	by, legacy, hasBy, err := deviceSettings(s.Store, c.key)
	if err != nil {
		return false
	}
	owns := func(raw map[string]any) bool {
		h, active := c.activeHost(raw)
		return active && sameHost(h, host)
	}
	if !hasBy {
		return legacy != nil && owns(legacy)
	}
	for _, v := range by {
		m, _ := v.(map[string]any)
		if owns(m) {
			return true
		}
	}
	return false
}

// tick evaluates every configured device, or the active device while the
// config is still a flat legacy document. It returns the last error.
func (c chargeController[C]) tick(s *Server, evaluate func(sn string) error) error {
	by, _, hasBy, err := deviceSettings(s.Store, c.key)
	if err != nil {
		return err
	}
	if !hasBy {
		if sn := s.live.activeSerial(); sn != "" {
			return evaluate(sn)
		}
		return nil
	}
	for sn := range by {
		if sn == legacyDeviceKey {
			continue
		}
		if e := evaluate(sn); e != nil {
			err = e
		}
	}
	return err
}

// loop runs tick until ctx ends, backing off after failures.
func (c chargeController[C]) loop(ctx context.Context, s *Server, tick func(context.Context, int64) error) {
	bo := automation.LoopBackoff{Max: c.maxBackoff}
	for {
		if err := tick(ctx, time.Now().Unix()); err != nil {
			s.Store.App.Logger().Error(c.logName+" tick", "error", err)
			bo.RecordFailure()
		} else {
			bo.Reset()
		}
		timer := time.NewTimer(bo.NextSleep(c.interval))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// history lists sn's decisions from this controller (every device's when sn
// is ""), newest first, made in [since, until) (until 0: no end). limit 0
// returns them all.
func (c chargeController[C]) history(s *Server, sn string, since, until float64, limit int) ([]map[string]any, error) {
	out, err := s.Store.Decisions(store.DecisionFilter{DeviceSN: sn, Controller: c.key, LegacyTable: c.legacyTable, Since: since, Until: until, Limit: limit})
	sort.SliceStable(out, func(i, j int) bool {
		return num.FloatFrom(out[i], "decided_at") > num.FloatFrom(out[j], "decided_at")
	})
	return out, err
}
