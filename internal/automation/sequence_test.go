package automation

import (
	"strings"
	"testing"
)

func TestLegacyRuleSpec(t *testing.T) {
	r := Rule{ID: "r", Operator: "<", Value: 20, Action: "on", Host: "10.0.0.5", DeviceSN: "A"}
	if !r.IsLegacy() || r.Validate() != nil {
		t.Fatal("legacy rule should validate")
	}
	sp := r.Spec()
	if !sp.Legacy || len(sp.Conditions) != 1 || len(sp.Actions) != 1 || sp.Actions[0].Kind != ActionKasa || !*sp.Actions[0].On {
		t.Fatalf("bad legacy spec %+v", sp)
	}
	if !sp.Touches("A", false) || sp.Touches("B", true) {
		t.Fatal("legacy device scoping")
	}
	if !(Rule{Operator: ">", Value: 1, Action: "off", Host: "h"}).Spec().Touches("X", true) {
		t.Fatal("unscoped legacy rule follows the active device")
	}
}

func TestSpecValidate(t *testing.T) {
	ok := Rule{Conditions: []Condition{{Source: SourceDevice, DeviceSN: "A", Metric: "battery_percent", Operator: "<=", Value: 5}},
		Actions: []Action{{Kind: ActionTesla, Command: "charge_stop"}, {Kind: ActionWait, Seconds: 30}, {Kind: ActionOutput, DeviceSN: "A", Port: "ac", On: Bool(false)}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]Rule{
		"no actions":    {Conditions: ok.Conditions},
		"only waits":    {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionWait, Seconds: 5}}},
		"long wait":     {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionWait, Seconds: MaxWaitSeconds + 1}, {Kind: ActionTesla, Command: "charge_stop"}}},
		"bad metric":    {Conditions: []Condition{{Source: SourceDevice, Metric: "nope", Operator: "<", Value: 1}}, Actions: ok.Actions},
		"bad tesla":     {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionTesla, Command: "honk"}}},
		"limit range":   {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionTesla, Command: "set_charge_limit", Percent: 20}}},
		"siseli ac":     {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionOutput, DeviceSN: "siseli:1", Port: "ac", On: Bool(true)}}},
		"load on jack":  {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionOutput, DeviceSN: "123", Port: "load", On: Bool(true)}}},
		"missing on":    {Conditions: ok.Conditions, Actions: []Action{{Kind: ActionOutput, DeviceSN: "123", Port: "ac"}}},
		"unknown kind":  {Conditions: ok.Conditions, Actions: []Action{{Kind: "teleport"}}},
		"no conditions": {Actions: ok.Actions},
	}
	for name, r := range cases {
		if r.Validate() == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestSpecMatches(t *testing.T) {
	vals := map[string]float64{"A": 4, "B": 50}
	look := func(c Condition) (float64, bool) {
		if c.Source == SourceTesla {
			return 1, true
		}
		v, ok := vals[c.DeviceSN]
		return v, ok
	}
	low := func(sn string) Condition {
		return Condition{Source: SourceDevice, DeviceSN: sn, Metric: "battery_percent", Operator: "<=", Value: 5}
	}
	all := Spec{Match: "all", Conditions: []Condition{low("A"), low("B")}}
	anyOf := Spec{Match: "any", Conditions: []Condition{low("A"), low("B")}}
	if all.Matches(look) || !anyOf.Matches(look) {
		t.Fatal("all/any")
	}
	// Missing (stale) data never matches, even with ANY.
	stale := Spec{Match: "any", Conditions: []Condition{low("C")}}
	if stale.Matches(look) {
		t.Fatal("stale data matched")
	}
	tesla := Spec{Match: "all", Conditions: []Condition{low("A"), {Source: SourceTesla, Metric: "charging", Operator: "=", Value: 1}}}
	if !tesla.Matches(look) || !tesla.UsesTesla() {
		t.Fatal("tesla condition")
	}
	if !strings.Contains(Rule{Conditions: tesla.Conditions, Actions: []Action{{Kind: ActionTesla, Command: "charge_stop"}, {Kind: ActionWait, Seconds: 30}}}.Spec().Summary(), "tesla charge stop → wait 30s") {
		t.Fatal("summary")
	}
}
