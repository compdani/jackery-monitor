package routing

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"
)

// Two blocks along one street, alternating: a1 b2 a3 b4. Pure drive time
// zig-zags A B A B; zones keep each block together.
func alternating(zoneS float64) Request {
	vs := []Point{pt("a1", 1, 0), pt("b2", 2, 0), pt("a3", 3, 0), pt("b4", 4, 0)}
	for i := range vs {
		vs[i].Zone = string(vs[i].ID[0])
	}
	r := req(vs, nil)
	r.ZoneSwitchS = zoneS
	return r
}

func TestZonesOffKeepFastestOrder(t *testing.T) {
	cmp, err := Optimize(context.Background(), &gridProvider{}, alternating(0))
	if err != nil {
		t.Fatal(err)
	}
	if cmp.Improved || cmp.Zones != nil {
		t.Fatalf("zones off: want no change and no zone report, got %+v", cmp)
	}
}

func TestZonesKeepBlocksTogether(t *testing.T) {
	cmp, err := Optimize(context.Background(), &gridProvider{}, alternating(300))
	if err != nil {
		t.Fatal(err)
	}
	if !cmp.Improved || cmp.Proposed == nil {
		t.Fatalf("want a zone-friendly proposal, got %q", cmp.Message)
	}
	if !strings.Contains(cmp.Message, "Keeps zones together") {
		t.Fatalf("message %q", cmp.Message)
	}
	if cmp.Zones == nil || cmp.Zones.BaselineSwitches != 3 || cmp.Zones.Switches != 1 || len(cmp.Zones.Split) != 0 {
		t.Fatalf("zone report %+v", cmp.Zones)
	}
	// Slower in pure drive time, which is why acceptance counts zone changes.
	if cmp.SavingS >= 0 {
		t.Fatalf("expected a slower but zone-friendly order, saving %v", cmp.SavingS)
	}
}

func TestDeadlineMaySplitAZone(t *testing.T) {
	r := alternating(300)
	r.Departure = time.Now().Add(time.Hour).Unix()
	// a1 is due 150 s after leaving and b2 at 250 s: only a1 then b2 is on
	// time, so zone a has to be left and come back to.
	for i := range r.Visits {
		switch r.Visits[i].ID {
		case "a1":
			r.Visits[i].Latest = r.Departure + 150
		case "b2":
			r.Visits[i].Latest = r.Departure + 250
		}
	}
	r.Order = []string{"a1", "a3", "b4", "b2"} // zones together, b2 late
	cmp, err := Optimize(context.Background(), &gridProvider{}, r)
	if err != nil {
		t.Fatal(err)
	}
	if !cmp.Improved || len(cmp.Proposed.Late) != 0 {
		t.Fatalf("want an on-time proposal, got %q", cmp.Message)
	}
	if cmp.Zones == nil || len(cmp.Zones.Split) != 1 || cmp.Zones.Split[0] != "a" {
		t.Fatalf("want zone a reported split, got %+v (order %v)", cmp.Zones, cmp.Proposed.Order)
	}
}

func TestExactWithZonesMatchesBruteForce(t *testing.T) {
	// Six stops in two interleaved zones, no windows: the DP counts zone
	// changes as time and must match brute force on the same cost.
	vs := []Point{pt("a", 1, 0), pt("b", 2, 1), pt("c", 3, 0), pt("d", 1, 2), pt("e", 4, 1), pt("f", 2, 3)}
	zones := "xyxyxy"
	for i := range vs {
		vs[i].Zone = string(zones[i])
	}
	r := req(vs, nil)
	r.ZoneSwitchS = 250
	size := len(vs) + 1
	m := make([][]float64, size)
	nodes := r.nodes()
	for i := range m {
		m[i] = make([]float64, size)
		for j := range m[i] {
			m[i][j] = cost(nodes[i], nodes[j]).DurationS
		}
	}
	p := newProblem(r, m, nil)
	visits := []int{1, 2, 3, 4, 5, 6}
	got := p.cost(exact(p, visits))
	best := math.Inf(1)
	var perm func(k int)
	perm = func(k int) {
		if k == len(visits) {
			best = math.Min(best, p.cost(visits))
			return
		}
		for i := k; i < len(visits); i++ {
			visits[k], visits[i] = visits[i], visits[k]
			perm(k + 1)
			visits[k], visits[i] = visits[i], visits[k]
		}
	}
	perm(0)
	if math.Abs(got-best) > 1e-6 {
		t.Fatalf("exact %v, brute force %v", got, best)
	}
}

func TestValidateZoneSwitch(t *testing.T) {
	r := alternating(-1)
	if r.Validate() == nil {
		t.Fatal("negative zone_switch_s accepted")
	}
	r = alternating(MaxZoneSwitchS + 1)
	if r.Validate() == nil {
		t.Fatal("too large zone_switch_s accepted")
	}
	r = alternating(300)
	r.Visits[0].Zone = strings.Repeat("z", 65)
	if r.Validate() == nil {
		t.Fatal("long zone accepted")
	}
}
