package mysql

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect/internal/regexsafe"
)

// convertRE2ToMySQL converts an RE2 regex pattern to MySQL-compatible format.
// MySQL 8.0+ uses ICU regex, which supports \d, \w, \s and \b natively, so the
// pattern passes through almost unchanged. Shared ReDoS / unsupported-feature
// validation lives in regexsafe.Validate.
// Returns the converted pattern, whether it's case-insensitive, and any error.
func convertRE2ToMySQL(re2Pattern string) (string, bool, error) {
	caseInsensitive := false
	if strings.HasPrefix(re2Pattern, "(?i)") {
		caseInsensitive = true
		re2Pattern = re2Pattern[4:]
	}

	if err := regexsafe.Validate(re2Pattern, regexsafe.BracesCountOnly, regexsafe.SetsNested); err != nil {
		return "", false, err
	}

	// The pattern reaches the engine as written: (?:...) is read natively,
	// and rewriting the text "(?:" would also change a bracket expression
	// such as [(?:] or an escape such as \(?: (conformance SPEC.md,
	// "Rewriting regular expressions").
	pattern := re2Pattern

	return pattern, caseInsensitive, nil
}
