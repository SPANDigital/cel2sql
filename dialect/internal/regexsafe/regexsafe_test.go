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
		strings.Repeat("a", MaxPatternLength), // exactly at the length limit
	}
	for _, p := range safe {
		if err := Validate(p); err != nil {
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
		{"nested_quantifier_after_quoted_bracket", `\Q[\E(a+)+]`, "nested quantifiers"},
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
			err := Validate(tc.pattern)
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
	err := Validate("[unterminated")
	if err == nil || !strings.Contains(err.Error(), "invalid regex pattern") {
		t.Errorf("Validate(unterminated class) = %v, want 'invalid regex pattern'", err)
	}
}
