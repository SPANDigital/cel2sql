package spark

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

var (
	// fieldNameRegexp validates Spark identifier format (letter/underscore start,
	// alphanumerics + underscore body). Spark also accepts backtick-quoted
	// identifiers but we restrict to the unquoted form for safety.
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the Spark list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (83 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
all and any as authorization both call case cast check collate collation collations
column constraint create cross current_date current_path current_schema current_time
current_timestamp current_user distinct else end escape except execute false fetch
filter for foreign from full grant group having in inner intersect into is join lateral
leading left localtime natural not null offset on only or order outer overlaps
percentile_cont percentile_disc primary recursive references right select session_user
some sql table then time to trailing union unique unknown user using when where with
within
`)
)

// validateFieldName validates that a field name follows Spark naming conventions.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "Spark", 0, fieldNameRegexp, reservedSQLKeywords)
}
