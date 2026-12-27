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

// BraceMode says how a dialect's regex engine reads a { that does not open a
// well-formed counted repetition, {n}, {n,} or {n,m}: a { before text that is
// not a count, such as {x} or {red,blue}, or with no closing }.
type BraceMode int

const (
	// BracesLiteral is RE2's reading (DuckDB, BigQuery): such a brace is
	// literal text.
	BracesLiteral BraceMode = iota
	// BracesLiteralBeforeNonDigit is PostgreSQL's ARE reading: a { followed
	// by a character other than a digit is literal text, and a { followed by
	// a digit opens a bound, which must be well formed: a{x} matches a{x},
	// and a{2,x} does not compile.
	BracesLiteralBeforeNonDigit
	// BracesCountOnly is the reading of Java regular expressions (Spark,
	// OpenSearch) and ICU (MySQL): every { opens a counted repetition, and
	// one that is not well formed does not compile ("Illegal repetition").
	BracesCountOnly
)

// SetMode says how a dialect's regex engine reads a [ inside a bracket
// expression, and the two characters && there.
type SetMode int

const (
	// SetsFlat is the reading of RE2 (DuckDB, BigQuery) and PostgreSQL's
	// ARE: a [ in a bracket expression is a member of the set, unless it
	// opens a class such as [:alpha:], and && is two members.
	SetsFlat SetMode = iota
	// SetsNested is the reading of ICU (MySQL) and Java (Spark,
	// OpenSearch): a [ in a bracket expression opens a nested class, and &&
	// is an intersection. ^[[(] fails to compile there, [[:alpha:]] is the
	// set of :, a, l, p and h in Java, and [a&&b] matches nothing.
	SetsNested
)

// Validate runs the dialect-agnostic security checks on an RE2 pattern.
// braces is how the dialect's engine reads a { that opens no counted
// repetition: Validate refuses such a brace where the engine would reject it,
// so that conversion fails rather than the query. sets is how it reads a [
// or && in a bracket expression: with SetsNested, Validate refuses a bracket
// expression holding either (an escaped \[ is fine), so that every bracket
// expression of a pattern it accepts ends where RE2 ends it (conformance
// SPEC.md, "Regular expression safety", rule 8).
//
// Callers should strip any leading (?i) case-insensitivity flag before calling
// Validate (the flag's handling is dialect-specific); Validate still rejects
// inline flags other than (?i), an inline flag group anywhere but at the start
// of the pattern, extended mode (?x), white space in a flag group and quoted
// text \Q...\E. It returns a non-nil error describing the first problem
// found, or nil if the pattern is safe to convert.
func Validate(pattern string, braces BraceMode, sets SetMode) error {
	// 1. Length cap to bound the cost of every subsequent scan.
	if len(pattern) > MaxPatternLength {
		return fmt.Errorf("pattern length %d exceeds limit of %d characters", len(pattern), MaxPatternLength)
	}

	// Quoted text, \Q...\E, is refused on every dialect: read as one
	// character it hides a quantifier that follows an empty quote, so
	// (a+)\Q\E+b, which is (a+)+b, passed the nested-quantifier check, and
	// the engines do not all read it the same way.
	if hasQuotedText(pattern) {
		return errors.New("quoted text \\Q...\\E is not supported")
	}

	if sets == SetsNested && hasNestedSetSyntax(pattern) {
		return errors.New("a [ (other than an escaped \\[) or && in a bracket expression is read as a nested class or an intersection on this dialect; it is not supported")
	}

	// The structural checks below read the pattern with each bracket
	// expression and escape replaced by one ordinary character (see
	// maskLiterals): a ( ) | or quantifier inside [...] is a member of the
	// set, not syntax, and read as syntax it could close a group early and
	// hide a nested quantifier: ([)*a]+)+b is ([...]+)+b.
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
	if err := checkInlineFlags(masked); err != nil {
		return err
	}
	if err := checkBraces(masked, braces); err != nil {
		return err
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

// hasQuotedText reports whether pattern has a \Q escape anywhere, in a
// bracket expression too. An escaped backslash, \\Q, is a backslash and then
// Q, and is not one.
func hasQuotedText(pattern string) bool {
	for i := 0; i+1 < len(pattern); i++ {
		if pattern[i] == '\\' {
			if pattern[i+1] == 'Q' {
				return true
			}
			i++
		}
	}
	return false
}

// hasNestedSetSyntax reports whether a bracket expression of pattern holds a
// [ that is not escaped, a POSIX class such as [:alpha:] among them, or the
// two characters &&. RE2 reads such a [ as a member and && as two members;
// ICU and Java read a nested class and an intersection. An escape, inside a
// bracket expression or out of one, is one character: \[ and \& are
// members. An unterminated bracket expression is left to the compile check.
func hasNestedSetSyntax(pattern string) bool {
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '\\':
			i = skipEscape(pattern, i)
		case '[':
			end := bracketEnd(pattern, i)
			if end < 0 {
				return false
			}
			j := i + 1
			if j < end && pattern[j] == '^' {
				j++
			}
			for j < end {
				switch {
				case pattern[j] == '\\':
					j = skipEscape(pattern, j)
				case pattern[j] == '[':
					return true
				case pattern[j] == '&' && j+1 < end && pattern[j+1] == '&':
					return true
				default:
					j++
				}
			}
			i = end + 1
		default:
			i++
		}
	}
	return false
}

// maskLiterals returns pattern with each piece that matches a character, and
// holds no group, alternation or quantifier, replaced by the single character
// x: a bracket expression from [ to the ] that closes it, and an escape such
// as \( or \d (with its braces, for \p{Greek} and \x{41}). Validate refuses
// quoted text, \Q...\E, before it calls maskLiterals. In a bracket expression
// a ] right after the [ or after [^ is a member, and so are a class such as
// [:alpha:] and an escaped character. The result has the groups, alternations
// and quantifiers of the pattern and nothing else that the structural checks
// read as syntax. An unterminated bracket expression is left as it stands:
// the pattern does not compile, and Validate rejects it.
func maskLiterals(pattern string) string {
	var b strings.Builder
	b.Grow(len(pattern))
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '\\':
			i = skipEscape(pattern, i)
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

// checkInlineFlags refuses an inline flag group that the engines read
// differently. Extended mode, (?x) alone or with other flags, makes Java and
// PostgreSQL ignore white space in the pattern, so a{1, } is a{1,} there and
// literal text in RE2, which does not have the flag. A flag group with white
// space in it, (?x ), (?x :...), (? i) or (?i x), is refused as well: Java
// skips the space once x is on, so (?x )(a+) +b is (a+)+b there. The flag
// part of a group is every letter, - and white space after the (?, so x or a
// space anywhere in it is refused whatever follows. A standalone flag group,
// such as (?i) or (?-s), is allowed only at the start of the pattern: after an
// atom RE2 attaches a quantifier that follows the group to the atom, so
// (a+)(?i)+b is (a+)+b, which the nested-quantifier check would not see, and
// PostgreSQL, MySQL and Java reject the pattern. The flags other than (?i)
// that a group may set are refused here as before: (?m), (?s) and (?-...).
// pattern is the one maskLiterals returns.
func checkInlineFlags(pattern string) error {
	for i := 0; i+1 < len(pattern); i++ {
		if pattern[i] != '(' || pattern[i+1] != '?' {
			continue
		}
		j := i + 2
		for j < len(pattern) && (isASCIILetter(pattern[j]) || pattern[j] == '-' || isASCIISpace(pattern[j])) {
			j++
		}
		flags := pattern[i+2 : j]
		switch {
		case strings.ContainsRune(flags, 'x'):
			return errors.New("extended mode (?x) is not supported")
		case strings.ContainsAny(flags, " \t\n\r\f\v"):
			return errors.New("white space in an inline flag group is not supported")
		}
		if j == i+2 || j == len(pattern) || (pattern[j] != ')' && pattern[j] != ':') {
			continue // (?:, (?=, (?P<name>, ... or no flag group
		}
		switch {
		case strings.ContainsAny(flags, "ms-"):
			return errors.New("inline flags other than (?i) are not supported")
		case pattern[j] == ')' && i > 0:
			return errors.New("an inline flag group such as (?i) is supported only at the start of the pattern")
		}
	}
	return nil
}

func isASCIISpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// checkBraces refuses a { that does not open a well-formed counted repetition
// where the engines disagree on it or the dialect's engine rejects it. A
// well-formed count is {n}, {n,} or {n,m}, of ASCII digits with no spaces and
// no leading zero on a number of more than one digit (countedRepeatAt). A
// count with a space or such a leading zero, {1, } or {01,2}, is refused on
// every dialect: RE2 reads it as literal text, and PostgreSQL, MySQL and Java
// as a count or an error. Any other brace, such as {x}, {red,blue} or a {
// with no closing }, is literal text in RE2 and is refused where braces says
// the engine rejects it. pattern is the one maskLiterals returns, so a brace
// in a bracket expression or after a backslash, \{ or \p{L}, is not seen.
func checkBraces(pattern string, braces BraceMode) error {
	for i := 0; i < len(pattern); i++ {
		if pattern[i] != '{' {
			continue
		}
		if ok, _ := countedRepeatAt(pattern, i); ok {
			continue
		}
		if text, ok := ambiguousCountAt(pattern, i); ok {
			return fmt.Errorf("repetition count %s has a space or a leading zero, which regex engines read differently; write it as {n}, {n,} or {n,m}", text)
		}
		switch braces {
		case BracesLiteral:
		case BracesLiteralBeforeNonDigit:
			if i+1 < len(pattern) && isASCIIDigit(pattern[i+1]) {
				return errors.New("a { followed by a digit must open a repetition count {n}, {n,} or {n,m} on this dialect")
			}
		default:
			return errors.New("a { must open a repetition count {n}, {n,} or {n,m} on this dialect; write a literal brace as \\{")
		}
	}
	return nil
}

// ambiguousCountAt reports whether pattern[i:] opens with a brace that holds
// only digits, commas and white space, at least one digit, and a space or a
// number of more than one digit with a leading zero, such as {01,2}, {1, } or
// { 3}, and returns the brace.
func ambiguousCountAt(pattern string, i int) (string, bool) {
	end := strings.IndexByte(pattern[i:], '}')
	if end < 0 {
		return "", false
	}
	body := pattern[i+1 : i+end]
	digits, space, leadingZero := false, false, false
	for k := 0; k < len(body); k++ {
		c := body[k]
		switch {
		case isASCIIDigit(c):
			digits = true
			if c == '0' && (k == 0 || !isASCIIDigit(body[k-1])) && k+1 < len(body) && isASCIIDigit(body[k+1]) {
				leadingZero = true
			}
		case c == ',':
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			space = true
		default:
			return "", false
		}
	}
	if !digits || (!space && !leadingZero) {
		return "", false
	}
	return pattern[i : i+end+1], true
}

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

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
// which RE2 reads as literal text (checkBraces refuses it where the engine
// does not), are not refused here. The pattern is the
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

// countedRepeatAt reports whether pattern[i:] opens with a well-formed
// counted repetition, {n}, {n,} or {n,m}, and whether it has a comma. Each
// number is ASCII digits with no leading zero unless it is 0. checkBraces
// refuses, or lets through as literal text, every other brace.
func countedRepeatAt(pattern string, i int) (ok, comma bool) {
	if i >= len(pattern) || pattern[i] != '{' {
		return false, false
	}
	j, ok := countNumberEnd(pattern, i+1)
	if !ok {
		return false, false
	}
	if j < len(pattern) && pattern[j] == ',' {
		comma = true
		j++
		if j < len(pattern) && isASCIIDigit(pattern[j]) {
			if j, ok = countNumberEnd(pattern, j); !ok {
				return false, false
			}
		}
	}
	if j < len(pattern) && pattern[j] == '}' {
		return true, comma
	}
	return false, false
}

// countNumberEnd returns the offset just past the number of a count that
// starts at pattern[i], and false if there is none or it has a leading zero.
func countNumberEnd(pattern string, i int) (int, bool) {
	j := i
	for j < len(pattern) && isASCIIDigit(pattern[j]) {
		j++
	}
	if j == i || (pattern[i] == '0' && j-i > 1) {
		return j, false
	}
	return j, true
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
