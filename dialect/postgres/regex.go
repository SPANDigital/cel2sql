package postgres

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect/internal/regexsafe"
)

// convertRE2ToPOSIX converts an RE2 regex pattern to POSIX ERE format for PostgreSQL.
// Shared ReDoS / unsupported-feature validation lives in regexsafe.Validate;
// this function adds only PostgreSQL's case-insensitivity handling and the
// RE2 → POSIX character-class translation.
// Returns: (posixPattern, caseInsensitive, error)
func convertRE2ToPOSIX(re2Pattern string) (string, bool, error) {
	// Extract the case-insensitive flag; PostgreSQL signals it via the ~* operator.
	caseInsensitive := false
	if strings.HasPrefix(re2Pattern, "(?i)") {
		caseInsensitive = true
		re2Pattern = strings.TrimPrefix(re2Pattern, "(?i)")
	}

	if err := regexsafe.Validate(re2Pattern, regexsafe.BracesLiteralBeforeNonDigit, regexsafe.SetsFlat); err != nil {
		return "", false, err
	}

	return rewriteClassEscapes(re2Pattern), caseInsensitive, nil
}

// posixClassEscapes maps each Perl class escape to its PostgreSQL ARE form.
// \B is \Y, ARE's "not at the beginning or end of a word": both are
// zero-width assertions, where a bracket expression would consume a character.
var posixClassEscapes = map[byte]string{
	'd': `[[:digit:]]`,
	'D': `[^[:digit:]]`,
	'w': `[[:alnum:]_]`,
	'W': `[^[:alnum:]_]`,
	's': `[[:space:]]`,
	'S': `[^[:space:]]`,
	'b': `\y`,
	'B': `\Y`,
}

// rewriteClassEscapes writes each Perl class escape of an RE2 pattern in its
// PostgreSQL form, and copies everything else as it stands (conformance
// SPEC.md, "Rewriting regular expressions"). The pattern is read from left to
// right, and three things are copied whole:
//
//   - an escape other than a class escape: \\d is a backslash and then d;
//   - a bracket expression, from [ to the ] that closes it, where a ] right
//     after the [ or after [^ is a member, and so is a class such as
//     [:alpha:]. A class escape inside one is read by PostgreSQL itself:
//     [\d-] stays [\d-], where [[[:digit:]]-] would not match 5;
//   - quoted text, from \Q to \E or the end of the pattern.
//
// A non-capturing group (?:...) is read by PostgreSQL's ARE and is not
// rewritten.
func rewriteClassEscapes(pattern string) string {
	var out strings.Builder
	out.Grow(len(pattern))
	for i := 0; i < len(pattern); {
		switch c := pattern[i]; {
		case c == '\\' && i+1 < len(pattern):
			next := pattern[i+1]
			if next == 'Q' {
				end := strings.Index(pattern[i+2:], `\E`)
				if end < 0 {
					end = len(pattern)
				} else {
					end = i + 2 + end + 2
				}
				out.WriteString(pattern[i:end])
				i = end
				continue
			}
			if form, ok := posixClassEscapes[next]; ok {
				out.WriteString(form)
			} else {
				out.WriteString(pattern[i : i+2])
			}
			i += 2
		case c == '[':
			end := bracketExpressionEnd(pattern, i)
			out.WriteString(pattern[i:end])
			i = end
		default:
			out.WriteByte(c)
			i++
		}
	}
	return out.String()
}

// bracketExpressionEnd returns the index just past the ] that closes the
// bracket expression opening at pattern[start], or len(pattern) if none does.
func bracketExpressionEnd(pattern string, start int) int {
	j := start + 1
	if j < len(pattern) && pattern[j] == '^' {
		j++
	}
	if j < len(pattern) && pattern[j] == ']' {
		j++
	}
	for j < len(pattern) {
		switch {
		case pattern[j] == ']':
			return j + 1
		case pattern[j] == '\\':
			j += 2
		case pattern[j] == '[' && j+1 < len(pattern) && pattern[j+1] == ':':
			if k := strings.Index(pattern[j+2:], ":]"); k >= 0 {
				j += 2 + k + 2
			} else {
				j++
			}
		default:
			j++
		}
	}
	return len(pattern)
}
