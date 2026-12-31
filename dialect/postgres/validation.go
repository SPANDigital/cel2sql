package postgres

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

const (
	// maxPostgreSQLIdentifierLength is the maximum length for PostgreSQL identifiers
	// PostgreSQL's NAMEDATALEN is 64 bytes (including null terminator), so max usable length is 63
	maxPostgreSQLIdentifierLength = 63
)

var (
	// fieldNameRegexp validates PostgreSQL identifier format
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the PostgreSQL list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (101 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
all analyse analyze and any array as asc asymmetric authorization binary both case cast
check collate collation column concurrently constraint create cross current_catalog
current_date current_role current_schema current_time current_timestamp current_user
default deferrable desc distinct do else end except false fetch for foreign freeze from
full grant group having ilike in initially inner intersect into is isnull join lateral
leading left like limit localtime localtimestamp natural not notnull null offset on only
or order outer overlaps placing primary references returning right select session_user
similar some symmetric system_user table tablesample then to trailing true union unique
user using variadic verbose when where window with
`)
)

// validateFieldName validates that a field name follows PostgreSQL naming conventions
// and is safe to use in SQL queries without quoting.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "PostgreSQL", maxPostgreSQLIdentifierLength, fieldNameRegexp, reservedSQLKeywords)
}
