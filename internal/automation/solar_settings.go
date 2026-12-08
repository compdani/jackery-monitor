package automation

// SolarSettings is the normalized solar-charge config: exactly the fixed key
// set NormalizeSolar produces, so it encodes to the same JSON. The planner
// and gates still take the map form (Map) for their stored-config contract.
//
// Wire contract: mirrored by SolarChargeConfig in ui/src/lib/types.ts and
// pinned by internal/server/testdata/wire_contract.json.
type SolarSettings struct {
	Mode                     string  `json:"mode"` // off | test | active
	KasaDeviceHost           *string `json:"kasa_device_host"`
	CarLoadW                 float64 `json:"car_load_w"`
	ComfortHighPct           float64 `json:"comfort_high_pct"`
	ComfortLowPct            float64 `json:"comfort_low_pct"`
	MinHoldS                 float64 `json:"min_hold_s"`
	SurplusBufferW           float64 `json:"surplus_buffer_w"`
	OnHysteresisPP           float64 `json:"on_hysteresis_pp"`
	SafetyMarginPP           float64 `json:"safety_margin_pp"`
	NoLoadVerifyDelayS       float64 `json:"no_load_verify_delay_s"`
	NoLoadThresholdW         float64 `json:"no_load_threshold_w"`
	NoLoadCooldownS          float64 `json:"no_load_cooldown_s"`
	InverterProtectLoadW     float64 `json:"inverter_protect_load_w"`
	InverterProtectCooldownS float64 `json:"inverter_protect_cooldown_s"`
	MaxSystemLoadW           float64 `json:"max_system_load_w"`
	BalanceEveryDays         float64 `json:"balance_every_days"`
	BalanceTargetMainPct     float64 `json:"balance_target_main_pct"`
	BalanceSpreadTriggerPP   float64 `json:"balance_spread_trigger_pp"`
	BalanceMaxWindowDays     float64 `json:"balance_max_window_days"`
}

// NormalizeSolarSettings is NormalizeSolar as a typed value.
func NormalizeSolarSettings(raw map[string]any) SolarSettings {
	m := NormalizeSolar(raw)
	f := func(k string) float64 { v, _ := m[k].(float64); return v }
	c := SolarSettings{
		Mode:                     m["mode"].(string),
		CarLoadW:                 f("car_load_w"),
		ComfortHighPct:           f("comfort_high_pct"),
		ComfortLowPct:            f("comfort_low_pct"),
		MinHoldS:                 f("min_hold_s"),
		SurplusBufferW:           f("surplus_buffer_w"),
		OnHysteresisPP:           f("on_hysteresis_pp"),
		SafetyMarginPP:           f("safety_margin_pp"),
		NoLoadVerifyDelayS:       f("no_load_verify_delay_s"),
		NoLoadThresholdW:         f("no_load_threshold_w"),
		NoLoadCooldownS:          f("no_load_cooldown_s"),
		InverterProtectLoadW:     f("inverter_protect_load_w"),
		InverterProtectCooldownS: f("inverter_protect_cooldown_s"),
		MaxSystemLoadW:           f("max_system_load_w"),
		BalanceEveryDays:         f("balance_every_days"),
		BalanceTargetMainPct:     f("balance_target_main_pct"),
		BalanceSpreadTriggerPP:   f("balance_spread_trigger_pp"),
		BalanceMaxWindowDays:     f("balance_max_window_days"),
	}
	if host, ok := m["kasa_device_host"].(string); ok {
		c.KasaDeviceHost = &host
	}
	return c
}

// Host is the plug host, or "" when none is configured.
func (c SolarSettings) Host() string {
	if c.KasaDeviceHost == nil {
		return ""
	}
	return *c.KasaDeviceHost
}

// Active reports whether the config is in active mode.
func (c SolarSettings) Active() bool { return c.Mode == "active" }

// Map is the config in NormalizeSolar's map form.
func (c SolarSettings) Map() map[string]any {
	var host any
	if c.KasaDeviceHost != nil {
		host = *c.KasaDeviceHost
	}
	return map[string]any{
		"mode":                        c.Mode,
		"kasa_device_host":            host,
		"car_load_w":                  c.CarLoadW,
		"comfort_high_pct":            c.ComfortHighPct,
		"comfort_low_pct":             c.ComfortLowPct,
		"min_hold_s":                  c.MinHoldS,
		"surplus_buffer_w":            c.SurplusBufferW,
		"on_hysteresis_pp":            c.OnHysteresisPP,
		"safety_margin_pp":            c.SafetyMarginPP,
		"no_load_verify_delay_s":      c.NoLoadVerifyDelayS,
		"no_load_threshold_w":         c.NoLoadThresholdW,
		"no_load_cooldown_s":          c.NoLoadCooldownS,
		"inverter_protect_load_w":     c.InverterProtectLoadW,
		"inverter_protect_cooldown_s": c.InverterProtectCooldownS,
		"max_system_load_w":           c.MaxSystemLoadW,
		"balance_every_days":          c.BalanceEveryDays,
		"balance_target_main_pct":     c.BalanceTargetMainPct,
		"balance_spread_trigger_pp":   c.BalanceSpreadTriggerPP,
		"balance_max_window_days":     c.BalanceMaxWindowDays,
	}
}
