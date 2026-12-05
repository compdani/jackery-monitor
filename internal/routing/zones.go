package routing

import "fmt"

// MaxZoneSwitchS bounds Request.ZoneSwitchS (an hour per zone change).
const MaxZoneSwitchS = 3600

// ZoneSwitchMPerS converts the zone-change cost to metres when optimizing
// for distance (about 36 km/h of city driving).
const ZoneSwitchMPerS = 10

// ZoneReport says how well an order keeps zones together.
type ZoneReport struct {
	// Switches counts moves between two visits of different zones, for the
	// current order and for the order shown (the proposal when improved).
	BaselineSwitches int `json:"baseline_switches"`
	Switches         int `json:"switches"`
	// Split lists zones the shown order visits in more than one run
	// (stops without a zone are skipped).
	Split []string `json:"split,omitempty"`
}

// zoned reports whether the request uses zones.
func (r Request) zoned() bool {
	if r.ZoneSwitchS <= 0 {
		return false
	}
	for _, v := range r.Visits {
		if v.Zone != "" {
			return true
		}
	}
	return false
}

// zoneIndex maps each matrix node to a zone index (-1 = none). Node 0 is
// the start, visits are 1..n, the finish (if any) is n+1.
func (r Request) zoneIndex(size int) []int {
	out := make([]int, size)
	for i := range out {
		out[i] = -1
	}
	if !r.zoned() {
		return out
	}
	ids := map[string]int{}
	for i, v := range r.Visits {
		if v.Zone == "" || i+1 >= size {
			continue
		}
		if _, ok := ids[v.Zone]; !ok {
			ids[v.Zone] = len(ids)
		}
		out[i+1] = ids[v.Zone]
	}
	return out
}

// zonePen is the zone-change cost of travelling a -> b.
func (p *problem) zonePen(a, b int) float64 {
	if p.zoneCost == 0 || p.zone == nil {
		return 0
	}
	za, zb := p.zone[a], p.zone[b]
	if za < 0 || zb < 0 || za == zb {
		return 0
	}
	return p.zoneCost
}

func (p *problem) zoned() bool { return p.zoneCost > 0 }

// zoneSwitches counts consecutive visits of the order in different zones
// (the moves zonePen charges).
func (r Request) zoneSwitches(order []string) int {
	if !r.zoned() {
		return 0
	}
	m := r.byID()
	n, prev := 0, ""
	for i, id := range order {
		z := m[id].Zone
		if i > 0 && z != "" && prev != "" && z != prev {
			n++
		}
		prev = z
	}
	return n
}

// zoneReport describes the baseline and the shown order; nil without zones.
func (r Request) zoneReport(baseline, shown []string) *ZoneReport {
	if !r.zoned() {
		return nil
	}
	m := r.byID()
	runs := map[string]int{}
	var split []string
	last := ""
	for _, id := range shown {
		z := m[id].Zone
		if z == "" || z == last {
			continue
		}
		runs[z]++
		if runs[z] == 2 {
			split = append(split, z)
		}
		last = z
	}
	return &ZoneReport{BaselineSwitches: r.zoneSwitches(baseline), Switches: r.zoneSwitches(shown), Split: split}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// zonesMessage explains a proposal that keeps zones together better.
func zonesMessage(fewer int, savingS float64) string {
	msg := fmt.Sprintf("Keeps zones together (%d fewer zone change%s)", fewer, plural(fewer))
	switch {
	case savingS >= 60:
		return msg + fmt.Sprintf(", and %.0f min shorter.", savingS/60)
	case savingS <= -60:
		return msg + fmt.Sprintf(", about %.0f min longer.", -savingS/60)
	default:
		return msg + "."
	}
}
