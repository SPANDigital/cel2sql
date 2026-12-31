package duckdb

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

var (
	// fieldNameRegexp validates DuckDB identifier format.
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the DuckDB list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (105 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
all analyse analyze and anti any array as asc asof asymmetric at authorization binary
both by case cast check collate collation column concurrently constraint create cross
default deferrable desc describe distinct do else end except false fetch for foreign
freeze from full glob group having ilike in initially inner intersect into is isnull
join lambda lateral leading left like limit natural not notnull null offset on only or
order outer overlaps pivot pivot_longer pivot_wider placing positional primary qualify
references returning right select semi show similar some summarize symmetric table
tablesample then to trailing true union unique unpack unpivot using variadic verbose
when where window with
`)
)

// validateFieldName validates that a field name follows DuckDB naming conventions.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "DuckDB", 0, fieldNameRegexp, reservedSQLKeywords)
}
