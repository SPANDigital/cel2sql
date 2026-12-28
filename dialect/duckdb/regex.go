package duckdb

import (
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect/internal/regexsafe"
)

// convertRE2ToDuckDB converts an RE2 regex pattern to DuckDB-compatible format.
// DuckDB uses RE2 natively, so \d, \w, \s and \b pass through unchanged. Shared
// ReDoS / unsupported-feature validation lives in regexsafe.Validate.
// Returns the converted pattern, whether it's case-insensitive, and any error.
func convertRE2ToDuckDB(re2Pattern string) (string, bool, error) {
	caseInsensitive := false
	if strings.HasPrefix(re2Pattern, "(?i)") {
		caseInsensitive = true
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

	return pattern, caseInsensitive, nil
}
