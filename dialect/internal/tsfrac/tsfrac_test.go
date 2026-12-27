package tsfrac

import "testing"

func TestDigits(t *testing.T) {
	for literal, want := range map[string]int{
		"2024-03-08T15:25:07Z":          0,
		"2024-03-08T15:25:07.000Z":      0,
		"2024-03-08T15:25:07.500Z":      1,
		"2024-03-08T15:25:07.123Z":      3,
		"2024-06-01T12:00:00.2504Z":     4,
		"2024-06-01T12:00:00.123456Z":   6,
		"2024-06-01T12:00:00.1+02:00":   1,
		"2024-06-01T12:00:00.000-05:30": 0,
		"2024-06-01":                    0,
		"":                              0,
	} {
		if got := Digits(literal); got != want {
			t.Errorf("Digits(%q) = %d, want %d", literal, got, want)
		}
	}
}
