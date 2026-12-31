package sqlite

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

var (
	// fieldNameRegexp validates SQLite identifier format.
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the SQLite list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (63 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
add all alter and as autoincrement between case cast check collate commit constraint
create current_date current_time current_timestamp default deferrable delete distinct
drop else escape except exists foreign from group having in index insert intersect into
is isnull join limit not nothing notnull null on or order primary raise references
returning select set table then to transaction union unique update using values when
where
`)
)

// validateFieldName validates that a field name follows SQLite naming conventions.
// SQLite imposes no practical identifier-length limit, so no maximum is enforced.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "SQLite", 0, fieldNameRegexp, reservedSQLKeywords)
}
