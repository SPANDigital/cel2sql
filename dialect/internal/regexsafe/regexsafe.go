// Package regexsafe centralises the RE2 ReDoS / unsupported-feature validation
// shared by every SQL dialect's regex conversion.
//
// Each dialect previously reimplemented this validation in its own regex.go,
// and the copies had drifted (some compiled the pattern first, the
// nested-quantifier and nesting-depth loops were written differently, error
// wording diverged). A single implementation guarantees that a check tightened
// for one dialect protects all of them. Only the dialect-specific parts —
// case-insensitivity handling and the final character-class / non-capturing
// group transform — remain in each dialect's regex.go.
package regexsafe

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Pattern complexity limits to prevent ReDoS attacks (CWE-1333).
const (
	// MaxPatternLength caps the raw pattern length.
	MaxPatternLength = 500
	// MaxGroups caps the number of capture groups.
	MaxGroups = 20
	// MaxNestingDepth caps how deeply groups may nest.
	MaxNestingDepth = 10
)

// Validate runs the dialect-agnostic security checks on an RE2 pattern.
//
// Callers should strip any leading (?i) case-insensitivity flag before calling
// Validate (the flag's handling is dialect-specific); Validate still rejects
// inline flags other than (?i). It returns a non-nil error describing the first
// problem found, or nil if the pattern is safe to convert.
func Validate(pattern string) error {
	// 1. Length cap to bound the cost of every subsequent scan.
	if len(pattern) > MaxPatternLength {
		return fmt.Errorf("pattern length %d exceeds limit of %d characters", len(pattern), MaxPatternLength)
	}

	// The structural checks below read the pattern with each bracket
	// expression, escape and quoted text replaced by one ordinary character
	// (see maskLiterals): a ( ) | or quantifier inside [...] is a member of
	// the set, not syntax, and read as syntax it could close a group early
	// and hide a nested quantifier: ([)*a]+)+b is ([...]+)+b.
	masked := maskLiterals(pattern)

	// 2. Reject features RE2 forbids or that cel2sql does not translate.
	// This runs before the compile check below so these patterns get a
	// descriptive message rather than Go's generic "invalid Perl syntax".
	if strings.Contains(masked, "(?=") || strings.Contains(masked, "(?!") {
		return errors.New("lookahead assertions (?=...), (?!...) are not supported")
	}
	if strings.Contains(masked, "(?<=") || strings.Contains(masked, "(?<!") {
		return errors.New("lookbehind assertions (?<=...), (?<!...) are not supported")
	}
	if strings.Contains(masked, "(?P<") {
		return errors.New("named capture groups (?P<name>...) are not supported")
	}
	if strings.Contains(masked, "(?m") || strings.Contains(masked, "(?s") || strings.Contains(masked, "(?-") {
		return errors.New("inline flags other than (?i) are not supported")
	}

	// 3. Catastrophic adjacent quantifiers, e.g. a++ / a*+.
	if matched, _ := regexp.MatchString(`[*+][*+]`, masked); matched {
		return errors.New("regex contains catastrophic nested quantifiers that could cause ReDoS")
	}

	// 4. A quantified group whose body is itself quantified, e.g. (a+)+.
	if err := checkNestedQuantifiers(masked); err != nil {
		return err
	}

	// 5. Capture-group count.
	groupCount := strings.Count(masked, "(")
	if groupCount > MaxGroups {
		return fmt.Errorf("regex contains %d capture groups, exceeds limit of %d", groupCount, MaxGroups)
	}

	// 6. Quantified alternation, e.g. (a|a)*b, also where the alternation is
	// in a nested group: (a|(?:aa))+b, (x(a|aa))+b.
	if hasQuantifiedAlternation(masked) {
		return errors.New("regex contains quantified alternation that could cause ReDoS")
	}

	// 7. Group nesting depth.
	if depth := maxGroupDepth(masked); depth > MaxNestingDepth {
		return fmt.Errorf("nesting depth %d exceeds limit of %d", depth, MaxNestingDepth)
	}

	// 8. Final catch-all: the pattern must compile under RE2. Runs last so the
	// heuristic checks above can return their descriptive messages for the
	// patterns Go's regexp rejects with a generic parse error.
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("invalid regex pattern: %w", err)
	}

	return nil
}

// maskLiterals returns pattern with each piece that matches a character, and
// holds no group, alternation or quantifier, replaced by the single character
// x: a bracket expression from [ to the ] that closes it, an escape such as \(
// or \d (with its braces, for \p{Greek} and \x{41}), and quoted text from \Q
// to \E or the end. In a bracket expression a ] right after the [ or after
// [^ is a member, and so are a class such as [:alpha:] and an escaped
// character. The result has the groups, alternations and quantifiers of the
// pattern and nothing else that the structural checks read as syntax. An
// unterminated bracket expression is left as it stands: the pattern does not
// compile, and Validate rejects it.
func maskLiterals(pattern string) string {
	var b strings.Builder
	b.Grow(len(pattern))
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '\\':
			if i+1 < len(pattern) && pattern[i+1] == 'Q' {
				end := strings.Index(pattern[i+2:], `\E`)
				if end < 0 {
					i = len(pattern)
				} else {
					i += 2 + end + 2
				}
			} else {
				i = skipEscape(pattern, i)
			}
			b.WriteByte('x')
		case '[':
			end := bracketEnd(pattern, i)
			if end < 0 {
				b.WriteString(pattern[i:])
				return b.String()
			}
			b.WriteByte('x')
			i = end + 1
		default:
			b.WriteByte(pattern[i])
			i++
		}
	}
	return b.String()
}

// skipEscape returns the offset just past the escape that begins with the
// backslash at pattern[i], including a braced argument: \p{Greek}, \x{41}.
func skipEscape(pattern string, i int) int {
	if i+2 < len(pattern) && pattern[i+2] == '{' && strings.ContainsRune("pPx", rune(pattern[i+1])) {
		if end := strings.IndexByte(pattern[i+2:], '}'); end >= 0 {
			return i + 2 + end + 1
		}
	}
	return min(i+2, len(pattern))
}

// bracketEnd returns the offset of the ] that closes the bracket expression
// opening at pattern[start], or -1 if none does.
func bracketEnd(pattern string, start int) int {
	i := start + 1
	if i < len(pattern) && pattern[i] == '^' {
		i++
	}
	if i < len(pattern) && pattern[i] == ']' {
		i++ // a ] first in the set is a member
	}
	for i < len(pattern) {
		switch {
		case pattern[i] == '\\':
			i = skipEscape(pattern, i)
		case pattern[i] == ']':
			return i
		case strings.HasPrefix(pattern[i:], "[:"):
			if end := strings.Index(pattern[i+2:], ":]"); end >= 0 {
				i += 2 + end + 2
			} else {
				i++
			}
		default:
			i++
		}
	}
	return -1
}

// checkNestedQuantifiers rejects a quantified group that itself contains a
// quantifier (the (a+)+ catastrophic-backtracking shape). It tracks, per open
// group, whether a quantifier has been seen inside it, and when a group closes
// with a trailing quantifier while already containing one, flags it.
func checkNestedQuantifiers(pattern string) error {
	depth := 0
	groupHasQuantifier := make([]bool, 0)

	for i := 0; i < len(pattern); i++ {
		char := pattern[i]

		switch char {
		case '\\':
			// Skip the escaped character: \( opens no group, and \+ is
			// no quantifier.
			i++
		case '(':
			depth++
			groupHasQuantifier = append(groupHasQuantifier, false)
			// The ? of (?: and of (?i) opens a group and quantifies
			// nothing: (?:ab)+ holds no quantifier (conformance SPEC.md,
			// "Rewriting regular expressions").
			if i+1 < len(pattern) && pattern[i+1] == '?' {
				i++
			}
		case ')':
			if depth > 0 {
				depth--
				if i+1 < len(pattern) {
					if quantifierAt(pattern, i+1) {
						if len(groupHasQuantifier) > 0 && groupHasQuantifier[len(groupHasQuantifier)-1] {
							return errors.New("regex contains catastrophic nested quantifiers that could cause ReDoS")
						}
					}
				}
				if len(groupHasQuantifier) > 0 {
					// Propagate "contains a quantifier" up to the enclosing group.
					if len(groupHasQuantifier) > 1 && groupHasQuantifier[len(groupHasQuantifier)-1] {
						groupHasQuantifier[len(groupHasQuantifier)-2] = true
					}
					groupHasQuantifier = groupHasQuantifier[:len(groupHasQuantifier)-1]
				}
			}
		case '*', '+', '?', '{':
			if len(groupHasQuantifier) > 0 && quantifierAt(pattern, i) {
				groupHasQuantifier[len(groupHasQuantifier)-1] = true
			}
		}
	}

	return nil
}

// hasQuantifiedAlternation reports whether a group that holds an alternation,
// at its own level or in a group nested in it, repeats without bound: it is
// followed by *, + or a {n,} or {n,m} repetition. (a|aa)+b, (a|(?:aa))+b and
// (x(a|aa))+b each try every way of splitting a run of a among the
// alternatives. A | outside every group, as in a|b+, an alternation in a
// group that is not repeated, (?:a|b)c+, a bounded repetition, (a|b){3} or
// (a|b)?, and a brace that opens no counted repetition, (a|b){red,blue},
// which RE2 reads as literal text, are not refused. The pattern is the
// one maskLiterals returns, so a | in a bracket expression or after a
// backslash is no alternation.
func hasQuantifiedAlternation(pattern string) bool {
	var hasAlt []bool // per open group: holds an alternation
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '\\':
			i++
		case '(':
			hasAlt = append(hasAlt, false)
		case '|':
			if len(hasAlt) > 0 {
				hasAlt[len(hasAlt)-1] = true
			}
		case ')':
			if len(hasAlt) == 0 {
				continue
			}
			alt := hasAlt[len(hasAlt)-1]
			hasAlt = hasAlt[:len(hasAlt)-1]
			if !alt {
				continue
			}
			if unboundedRepeatAt(pattern, i+1) {
				return true
			}
			if len(hasAlt) > 0 {
				hasAlt[len(hasAlt)-1] = true
			}
		}
	}
	return false
}

// unboundedRepeatAt reports whether pattern[i:] opens with *, + or a counted
// repetition with a comma, {n,} or {n,m}.
func unboundedRepeatAt(pattern string, i int) bool {
	if i < len(pattern) && (pattern[i] == '*' || pattern[i] == '+') {
		return true
	}
	ok, comma := countedRepeatAt(pattern, i)
	return ok && comma
}

// quantifierAt reports whether pattern[i:] opens with a quantifier: *, +, ?
// or a counted repetition, {n}, {n,} or {n,m}.
func quantifierAt(pattern string, i int) bool {
	if i < len(pattern) && (pattern[i] == '*' || pattern[i] == '+' || pattern[i] == '?') {
		return true
	}
	ok, _ := countedRepeatAt(pattern, i)
	return ok
}

// countedRepeatAt reports whether pattern[i:] opens with a counted
// repetition, {n}, {n,} or {n,m}, and whether it has a comma. RE2 reads any
// other brace, such as {red,blue}, {,3} or {2,x}, as literal text.
func countedRepeatAt(pattern string, i int) (ok, comma bool) {
	if i >= len(pattern) || pattern[i] != '{' {
		return false, false
	}
	j := i + 1
	start := j
	for j < len(pattern) && pattern[j] >= '0' && pattern[j] <= '9' {
		j++
	}
	if j == start {
		return false, false
	}
	if j < len(pattern) && pattern[j] == ',' {
		comma = true
		j++
		for j < len(pattern) && pattern[j] >= '0' && pattern[j] <= '9' {
			j++
		}
	}
	if j < len(pattern) && pattern[j] == '}' {
		return true, comma
	}
	return false, false
}

// maxGroupDepth returns the deepest level of nested (unescaped) groups.
func maxGroupDepth(pattern string) int {
	maxDepth := 0
	current := 0
	for i := 0; i < len(pattern); i++ {
		if i > 0 && pattern[i-1] == '\\' {
			continue
		}
		switch pattern[i] {
		case '(':
			current++
			if current > maxDepth {
				maxDepth = current
			}
		case ')':
			if current > 0 {
				current--
			}
		}
	}
	return maxDepth
}
