// Package tsfrac reads the fraction of a second of a timestamp literal, for
// the dialects whose form of timestamp(s) depends on it (conformance SPEC.md,
// "Timestamp literals").
package tsfrac

// Digits returns the number of significant digits in the fraction of a
// second of an RFC 3339 timestamp literal: the digits after the point that
// follows the seconds, trailing zeros not counted. "07.500Z" has 1, "07.000Z"
// and "07Z" none.
func Digits(literal string) int {
	// The fraction follows the seconds, hh:mm:ss, as the first '.' after
	// the second ':' of the time.
	colons := 0
	for i := 0; i < len(literal); i++ {
		switch literal[i] {
		case ':':
			colons++
		case '.':
			if colons < 2 {
				continue
			}
			j := i + 1
			last := 0
			for j < len(literal) && literal[j] >= '0' && literal[j] <= '9' {
				if literal[j] != '0' {
					last = j - i
				}
				j++
			}
			return last
		}
	}
	return 0
}
