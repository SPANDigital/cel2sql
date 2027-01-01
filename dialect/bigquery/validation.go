package bigquery

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

var (
	// fieldNameRegexp validates BigQuery identifier format.
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the BigQuery list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (97 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
all and any array as asc assert_rows_modified at between by case cast collate contains
create cross cube current default define desc distinct else end enum escape except
exclude exists extract false fetch following for from full graph_table group grouping
groups hash having if ignore in inner intersect interval into is join lateral left like
limit lookup merge natural new no not null nulls of on or order outer over partition
preceding proto qualify range recursive respect right rollup rows select set some struct
tablesample then to treat true unbounded union unnest using when where window with
within
`)
)

// maxBigQueryAliasLength is BigQuery's limit on the length of an alias, 300
// characters.
const maxBigQueryAliasLength = 300

// validateLoopVariableName validates a loop variable's name as
// validateFieldName does, against BigQuery's 300-character limit on an alias.
func validateLoopVariableName(name string) error {
	return identsafe.ValidateFieldName(name, "BigQuery", maxBigQueryAliasLength, fieldNameRegexp, reservedSQLKeywords)
}

// maxBigQueryColumnNameLength is BigQuery's limit on the length of a column
// name, 300 characters (GoogleSQL for BigQuery, "Column names"; conformance
// SPEC.md, "Limits", Column names).
const maxBigQueryColumnNameLength = 300

// validateFieldName validates that a field name follows BigQuery naming
// conventions, and is at most 300 characters long.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "BigQuery", maxBigQueryColumnNameLength, fieldNameRegexp, reservedSQLKeywords)
}
