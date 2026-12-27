package bigquery

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect/internal/regexsafe"
)

// convertRE2ToBigQuery converts an RE2 regex pattern to BigQuery-compatible format.
// BigQuery uses RE2 natively, so \d, \w, \s and \b pass through unchanged. Shared
// ReDoS / unsupported-feature validation lives in regexsafe.Validate.
//
// A leading (?i) stays in the pattern, which REGEXP_CONTAINS honours ("(?flags)
// set flags within current group", RE2 syntax), so caseInsensitive is always
// reported as false; the flag is only stripped for validation.
// Returns the converted pattern, whether it's case-insensitive, and any error.
func convertRE2ToBigQuery(re2Pattern string) (string, bool, error) {
	flag := ""
	if strings.HasPrefix(re2Pattern, "(?i)") {
		flag = "(?i)"
		re2Pattern = re2Pattern[4:]
	}

	if err := regexsafe.Validate(re2Pattern, regexsafe.BracesLiteral, regexsafe.SetsFlat); err != nil {
		return "", false, err
	}

	// The pattern reaches the engine as written: (?:...) is read natively,
	// and rewriting the text "(?:" would also change a bracket expression
	// such as [(?:] or an escape such as \(?: (conformance SPEC.md,
	// "Rewriting regular expressions").
	pattern := re2Pattern

	return flag + pattern, false, nil
}
