// Package num provides shared numeric coercion helpers for dynamically decoded
// JSON and telemetry maps.
//
// Semantics (pinned by TestSemanticsPinned; every package-local alias such as
// forecast.Number, store.num, ecoflow.num, kasa.toFloat and the cloud
// client's number() was inlined onto these helpers):
//
//   - NaN and ±Inf are never numbers: Float/Parse return (0, false) and the
//     *From/*Value forms return 0. The Python-era helpers let NaN/Inf through;
//     a non-finite reading now reads as "missing" instead of poisoning sums.
//   - Float accepts only numeric types and json.Number. Strings, booleans and
//     nil are rejected.
//   - Parse additionally accepts numeric strings after strings.TrimSpace, so
//     " 18.5 " parses while "abc", "NaN" and "Inf" do not.
package num

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

// Float coerces Go numeric values and json.Number to a finite float64.
// Strings, booleans, nil, NaN, and Inf return (0, false).
func Float(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return 0, false
		}
		return x, true
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(x), true
	case int32:
		return float64(x), true
	case int64:
		return float64(x), true
	case uint32:
		return float64(x), true
	case uint64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

// FloatFrom returns Float(m[key]) or 0 when absent or non-numeric.
func FloatFrom(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	f, _ := Float(m[key])
	return f
}

// Parse coerces numeric values like Float and also parses trimmed numeric strings.
// Booleans, nil, non-numeric strings, NaN, and Inf return (0, false).
func Parse(v any) (float64, bool) {
	if f, ok := Float(v); ok {
		return f, true
	}
	if s, ok := v.(string); ok {
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

// ParseFrom returns Parse(m[key]) or 0 when absent or non-numeric.
func ParseFrom(m map[string]any, key string) float64 {
	if m == nil {
		return 0
	}
	f, _ := Parse(m[key])
	return f
}

// FloatValue returns Float(v) or 0 when v is not a finite number.
func FloatValue(v any) float64 {
	f, _ := Float(v)
	return f
}

// ParseValue returns Parse(v) or 0 when v is not a finite number or numeric string.
func ParseValue(v any) float64 {
	f, _ := Parse(v)
	return f
}
