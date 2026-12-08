package num

import (
	"encoding/json"
	"math"
	"testing"
)

func TestFloatAndParse(t *testing.T) {
	if f, ok := Float(42.5); !ok || f != 42.5 {
		t.Fatalf("Float(42.5) = %v, %v", f, ok)
	}
	if f, ok := Float(int(7)); !ok || f != 7 {
		t.Fatalf("Float(int(7)) = %v, %v", f, ok)
	}
	if f, ok := Float(int64(9)); !ok || f != 9 {
		t.Fatalf("Float(int64(9)) = %v, %v", f, ok)
	}
	if f, ok := Float(json.Number("12.25")); !ok || f != 12.25 {
		t.Fatalf("Float(json.Number) = %v, %v", f, ok)
	}
	for _, bad := range []any{nil, true, false, "12.5", math.NaN(), math.Inf(1), math.Inf(-1), json.Number("NaN")} {
		if _, ok := Float(bad); ok {
			t.Fatalf("Float(%#v) unexpectedly succeeded", bad)
		}
	}
	if f, ok := Parse(" 18.5 "); !ok || f != 18.5 {
		t.Fatalf("Parse string = %v, %v", f, ok)
	}
	for _, bad := range []any{nil, true, "abc", "NaN", "Inf", math.NaN(), math.Inf(1)} {
		if _, ok := Parse(bad); ok {
			t.Fatalf("Parse(%#v) unexpectedly succeeded", bad)
		}
	}
	m := map[string]any{"n": json.Number("3.5"), "s": "4.5"}
	if got := FloatFrom(m, "n"); got != 3.5 {
		t.Fatalf("FloatFrom(n) = %v", got)
	}
	if got := FloatFrom(m, "s"); got != 0 {
		t.Fatalf("FloatFrom(s) = %v, want 0", got)
	}
	if got := ParseFrom(m, "s"); got != 4.5 {
		t.Fatalf("ParseFrom(s) = %v", got)
	}
	if got := FloatFrom(nil, "n"); got != 0 {
		t.Fatalf("FloatFrom(nil) = %v", got)
	}
}

// TestSemanticsPinned documents the deliberate semantics change from the
// per-package aliases this package replaced: non-finite values are rejected
// and strings are trimmed (Parse only). Do not relax these without auditing
// every caller listed in the package doc.
func TestSemanticsPinned(t *testing.T) {
	cases := []struct {
		in           any
		float, parse float64
		floatOK, pOK bool
	}{
		{math.NaN(), 0, 0, false, false},
		{math.Inf(1), 0, 0, false, false},
		{math.Inf(-1), 0, 0, false, false},
		{float32(math.Inf(1)), 0, 0, false, false},
		{json.Number("1e400"), 0, 0, false, false},
		{"  7.5\n", 0, 7.5, false, true},
		{"\t-2", 0, -2, false, true},
		{"1e400", 0, 0, false, false},
		{"", 0, 0, false, false},
		{true, 0, 0, false, false},
		{nil, 0, 0, false, false},
		{uint32(5), 5, 5, true, true},
	}
	for _, c := range cases {
		f, ok := Float(c.in)
		p, pok := Parse(c.in)
		if f != c.float || ok != c.floatOK || p != c.parse || pok != c.pOK {
			t.Errorf("%#v: Float=(%v,%v) Parse=(%v,%v), want (%v,%v) (%v,%v)", c.in, f, ok, p, pok, c.float, c.floatOK, c.parse, c.pOK)
		}
		if FloatValue(c.in) != c.float || ParseValue(c.in) != c.parse {
			t.Errorf("%#v: FloatValue=%v ParseValue=%v", c.in, FloatValue(c.in), ParseValue(c.in))
		}
		m := map[string]any{"k": c.in}
		if FloatFrom(m, "k") != c.float || ParseFrom(m, "k") != c.parse {
			t.Errorf("%#v: FloatFrom=%v ParseFrom=%v", c.in, FloatFrom(m, "k"), ParseFrom(m, "k"))
		}
	}
}
