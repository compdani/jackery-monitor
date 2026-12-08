package server

import (
	"encoding/json"
	"flag"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/compdani/jackery-monitor/internal/automation"
	"github.com/compdani/jackery-monitor/internal/forecast"
	"github.com/compdani/jackery-monitor/internal/siseli"
)

// wireContractFile is the single schema source shared by the Go structs and
// the TypeScript mirrors in ui/src/lib/types.ts. tests/wire_contract.test.mjs
// checks the TypeScript side against the same file.
const wireContractFile = "testdata/wire_contract.json"

var updateWireContract = flag.Bool("update-wire-contract", false, "rewrite "+wireContractFile+" from the Go structs")

type wireContract struct {
	Go   string   `json:"go"`
	TS   string   `json:"ts"`
	Keys []string `json:"keys"`
}

// wireTypes maps each contract name to its Go struct.
var wireTypes = map[string]struct {
	goName string
	typ    reflect.Type
}{
	"StatusSnapshot":    {"internal/server.StatusSnapshot", reflect.TypeFor[StatusSnapshot]()},
	"RuntimeHealth":     {"internal/server.RuntimeHealth", reflect.TypeFor[RuntimeHealth]()},
	"WatchdogSummary":   {"internal/server.WatchdogSummary", reflect.TypeFor[WatchdogSummary]()},
	"ForecastHour":      {"internal/forecast.HourRow", reflect.TypeFor[forecast.HourRow]()},
	"SmartChargeConfig": {"internal/automation.SmartSettings", reflect.TypeFor[automation.SmartSettings]()},
	"SolarChargeConfig": {"internal/automation.SolarSettings", reflect.TypeFor[automation.SolarSettings]()},
	"SolarChargeState":  {"internal/automation.SolarState", reflect.TypeFor[automation.SolarState]()},
}

// jsonKeys lists the JSON object keys encoding/json emits for t, flattening
// embedded structs the way encoding/json does.
func jsonKeys(t reflect.Type) []string {
	var keys []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if f.Anonymous && name == "" {
			et := f.Type
			if et.Kind() == reflect.Pointer {
				et = et.Elem()
			}
			if et.Kind() == reflect.Struct {
				keys = append(keys, jsonKeys(et)...)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		keys = append(keys, name)
	}
	slices.Sort(keys)
	return keys
}

// TestWireContractKeys fails when a Go wire struct's JSON keys drift from
// the golden contract. After an intentional change, update the matching
// TypeScript type and run:
//
//	go test ./internal/server -run TestWireContractKeys -update-wire-contract
func TestWireContractKeys(t *testing.T) {
	if *updateWireContract {
		out := map[string]wireContract{}
		for name, w := range wireTypes {
			out[name] = wireContract{Go: w.goName, TS: "ui/src/lib/types.ts#" + name, Keys: jsonKeys(w.typ)}
		}
		b, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wireContractFile, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(wireContractFile)
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]wireContract
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	for name := range golden {
		if _, ok := wireTypes[name]; !ok {
			t.Errorf("%s: contract has no Go struct in wireTypes", name)
		}
	}
	for name, w := range wireTypes {
		g, ok := golden[name]
		if !ok {
			t.Errorf("%s: missing from %s", name, wireContractFile)
			continue
		}
		if got := jsonKeys(w.typ); !slices.Equal(got, g.Keys) {
			t.Errorf("%s (%s) JSON keys drifted from %s:\n go:     %v\n golden: %v\nupdate %s too, then rerun with -update-wire-contract",
				name, w.goName, wireContractFile, got, g.Keys, g.TS)
		}
	}
}

// TestStatusSnapshotEncodesContractKeys checks the encoded document (not just
// the struct tags): a fully populated snapshot emits exactly the contract keys.
func TestStatusSnapshotEncodesContractKeys(t *testing.T) {
	s := "x"
	n := 1.0
	prefs := map[string]any{}
	snap := StatusSnapshot{
		ConnectionError: &s, Source: &s, LastUpdateTS: &n, LowBatteryThreshold: &n,
		DevicePrefs: &prefs, SiseliControls: new([]siseli.Values),
		Siseli: &RuntimeHealth{}, Ecoflow: &RuntimeHealth{}, InverterWatchdog: &WatchdogSummary{},
	}
	b, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var got []string
	for k := range m {
		got = append(got, k)
	}
	slices.Sort(got)
	if want := jsonKeys(reflect.TypeFor[StatusSnapshot]()); !slices.Equal(got, want) {
		t.Fatalf("encoded keys %v, want %v", got, want)
	}
}
