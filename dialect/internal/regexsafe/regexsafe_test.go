package regexsafe

import (
	"strings"
	"testing"
)

func TestValidate_SafePatterns(t *testing.T) {
	safe := []string{
		"a+",
		"^[0-9]+$",
		`\btest\b`,
		`\d{3}-\d{4}`,
		`[a-z]+@[a-z]+\.[a-z]+`,
		"(abc)+",
		"(?:abc)",
		"(?:ab)+",  // the ? of (?: is no quantifier
		`\(?:ab`,   // an escaped ( opens no group
		`(\+a)+`,   // an escaped + is no quantifier
		`([+])+`,   // a + in a bracket expression is a member
		`(\p{L})+`, // the braces of \p{L} are no quantifier
		`\++`,      // one or more literal +
		`[(?=]x`,   // a set of (, ? and =, not a lookahead
		`[(?:]`,    // a set of (, ? and :, not a group
		"(abc)+",
		"a+b+c+",
		"(a|b){3}",  // a bounded repetition of an alternation
		"(a|b)?",    // an optional alternation
		"(?:a|b)c+", // an alternation that does not repeat
		"a|b+",      // a | outside every group
		"([|]a)+",   // a | in a bracket expression
		`(\|a)+`,    // an escaped |
		"((a)(b))+", // nested groups without an alternation
		// A brace that opens no counted repetition is literal text in RE2.
		"(a|b){red,blue}",
		"(a|b){,3}x",
		"(a|b){x}",
		"(a|b){2,x}",
		"(a{x}b)+",
		"(a+){x}",
		"a{0}", "a{0,}", "a{0,0}", "a{10}", "a{1,10}", // no leading zero on 0 or 10
		`a\{01,2}`,                            // an escaped brace
		`a[{]01,2}`,                           // a brace in a bracket expression
		"(?i)abc",                             // a flag group at the start
		"(?i:a)+b",                            // a scoped flag group
		`\\Q`,                                 // an escaped backslash and then Q
		"(?:a b)",                             // a space in a group, not in its flags
		strings.Repeat("a", MaxPatternLength), // exactly at the length limit
	}
	for _, p := range safe {
		if err := Validate(p, BracesLiteral, SetsFlat); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", p, err)
		}
	}
}

func TestValidate_RejectsWithDescriptiveMessage(t *testing.T) {
	cases := []struct {
		name    string
		pattern string
		wantSub string
	}{
		{"lookahead", "(?=foo)", "lookahead assertions"},
		{"neg_lookahead", "(?!foo)", "lookahead assertions"},
		{"lookbehind", "(?<=foo)bar", "lookbehind assertions"},
		{"neg_lookbehind", "(?<!foo)bar", "lookbehind assertions"},
		{"named_group", "(?P<name>x)", "named capture groups"},
		{"inline_flag_m", "(?m)^x", "inline flags other than"},
		{"inline_flag_s", "(?s).x", "inline flags other than"},
		{"inline_flag_after_text", "abc(?i)", "only at the start"},
		{"inline_flag_quantified_after_group", "(a+)(?i)+b", "only at the start"},
		{"inline_flag_quantified_after_alternation", "(a|aa)(?i)+b", "only at the start"},
		{"inline_flag_ungreedy_after_text", "a(?U)b", "only at the start"},
		{"inline_flag_negated_after_text", "a(?-i)b", "inline flags other than"},
		{"extended", "(?x)a b", "extended mode"},
		{"extended_spaced_count", "(?x)(a+){1, }b", "extended mode"},
		{"extended_combined", "(?ix)a", "extended mode"},
		{"extended_scoped", "(?x:a b)", "extended mode"},
		{"extended_after_text", "a(?x)", "extended mode"},
		{"double_star", "a**", "nested quantifiers"},
		{"double_plus", "a++", "nested quantifiers"},
		{"nested_quantified_group", "(a+)+", "nested quantifiers"},
		{"nested_quantified_non_capturing_group", "(?:a+)+", "nested quantifiers"},
		{"quantified_escaped_paren_in_group", `(\(?)+`, "nested quantifiers"},
		// A ) or quantifier inside a bracket expression is a member of the
		// set, and does not close the group: each of these is ([...]+)+b.
		{"nested_quantifier_class_closing_paren", "([)*a]+)+b", "nested quantifiers"},
		{"nested_quantifier_non_capturing_class_closing_paren", "(?:[)*a]+)+b", "nested quantifiers"},
		{"nested_quantifier_negated_class", "([^)]+)+b", "nested quantifiers"},
		{"nested_quantifier_class_leading_bracket", "([]a)]+)+b", "nested quantifiers"},
		{"nested_quantifier_negated_class_leading_bracket", "([^])a]+)+b", "nested quantifiers"},
		{"nested_quantifier_class_with_posix_class", "([[:alpha:])]+)+b", "nested quantifiers"},
		{"nested_quantifier_class_escaped_bracket", `([\])a]+)+b`, "nested quantifiers"},
		// Quoted text is refused, empty or not: read as one character, an
		// empty quote hid the quantifier on the group before it.
		{"quoted_bracket", `\Q[\E(a+)+]`, "quoted text"},
		{"quoted_empty_after_group", `(a+)\Q\E+b`, "quoted text"},
		{"quoted_empty_after_alternation", `(a|aa)\Q\E+b`, "quoted text"},
		{"quoted_text", `a\Qb\Ec`, "quoted text"},
		{"quoted_to_end", `a\Qb`, "quoted text"},
		{"quoted_in_bracket", `[\Q]\E]`, "quoted text"},
		// White space in a flag group: Java skips it once x is on, so
		// (?x )(a+) +b is (a+)+b there.
		{"extended_space_in_group", "(?x )(a+) +b", "extended mode"},
		{"extended_space_before_colon", "(?x :(a+) +b)", "extended mode"},
		{"space_before_flag", "(? i)a", "white space"},
		{"space_between_flags", "(?i x)a", "extended mode"},
		{"space_in_scoped_group", "(?i :a)", "white space"},
		{"tab_in_group", "(?i\t)a", "white space"},
		// An alternation in a group nested in the repeated one.
		{"quantified_alternation_nested_non_capturing", "(a|(?:aa))+b", "quantified alternation"},
		{"quantified_alternation_both_non_capturing", "(?:a|(?:aa))*b", "quantified alternation"},
		{"quantified_alternation_nested_capturing", "(a|(aa))+b", "quantified alternation"},
		{"quantified_alternation_nested_group_first", "((aa)|a)+b", "quantified alternation"},
		{"quantified_alternation_non_capturing_group_first", "(?:(?:aa)|a)+b", "quantified alternation"},
		{"quantified_alternation_in_inner_group", "(x(a|aa))+b", "quantified alternation"},
		{"quantified_alternation_counted_unbounded", "(a|(?:aa)){1,}b", "quantified alternation"},
		{"quantified_alternation_counted_range", "(a|aa){2,5}b", "quantified alternation"},
		{"quantified_alternation_counted_at_least", "(a|aa){2,}b", "quantified alternation"},
		{"quantified_alternation_counted_nested_capturing", "(a|(aa)){1,}b", "quantified alternation"},
		{"quantified_alternation_class_closing_paren", "(a|[)a])*b", "quantified alternation"},
		{"too_long", strings.Repeat("a", MaxPatternLength+1), "pattern length"},
		{"too_many_groups", strings.Repeat("()", MaxGroups+1), "capture groups"},
		{"quantified_alternation", "(a|a)*b", "quantified alternation"},
		{"too_deep", strings.Repeat("(", MaxNestingDepth+1) + "a" + strings.Repeat(")", MaxNestingDepth+1), "nesting depth"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(tc.pattern, BracesLiteral, SetsFlat)
			if err == nil {
				t.Fatalf("Validate(%q) = nil, want error containing %q", tc.pattern, tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Errorf("Validate(%q) error = %q, want substring %q", tc.pattern, err.Error(), tc.wantSub)
			}
		})
	}
}

// TestValidate_InvalidPatternCaughtByCompile covers a malformed pattern that the
// heuristic checks do not flag but RE2 cannot compile.
func TestValidate_InvalidPatternCaughtByCompile(t *testing.T) {
	err := Validate("[unterminated", BracesLiteral, SetsFlat)
	if err == nil || !strings.Contains(err.Error(), "invalid regex pattern") {
		t.Errorf("Validate(unterminated class) = %v, want 'invalid regex pattern'", err)
	}
}

// TestValidate_Braces covers a { that opens no well-formed counted repetition
// in each reading of it: literal text in RE2, literal text before a non-digit
// in PostgreSQL's ARE, and an error in Java and ICU. A count with a space or a
// leading zero is refused in every reading.
func TestValidate_Braces(t *testing.T) {
	const ok, refused = true, false
	cases := []struct {
		pattern               string
		literal, ARE, onlyNum bool
	}{
		{"a{3}", ok, ok, ok},
		{"a{3,}", ok, ok, ok},
		{"a{3,5}", ok, ok, ok},
		{"(a|b){3}", ok, ok, ok},
		{"(a|b){01,2}", refused, refused, refused},
		{"a{01}", refused, refused, refused},
		{"a{00}", refused, refused, refused},
		{"a{1,02}", refused, refused, refused},
		{"a{1, }", refused, refused, refused},
		{"a{ 1}", refused, refused, refused},
		{"a{1 ,2}", refused, refused, refused},
		{"(a{x}b)+", ok, ok, refused},
		{"(a+){x}", ok, ok, refused},
		{"(a|b){red,blue}", ok, ok, refused},
		{"(a|b){,3}x", ok, ok, refused},
		{"{x}", ok, ok, refused},
		{"a{", ok, ok, refused},
		{"a{}", ok, ok, refused},
		{"(a|b){2,x}", ok, refused, refused},
		{"a{2", ok, refused, refused},
		{"a{1,2,3}", ok, refused, refused},
	}
	for _, tc := range cases {
		for _, m := range []struct {
			mode BraceMode
			want bool
		}{{BracesLiteral, tc.literal}, {BracesLiteralBeforeNonDigit, tc.ARE}, {BracesCountOnly, tc.onlyNum}} {
			err := Validate(tc.pattern, m.mode, SetsFlat)
			if m.want && err != nil {
				t.Errorf("Validate(%q, %d) = %v, want nil", tc.pattern, m.mode, err)
			}
			if !m.want && err == nil {
				t.Errorf("Validate(%q, %d) = nil, want an error", tc.pattern, m.mode)
			}
		}
	}
}

// TestValidate_NestedSets checks rule 8 of the suite's "Regular expression
// safety": with SetsNested (ICU, Java) a bracket expression holding an
// unescaped [, a POSIX class among them, or && is refused; with SetsFlat
// (RE2, PostgreSQL's ARE) it is a set like any other. Escapes are members,
// and a [ or && outside a bracket expression is not read here.
func TestValidate_NestedSets(t *testing.T) {
	const ok, refused = true, false
	cases := []struct {
		pattern      string
		flat, nested bool
	}{
		{`^[[(]`, ok, refused},
		{`^[[:alpha:]]`, ok, refused},
		{`[^[:digit:]x]`, ok, refused},
		{`[a&&b]`, ok, refused},
		{`[]&&]`, ok, refused},
		{`[^[]`, ok, refused},
		{`^[\[(]`, ok, ok},
		{`[a\&&b]`, ok, ok},
		{`[a&b]`, ok, ok},
		{`[]a]`, ok, ok},
		{`a&&b`, ok, ok},
		{`\[a&&b`, ok, ok},
		{`[a]b[c]`, ok, ok},
		{`[\p{L}]`, ok, ok},
		{`([a[b]c)]+)+b`, refused, refused},
	}
	for _, tc := range cases {
		for _, m := range []struct {
			mode SetMode
			want bool
		}{{SetsFlat, tc.flat}, {SetsNested, tc.nested}} {
			err := Validate(tc.pattern, BracesLiteral, m.mode)
			if m.want && err != nil {
				t.Errorf("Validate(%q, sets %d) = %v, want nil", tc.pattern, m.mode, err)
			}
			if !m.want && err == nil {
				t.Errorf("Validate(%q, sets %d) = nil, want an error", tc.pattern, m.mode)
			}
		}
	}
}
