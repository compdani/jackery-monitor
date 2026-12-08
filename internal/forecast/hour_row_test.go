package forecast

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/compdani/jackery-monitor/internal/automation"
)

// Every hour row Build emits must convert to HourRow and encode to the same
// JSON; a new or retyped row key fails here before it can drift on the wire.
func TestHourRowsCoverBuildOutput(t *testing.T) {
	old := time.Local
	time.Local = time.UTC
	defer func() { time.Local = old }()
	raw, err := readFixture("testdata/build.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		History, Weather []Row
		Capacity, Start  float64
		Options          struct {
			Now     int64               `json:"now_ts"`
			Offset  int                 `json:"utc_offset_seconds"`
			Mode    string              `json:"load_mode"`
			Windows []automation.Window `json:"load_windows"`
			Extra   float64             `json:"extra_load_w"`
		}
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	checked := 0
	for i, c := range cases {
		o := c.Options
		got := Build(c.History, c.Weather, c.Start, c.Capacity, BuildOptions{Now: o.Now, Offset: o.Offset, LoadMode: o.Mode, Windows: o.Windows, Simulation: Options{ExtraLoadW: o.Extra}})
		rows, _ := got["forecast"].([]Row)
		typed, ok := HourRows(rows)
		if !ok {
			t.Fatalf("case %d: Build rows do not match HourRow: %v", i, rows[:min(1, len(rows))])
		}
		a, _ := json.Marshal(typed)
		b, _ := json.Marshal(rows)
		var ta, tb []map[string]any
		_ = json.Unmarshal(a, &ta)
		_ = json.Unmarshal(b, &tb)
		if !reflect.DeepEqual(ta, tb) {
			t.Fatalf("case %d: typed rows encode differently", i)
		}
		checked += len(rows)
	}
	if checked == 0 {
		t.Fatal("no rows checked")
	}
	if _, ok := HourRows([]Row{{"ts": int64(1), "surprise": 1.0}}); ok {
		t.Fatal(fmt.Sprint("unknown keys must not convert"))
	}
}
