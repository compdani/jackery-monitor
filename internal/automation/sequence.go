package automation

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Action kinds a rule or controller can run.
const (
	ActionOutput     = "output"      // Jackery/EcoFlow port, or Siseli "load"
	ActionKasa       = "kasa"        // Kasa plug
	ActionSiseliLoad = "siseli_load" // Siseli LoadSwitchSetting
	ActionTesla      = "tesla"       // charge_stop | charge_start | set_charge_limit
	ActionWait       = "wait"        // pause between steps
)

// MaxWaitSeconds caps one wait step.
const MaxWaitSeconds = 1800

// MaxActions caps the steps in one rule.
const MaxActions = 20

// Action is one step of a rule's sequence.
type Action struct {
	Kind     string  `json:"kind"`
	DeviceSN string  `json:"device_sn,omitempty"`
	Port     string  `json:"port,omitempty"`
	Host     string  `json:"kasa_host,omitempty"`
	On       *bool   `json:"on,omitempty"`
	Command  string  `json:"command,omitempty"`
	Percent  float64 `json:"percent,omitempty"`
	Seconds  float64 `json:"seconds,omitempty"`
}

// Bool returns a pointer to v (for Action.On).
func Bool(v bool) *bool { return &v }

// Validate checks one step.
func (a Action) Validate() error {
	switch a.Kind {
	case ActionWait:
		if math.IsNaN(a.Seconds) || a.Seconds <= 0 || a.Seconds > MaxWaitSeconds {
			return fmt.Errorf("wait must be 1-%d seconds", MaxWaitSeconds)
		}
	case ActionKasa:
		if strings.TrimSpace(a.Host) == "" || a.On == nil {
			return errors.New("kasa step needs kasa_host and on")
		}
	case ActionSiseliLoad:
		if !strings.HasPrefix(a.DeviceSN, "siseli:") || a.On == nil {
			return errors.New("siseli_load step needs a siseli device and on")
		}
	case ActionOutput:
		if a.DeviceSN == "" || a.On == nil {
			return errors.New("output step needs device_sn and on")
		}
		switch a.Port {
		case "ac", "dc", "usb", "car":
		case "load":
			if !strings.HasPrefix(a.DeviceSN, "siseli:") {
				return errors.New("load port is only for Siseli inverters")
			}
		default:
			return fmt.Errorf("invalid port %q", a.Port)
		}
		if strings.HasPrefix(a.DeviceSN, "siseli:") && a.Port != "load" {
			return errors.New("Siseli inverters only support the load port")
		}
	case ActionTesla:
		switch a.Command {
		case "charge_stop", "charge_start":
		case "set_charge_limit":
			if a.Percent < 50 || a.Percent > 100 {
				return errors.New("charge limit must be 50-100%")
			}
		default:
			return fmt.Errorf("unknown tesla command %q", a.Command)
		}
	default:
		return fmt.Errorf("unknown action kind %q", a.Kind)
	}
	return nil
}

// Describe is a short human label for the step.
func (a Action) Describe() string {
	onOff := func() string {
		if a.On != nil && *a.On {
			return "on"
		}
		return "off"
	}
	switch a.Kind {
	case ActionWait:
		return fmt.Sprintf("wait %gs", a.Seconds)
	case ActionKasa:
		return "plug " + a.Host + " " + onOff()
	case ActionSiseliLoad:
		return a.DeviceSN + " load " + onOff()
	case ActionOutput:
		return a.DeviceSN + " " + a.Port + " " + onOff()
	case ActionTesla:
		if a.Command == "set_charge_limit" {
			return fmt.Sprintf("tesla charge limit %g%%", a.Percent)
		}
		return "tesla " + strings.ReplaceAll(a.Command, "_", " ")
	}
	return a.Kind
}

// Condition sources and metrics.
const (
	SourceDevice = "device"
	SourceTesla  = "tesla"
	// ActiveDevice is the legacy "whichever device is active" target.
	ActiveDevice = ""
)

var deviceMetrics = map[string]bool{"battery_percent": true, "solar_input_w": true, "output_power_w": true, "ac_input_w": true, "input_power_w": true}
var teslaMetrics = map[string]bool{"battery_level": true, "charging": true, "plugged_in": true}

// Condition compares one live value against a threshold.
type Condition struct {
	Source   string  `json:"source"`
	DeviceSN string  `json:"device_sn,omitempty"`
	Metric   string  `json:"metric"`
	Operator string  `json:"operator"`
	Value    float64 `json:"value"`
}

// Validate checks the condition's shape.
func (c Condition) Validate() error {
	switch c.Source {
	case SourceDevice:
		if !deviceMetrics[c.Metric] {
			return fmt.Errorf("unknown device metric %q", c.Metric)
		}
	case SourceTesla:
		if !teslaMetrics[c.Metric] {
			return fmt.Errorf("unknown tesla metric %q", c.Metric)
		}
	default:
		return fmt.Errorf("unknown condition source %q", c.Source)
	}
	if !validOperator(c.Operator) {
		return errors.New("invalid operator")
	}
	if math.IsNaN(c.Value) || math.IsInf(c.Value, 0) {
		return errors.New("invalid threshold")
	}
	return nil
}

func validOperator(op string) bool {
	switch op {
	case "<", "<=", "=", ">=", ">":
		return true
	}
	return false
}

// Compare applies op to v against threshold. "=" allows ±0.5.
func Compare(op string, v, threshold float64) bool {
	switch op {
	case "<":
		return v < threshold
	case "<=":
		return v <= threshold
	case "=":
		return math.Abs(v-threshold) <= .5
	case ">=":
		return v >= threshold
	case ">":
		return v > threshold
	}
	return false
}

// Lookup returns the current value for a condition; ok is false when the
// value is missing or stale, which makes the condition unmatched.
type Lookup func(Condition) (v float64, ok bool)

// Spec is a rule in its general form: conditions joined by Match, then a
// sequence of actions.
type Spec struct {
	Match      string
	Conditions []Condition
	Actions    []Action
	CooldownS  float64
	// Legacy marks a single-condition, single-plug rule from the original
	// format; it runs synchronously, as it always has.
	Legacy bool
}

// Spec converts the stored rule to its general form, mapping a legacy rule
// to one SOC condition and one kasa step.
func (r Rule) Spec() Spec {
	if len(r.Actions) > 0 || len(r.Conditions) > 0 {
		m := r.Match
		if m != "any" {
			m = "all"
		}
		return Spec{Match: m, Conditions: r.Conditions, Actions: r.Actions, CooldownS: r.CooldownS}
	}
	return Spec{
		Match:      "all",
		Conditions: []Condition{{Source: SourceDevice, DeviceSN: r.DeviceSN, Metric: "battery_percent", Operator: r.Operator, Value: r.Value}},
		Actions:    []Action{{Kind: ActionKasa, Host: r.Host, On: Bool(r.Action == "on")}},
		Legacy:     true,
	}
}

// Validate checks the general form.
func (sp Spec) Validate() error {
	if len(sp.Conditions) == 0 {
		return errors.New("at least one condition required")
	}
	if len(sp.Actions) == 0 {
		return errors.New("at least one action required")
	}
	if len(sp.Actions) > MaxActions {
		return fmt.Errorf("at most %d actions", MaxActions)
	}
	for i, c := range sp.Conditions {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("condition %d: %w", i+1, err)
		}
	}
	effective := 0
	for i, a := range sp.Actions {
		if err := a.Validate(); err != nil {
			return fmt.Errorf("action %d: %w", i+1, err)
		}
		if a.Kind != ActionWait {
			effective++
		}
	}
	if effective == 0 {
		return errors.New("a rule needs at least one step that is not a wait")
	}
	if sp.CooldownS < 0 || math.IsNaN(sp.CooldownS) {
		return errors.New("invalid cooldown")
	}
	return nil
}

// Matches evaluates the conditions with values from look.
func (sp Spec) Matches(look Lookup) bool {
	if len(sp.Conditions) == 0 {
		return false
	}
	any := sp.Match == "any"
	for _, c := range sp.Conditions {
		v, ok := look(c)
		hit := ok && Compare(c.Operator, v, c.Value)
		if any && hit {
			return true
		}
		if !any && !hit {
			return false
		}
	}
	return !any
}

// Touches reports whether an observation of device sn (active marks the
// currently active device) can change the rule's result.
func (sp Spec) Touches(sn string, active bool) bool {
	for _, c := range sp.Conditions {
		if c.Source != SourceDevice {
			continue
		}
		if c.DeviceSN == sn || (c.DeviceSN == ActiveDevice && active) {
			return true
		}
	}
	return false
}

// UsesTesla reports whether any condition reads Tesla state.
func (sp Spec) UsesTesla() bool {
	for _, c := range sp.Conditions {
		if c.Source == SourceTesla {
			return true
		}
	}
	return false
}

// Summary is a one-line description: "When … → step → step".
func (sp Spec) Summary() string {
	var cs []string
	for _, c := range sp.Conditions {
		who := c.DeviceSN
		if c.Source == SourceTesla {
			who = "tesla"
		} else if who == ActiveDevice {
			who = "active device"
		}
		cs = append(cs, fmt.Sprintf("%s %s %s %g", who, c.Metric, c.Operator, c.Value))
	}
	join := " and "
	if sp.Match == "any" {
		join = " or "
	}
	var as []string
	for _, a := range sp.Actions {
		as = append(as, a.Describe())
	}
	return "When " + strings.Join(cs, join) + " → " + strings.Join(as, " → ")
}
