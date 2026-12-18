package cel2sql

import (
	"math"
	"strconv"
	"testing"
)

// TestFormatDoubleLiteral pins the text of a double literal at each edge of
// the rule in the conformance suite's SPEC.md, "Double literals".
func TestFormatDoubleLiteral(t *testing.T) {
	tests := []struct {
		in   float64
		want string
	}{
		// Zero, with and without its sign.
		{0.0, "0.0"},
		{math.Copysign(0, -1), "-0.0"},
		// Whole numbers and fractions of ordinary size: a point.
		{2.0, "2.0"},
		{-1.0, "-1.0"},
		{1.5, "1.5"},
		{50000.5, "50000.5"},
		{1e6, "1000000.0"},
		{1e7, "10000000.0"},
		{123456789.5, "123456789.5"},
		{0.30000000000000004, "0.30000000000000004"}, // 0.1 + 0.2 in doubles
		// The lower edge: 1e-4 has a point, anything less an exponent.
		{0.0001, "0.0001"},
		{-0.0001, "-0.0001"},
		{math.Nextafter(1e-4, 0), "9.999999999999999e-5"},
		{9.999e-5, "9.999e-5"},
		{1e-5, "1e-5"},
		{-1e-5, "-1e-5"},
		{1.25e-7, "1.25e-7"},
		{1e-100, "1e-100"},
		// The upper edge: less than 1e15 has a point, 1e15 an exponent.
		{999999999999999.0, "999999999999999.0"},
		{math.Nextafter(1e15, 0), "999999999999999.9"},
		{1e15, "1e15"},
		{-1e15, "-1e15"},
		{1e16, "1e16"},
		{-1.5e16, "-1.5e16"},
		{1e21, "1e21"},
		{9.87e200, "9.87e200"},
		// The extremes.
		{5e-324, "5e-324"},
		{math.MaxFloat64, "1.7976931348623157e308"},
		{-math.MaxFloat64, "-1.7976931348623157e308"},
		// Not reachable from a CEL literal; strconv's text, as before.
		{math.NaN(), "NaN"},
		{math.Inf(1), "+Inf"},
		{math.Inf(-1), "-Inf"},
	}
	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			got := formatDoubleLiteral(tt.in)
			if got != tt.want {
				t.Fatalf("formatDoubleLiteral(%v) = %q, want %q", tt.in, got, tt.want)
			}
			if math.IsNaN(tt.in) || math.IsInf(tt.in, 0) {
				return
			}
			back, err := strconv.ParseFloat(got, 64)
			if err != nil || back != tt.in || math.Signbit(back) != math.Signbit(tt.in) {
				t.Fatalf("%q reads back as %v (err %v), want %v", got, back, err, tt.in)
			}
		})
	}
}
