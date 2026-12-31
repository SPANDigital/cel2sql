package mysql

import (
	"regexp"

	"github.com/spandigital/cel2sql/v4/dialect/internal/identsafe"
)

const (
	// maxMySQLIdentifierLength is the maximum length for MySQL identifiers.
	maxMySQLIdentifierLength = 64
)

var (
	// fieldNameRegexp validates MySQL identifier format.
	fieldNameRegexp = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

	// reservedSQLKeywords is the MySQL list of the conformance suite's SPEC.md,
	// appendix "Reserved words" (264 words, suite v0.30.0): a field name or an
	// iteration variable on it is refused, matched ignoring case; any other word is
	// accepted. The text is copied from SPEC.md as it stands, and
	// conformance/reserved_words_test.go checks that it still equals the appendix.
	reservedSQLKeywords = identsafe.Words(`
accessible add all alter analyze and as asc asensitive before between bigint binary blob
both by call cascade case change char character check collate column condition
constraint continue convert create cross cube cume_dist current_date current_time
current_timestamp current_user cursor database databases day_hour day_microsecond
day_minute day_second dec decimal declare default delayed delete dense_rank desc
describe deterministic distinct distinctrow div double drop dual each else elseif empty
enclosed escaped except exists exit explain false fetch first_value float float4 float8
for force foreign from fulltext function generated get grant group grouping groups
having high_priority hour_microsecond hour_minute hour_second if ignore in index infile
inner inout insensitive insert int int1 int2 int3 int4 int8 integer intersect interval
into io_after_gtids io_before_gtids is iterate join json_table key keys kill lag
last_value lateral lead leading leave left like limit linear lines load localtime
localtimestamp lock long longblob longtext loop low_priority master_bind
master_ssl_verify_server_cert match maxvalue mediumblob mediumint mediumtext middleint
minute_microsecond minute_second mod modifies natural no_write_to_binlog not nth_value
ntile null numeric of on optimize optimizer_costs option optionally or order out outer
outfile over partition percent_rank precision primary procedure purge qualify range rank
read read_write reads real recursive references regexp release rename repeat replace
require resignal restrict return revoke right rlike row row_number rows schema schemas
second_microsecond select sensitive separator set show signal smallint spatial specific
sql sql_big_result sql_calc_found_rows sql_small_result sqlexception sqlstate sqlwarning
ssl starting stored straight_join system table tablesample terminated then tinyblob
tinyint tinytext to trailing trigger true undo union unique unlock unsigned update usage
use using utc_date utc_time utc_timestamp values varbinary varchar varcharacter varying
virtual when where while window with write xor year_month zerofill
`)
)

// validateLoopVariableName validates a loop variable's name as
// validateFieldName does, against MySQL's 256-character limit on an alias.
func validateLoopVariableName(name string) error {
	return identsafe.ValidateFieldName(name, "MySQL", maxMySQLAliasLength, fieldNameRegexp, reservedSQLKeywords)
}

// validateFieldName validates that a field name follows MySQL naming conventions.
func validateFieldName(name string) error {
	return identsafe.ValidateFieldName(name, "MySQL", maxMySQLIdentifierLength, fieldNameRegexp, reservedSQLKeywords)
}
