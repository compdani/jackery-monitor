package store

import (
	"fmt"
	"reflect"
	"testing"
)

func putDecision(t *testing.T, s *Store, sn string, ts float64, p map[string]any) {
	t.Helper()
	p["ts"], p["decided_at"] = ts, ts
	if err := s.Put("automation_decisions", fmt.Sprintf("%s:%v:%v", sn, ts, p), sn, p); err != nil {
		t.Fatal(err)
	}
}

func TestAutomationCountsActionsNotEvaluations(t *testing.T) {
	s := predictionStore(t)
	solar := func(ts float64, action string, executed any) {
		putDecision(t, s, "A", ts, map[string]any{"controller": "solar_charge", "action": action, "executed": executed})
	}
	const from = 1_000_000.0
	// More evaluations than the old 5,000-row cap, all before the rule fires.
	solar(from-30, "off", true)
	if _, err := s.App.DB().NewQuery(`WITH RECURSIVE n(x) AS (VALUES(0) UNION ALL SELECT x+1 FROM n WHERE x<5999)
 INSERT INTO automation_decisions(id,key,device_sn,ts,payload) SELECT printf('d%014d',x),'d'||x,'A',1000000+x,
 json_object('controller','solar_charge','action',CASE WHEN x%2 THEN 'off' ELSE 'skip' END,'executed',json(CASE WHEN x%2 THEN 'true' ELSE 'false' END)) FROM n`).Execute(); err != nil {
		t.Fatal(err)
	}
	solar(from+7000, "on", false) // failed command
	solar(from+7030, "on", true)
	solar(from+7060, "on", true)
	solar(from+7090, "off", true)
	// Another device's plug is tracked separately; imported rows count too.
	putDecision(t, s, "B", from+7095, map[string]any{"_legacy_table": "solar_charge_decisions", "action": "on", "executed": 1.0})
	putDecision(t, s, "A", from+8000, map[string]any{"controller": "rule", "rule_id": "r", "rule_name": "Stop car", "trigger": "conditions"})
	putDecision(t, s, "A", from+8001, map[string]any{"controller": "rule", "rule_id": "r", "rule_name": "Stop car", "trigger": "rule_step", "step": 1, "executed": true})
	putDecision(t, s, "A", from+8002, map[string]any{"controller": "rule", "rule_id": "r", "rule_name": "Stop car", "trigger": "rule_step", "step": 2, "executed": false})
	for step := 1; step <= 2; step++ {
		putDecision(t, s, "A", from+8100+float64(step), map[string]any{"controller": "tesla_topology", "rule_name": "Tesla charging", "trigger": "rule_step", "step": step, "executed": true})
	}
	putDecision(t, s, "A", from+9000, map[string]any{"rule_name": "Outside", "trigger": "soc"})
	got, failed, err := s.AutomationCounts(from, from+9000)
	want := []AutomationCount{{"Solar charge", 3, from + 7095}, {"Stop car", 1, from + 8000}, {"Tesla charging", 1, from + 8101}}
	if err != nil || failed != 1 || !reflect.DeepEqual(got, want) {
		t.Fatal(got, failed, err)
	}
}

func TestDecisionsFilters(t *testing.T) {
	s := predictionStore(t)
	for i := 1; i <= 4; i++ {
		putDecision(t, s, "A", float64(i), map[string]any{"controller": "smart_charge", "n": i})
		putDecision(t, s, "A", float64(i), map[string]any{"controller": "solar_charge", "n": 10 + i})
	}
	putDecision(t, s, "A", 5, map[string]any{"_legacy_table": "smart_charge_decisions", "n": 5})
	putDecision(t, s, "B", 6, map[string]any{"rule_id": "r", "n": 6})
	for _, c := range []struct {
		f    DecisionFilter
		want []float64
	}{
		{DecisionFilter{DeviceSN: "A", Controller: "smart_charge", LegacyTable: "smart_charge_decisions"}, []float64{5, 4, 3, 2, 1}},
		{DecisionFilter{DeviceSN: "A", Controller: "smart_charge", LegacyTable: "smart_charge_decisions", Limit: 2}, []float64{5, 4}},
		{DecisionFilter{DeviceSN: "A", Controller: "smart_charge", Since: 2, Until: 4}, []float64{3, 2}},
		{DecisionFilter{Rules: true}, []float64{6}},
		{DecisionFilter{DeviceSN: "A", Rules: true}, []float64{}},
	} {
		rows, err := s.Decisions(c.f)
		got := []float64{}
		for _, r := range rows {
			got = append(got, r["n"].(float64))
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Fatal(c.f, got, err)
		}
	}
}

func TestForecastBefore(t *testing.T) {
	s := predictionStore(t)
	for _, made := range []float64{100, 200, 300} {
		for _, target := range []float64{400, 240, 260} {
			if err := s.Put("predictions", fmt.Sprint(made, target), "A", map[string]any{"ts": made, "made_at": made, "target": target}); err != nil {
				t.Fatal(err)
			}
		}
	}
	made, rows, err := s.ForecastBefore("A", 250)
	if err != nil || made != 200 || len(rows) != 2 || rows[0]["target"] != 260.0 || rows[1]["target"] != 400.0 {
		t.Fatal(made, rows, err)
	}
	if made, rows, err = s.ForecastBefore("A", 50); err != nil || made != 0 || len(rows) != 0 {
		t.Fatal(made, rows, err)
	}
}
