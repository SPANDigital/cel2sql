// Package mysql implements the MySQL SQL dialect for cel2sql.
package mysql

import (
	"fmt"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/internal/tsfrac"
)

// Dialect implements dialect.Dialect for MySQL 8.0+.
type Dialect struct{}

// New creates a new MySQL dialect.
func New() *Dialect {
	return &Dialect{}
}

func init() {
	dialect.Register(dialect.MySQL, func() dialect.Dialect { return New() })
}

// Ensure Dialect implements dialect.Dialect at compile time.
var _ dialect.Dialect = (*Dialect)(nil)
var _ dialect.DurationValuesDialect = (*Dialect)(nil)
var _ dialect.TimestampFromSecondsWriter = (*Dialect)(nil)

// A timestamp literal with a fraction of a second is CAST(s AS DATETIME(6)).
var _ dialect.TimestampLiteralWriter = (*Dialect)(nil)

// MySQL writes a nested JSON access as one path, its own regex match against
// a pattern expression, its own list concatenation, its own join of a LIKE
// pattern built at run time, a map or filter as a derived table, and the
// membership of a JSON value in a list with MEMBER OF.
var (
	_ dialect.JSONPathAccessWriter             = (*Dialect)(nil)
	_ dialect.RegexMatchExprWriter             = (*Dialect)(nil)
	_ dialect.ListConcatWriter                 = (*Dialect)(nil)
	_ dialect.LikePatternConcatWriter          = (*Dialect)(nil)
	_ dialect.ListSubquerySourceWriter         = (*Dialect)(nil)
	_ dialect.JSONValueMembershipWriter        = (*Dialect)(nil)
	_ dialect.JSONNullTestWriter               = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissing       = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissingOf     = (*Dialect)(nil)
	_ dialect.JSONListMembershipNullPropagator = (*Dialect)(nil)
	_ dialect.AnyOfComparisonWriter            = (*Dialect)(nil)
)

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.MySQL }

// --- Literals ---

// WriteStringLiteral writes a MySQL string literal, escaping quotes and backslashes.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	w.WriteString("'")
	w.WriteString(escapeStringLiteral(value))
	w.WriteString("'")
}

// escapeStringLiteral escapes a value for use inside a single-quoted MySQL
// string literal.
//
// MySQL treats a backslash inside a quoted string as an escape character unless the
// NO_BACKSLASH_ESCAPES SQL mode is enabled, which it is not by default.
// A value ending in a backslash would otherwise swallow the quote that follows
// it and let the rest of the value run on as SQL, so backslashes are doubled
// before the quote itself is escaped.
func escapeStringLiteral(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", "''")
	return escaped
}

// WriteBytesLiteral writes a MySQL hex-encoded byte literal (X'...').
func (d *Dialect) WriteBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("X'")
	for _, b := range value {
		fmt.Fprintf(w, "%02x", b)
	}
	w.WriteString("'")
	return nil
}

// WriteParamPlaceholder writes a MySQL positional parameter (?).
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, _ int) {
	w.WriteString("?")
}

// --- Operators ---

// WriteStringConcat writes MySQL string concatenation using CONCAT().
func (d *Dialect) WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	w.WriteString("CONCAT(")
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeRHS(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteRegexMatch writes target REGEXP 'pattern', or
// REGEXP_LIKE(target, 'pattern', 'i') when the match ignores case. REGEXP
// follows the column's collation, which may compare case-sensitively; the
// match type 'i' ignores case whatever the collation, as CEL's (?i) does.
func (d *Dialect) WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, caseInsensitive bool) error {
	if caseInsensitive {
		w.WriteString("REGEXP_LIKE(")
		if err := writeTarget(); err != nil {
			return err
		}
		w.WriteString(", ")
		d.WriteStringLiteral(w, pattern)
		w.WriteString(", 'i')")
		return nil
	}
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(" REGEXP ")
	d.WriteStringLiteral(w, pattern)
	return nil
}

// WriteRegexMatchExpr writes target REGEXP pattern for a pattern that is not
// a literal. It implements dialect.RegexMatchExprWriter; ~ is a syntax error
// on MySQL.
func (d *Dialect) WriteRegexMatchExpr(w *strings.Builder, writeTarget, writePattern func() error) error {
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(" REGEXP ")
	return writePattern()
}

// WriteListConcat writes JSON_MERGE_PRESERVE(lhs, rhs). It implements
// dialect.ListConcatWriter. A list is a JSON array on MySQL, and || is
// logical OR there, not concatenation; JSON_MERGE_PRESERVE joins two JSON
// arrays into one, keeping every element of both in order.
func (d *Dialect) WriteListConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	w.WriteString("JSON_MERGE_PRESERVE(")
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeRHS(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteLikeEscape writes the MySQL LIKE escape clause.
func (d *Dialect) WriteLikeEscape(w *strings.Builder) {
	w.WriteString(" ESCAPE '\\\\'")
}

// WriteArrayMembership writes a MySQL array membership test,
// JSON_OVERLAPS(JSON_ARRAY(elem), array).
//
// JSON_ARRAY(elem) makes the element a JSON value of its own type. The
// earlier JSON_CONTAINS(array, CAST(elem AS JSON)) parsed a string element as
// JSON text, so any string that is not itself JSON failed with error 3141
// "Invalid JSON text in argument 1 to function cast_as_json".
func (d *Dialect) WriteArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	w.WriteString("JSON_OVERLAPS(JSON_ARRAY(")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString("), ")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONValueMembership writes the membership of a JSON value, read as text,
// in a list: elem MEMBER OF(list). It is NULL for a NULL elem, a key the
// document lacks, where JSON_OVERLAPS(JSON_ARRAY(elem), list) is false, since
// JSON_ARRAY(NULL) is [null], and its negation would select the document
// (conformance SPEC.md, "A JSON value in a list").
func (d *Dialect) WriteJSONValueMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" MEMBER OF(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Type Casting ---

// WriteCastToNumeric writes a MySQL numeric coercion (+ 0).
func (d *Dialect) WriteCastToNumeric(w *strings.Builder) {
	w.WriteString(" + 0")
}

// WriteTypeName writes a MySQL type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("UNSIGNED")
	case "bytes":
		w.WriteString("BINARY")
	case "double":
		// DECIMAL alone is DECIMAL(10, 0), which rounds: CAST('1.5' AS
		// DECIMAL) is 2. DOUBLE as a cast target needs MySQL 8.0.17 or
		// later (conformance SPEC.md, "double()").
		w.WriteString("DOUBLE")
	case "int":
		w.WriteString("SIGNED")
	case "string":
		w.WriteString("CHAR")
	case "uint":
		w.WriteString("UNSIGNED")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS <int type>) for MySQL.
func (d *Dialect) WriteBoolToInt(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS ")
	d.WriteTypeName(w, "int")
	w.WriteString(")")
	return nil
}

// WriteBoolToString writes a CASE expression for MySQL.
//
// MySQL has no boolean type: TRUE is the integer 1, and CAST(TRUE AS CHAR) is
// '1', where CEL's string(true) is "true". The CASE has a branch for true and
// one for false, so a NULL expression gives NULL and not 'false'. A literal
// cannot be NULL and gets the shorter form with ELSE.
func (d *Dialect) WriteBoolToString(w *strings.Builder, writeExpr, writeNot func() error) error {
	w.WriteString("CASE WHEN ")
	if err := writeExpr(); err != nil {
		return err
	}
	if writeNot == nil {
		w.WriteString(" THEN 'true' ELSE 'false' END")
		return nil
	}
	w.WriteString(" THEN 'true' WHEN ")
	if err := writeNot(); err != nil {
		return err
	}
	w.WriteString(" THEN 'false' END")
	return nil
}

// WriteStringLength writes CHAR_LENGTH(expr) for MySQL.
//
// LENGTH counts bytes on MySQL, and CEL's size() of a string counts characters.
func (d *Dialect) WriteStringLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CHAR_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEpochExtract writes UNIX_TIMESTAMP(expr) for MySQL.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("UNIX_TIMESTAMP(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampFromSeconds writes timestamp(n) of an int n, the instant n
// seconds after the Unix epoch, as TIMESTAMP '1970-01-01 00:00:00' +
// INTERVAL n SECOND: the DATETIME that holds the instant in UTC, as a column
// does, whatever the session's time_zone, and right for a negative n.
// FROM_UNIXTIME(n) writes the instant in the session's time zone and is NULL
// for a negative n (conformance SPEC.md, "Timestamps from numbers"). MySQL
// reads the INTERVAL quantity whole, so n takes no parentheses. It implements
// dialect.TimestampFromSecondsWriter.
func (d *Dialect) WriteTimestampFromSeconds(w *strings.Builder, writeSeconds func() error) error {
	w.WriteString("TIMESTAMP '1970-01-01 00:00:00' + INTERVAL ")
	if err := writeSeconds(); err != nil {
		return err
	}
	w.WriteString(" SECOND")
	return nil
}

// IntegerDivision returns DIV, which truncates toward zero, for CEL's / of two
// ints; MySQL's / gives a DECIMAL. It implements
// dialect.IntegerDivisionDialect.
func (d *Dialect) IntegerDivision() (string, bool) { return "DIV", false }

// WriteTimestampCast writes CAST(x AS DATETIME(6)), timestamp(x) of a string
// that is not a literal. Its form cannot depend on a fraction known only when
// the query runs, so it keeps up to six digits of one, as a literal with a
// fraction does: CAST(x AS DATETIME) is DATETIME(0), and rounds it
// (conformance SPEC.md, "Timestamp literals"). A DATETIME(6) compares by
// value, so a whole second in x still equals a whole second stored.
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	return writeDateTimeCast(w, writeExpr, "DATETIME(6)")
}

// writeDateTimeCast writes CAST(expr AS typeName).
func writeDateTimeCast(w *strings.Builder, writeExpr func() error, typeName string) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS ")
	w.WriteString(typeName)
	w.WriteString(")")
	return nil
}

// WriteTimestampLiteral writes timestamp(s) of a string literal:
// CAST(s AS DATETIME) for a whole second, or a fraction of zeros only, and
// CAST(s AS DATETIME(6)) for a fraction of up to six digits. CAST(s AS
// DATETIME) is DATETIME(0), which rounds the fraction: 07.500 becomes 08
// (conformance SPEC.md, "Timestamp literals"). It implements
// dialect.TimestampLiteralWriter.
func (d *Dialect) WriteTimestampLiteral(w *strings.Builder, literal string, writeLiteral func() error) error {
	if tsfrac.Digits(literal) == 0 {
		return writeDateTimeCast(w, writeLiteral, "DATETIME")
	}
	return writeDateTimeCast(w, writeLiteral, "DATETIME(6)")
}

// --- Arrays ---

// WriteArrayLiteralOpen writes the MySQL JSON array literal opening.
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("JSON_ARRAY(")
}

// WriteArrayLiteralClose writes the MySQL JSON array literal closing.
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString(")")
}

// WriteArrayLength writes JSON_LENGTH(expr) for MySQL.
func (d *Dialect) WriteArrayLength(w *strings.Builder, _ int, writeExpr func() error) error {
	w.WriteString("COALESCE(JSON_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("), 0)")
	return nil
}

// WriteListIndex writes MySQL JSON array index access.
func (d *Dialect) WriteListIndex(w *strings.Builder, writeArray func() error, writeIndex func() error) error {
	w.WriteString("JSON_EXTRACT(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", CONCAT('$[', ")
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(", ']'))")
	return nil
}

// WriteListIndexConst writes MySQL JSON constant array index access.
func (d *Dialect) WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error {
	w.WriteString("JSON_EXTRACT(")
	if err := writeArray(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", '$[%d]')", index)
	return nil
}

// WriteTextListIndexConst writes l->>'$[n]' for a list column and
// JSON_UNQUOTE(JSON_EXTRACT(l, '$[n]')) for any other list: an element of a
// list of strings read as text, without its JSON quotes (conformance SPEC.md,
// "Indexes into lists of strings on MySQL"). It implements
// dialect.TextListIndexWriter.
func (d *Dialect) WriteTextListIndexConst(w *strings.Builder, writeArray func() error, index int64, column bool) error {
	if column {
		if err := writeArray(); err != nil {
			return err
		}
		fmt.Fprintf(w, "->>'$[%d]'", index)
		return nil
	}
	w.WriteString("JSON_UNQUOTE(")
	if err := d.WriteListIndexConst(w, writeArray, index); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTextListIndex writes JSON_UNQUOTE(JSON_EXTRACT(l, CONCAT('$[', i,
// ']'))). It implements dialect.TextListIndexWriter.
func (d *Dialect) WriteTextListIndex(w *strings.Builder, writeArray, writeIndex func() error) error {
	w.WriteString("JSON_UNQUOTE(")
	if err := d.WriteListIndex(w, writeArray, writeIndex); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEmptyTypedArray writes an empty MySQL JSON array.
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, _ string) {
	w.WriteString("JSON_ARRAY()")
}

// --- JSON ---

// WriteJSONFieldAccess writes MySQL JSON field access using JSON_EXTRACT/JSON_UNQUOTE.
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, isFinal bool) error {
	if err := writeBase(); err != nil {
		return err
	}
	escaped := escapeJSONFieldName(fieldName)
	if isFinal {
		// For final access, we need text: use ->> which is JSON_UNQUOTE(JSON_EXTRACT(...))
		w.WriteString("->>'$.")
		w.WriteString(escaped)
		w.WriteString("'")
	} else {
		w.WriteString("->'$.")
		w.WriteString(escaped)
		w.WriteString("'")
	}
	return nil
}

// WriteJSONPathAccess writes a JSON field access below writeBase as one path,
// base->>'$.a.b' (or base->'$.a.b'). It implements
// dialect.JSONPathAccessWriter: MySQL allows -> and ->> only directly after a
// column, so the chain base->'$.a'->>'$.b' is a syntax error (1064).
func (d *Dialect) WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, isFinal bool) error {
	return writeListIndexGuarded(w, writeBase, path, func() error {
		return writeJSONPathAccess(w, writeBase, path, isFinal)
	})
}

// writeJSONPathAccess writes the access of WriteJSONPathAccess, without the
// guard of writeListIndexGuarded.
func writeJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, isFinal bool) error {
	if err := writeBase(); err != nil {
		return err
	}
	if isFinal {
		w.WriteString("->>'$")
	} else {
		w.WriteString("->'$")
	}
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	w.WriteString("'")
	return nil
}

// WriteJSONObjectTest writes JSON_TYPE(base->'$.a') = 'OBJECT', and
// JSON_TYPE(base) = 'OBJECT' for an empty path. It implements
// dialect.JSONObjectTestWriter.
func (d *Dialect) WriteJSONObjectTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if dialect.JSONPathHasIndex(path) {
		// The lists the path indexes are tested here, beside the parent.
		if err := writeListIndexTests(w, writeBase, path); err != nil {
			return err
		}
		w.WriteString(" AND ")
	}
	w.WriteString("JSON_TYPE(")
	if len(path) == 0 {
		if err := writeBase(); err != nil {
			return err
		}
	} else if err := writeJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'OBJECT'")
	return nil
}

// writeListIndexGuarded writes what write writes, the read of path below the
// JSON value writeBase writes. Where path holds a list index step, MySQL
// reads [0] of a value that is not an array as the value itself, where CEL
// fails, so the read is made only where each list indexed is an array:
// CASE WHEN JSON_TYPE(base->'$.rows') = 'ARRAY' THEN <read> END (conformance
// SPEC.md, "JSON key chains", A chain after a list index).
func writeListIndexGuarded(w *strings.Builder, writeBase func() error, path []string, write func() error) error {
	if !dialect.JSONPathHasIndex(path) {
		return write()
	}
	w.WriteString("CASE WHEN ")
	if err := writeListIndexTests(w, writeBase, path); err != nil {
		return err
	}
	w.WriteString(" THEN ")
	if err := write(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// writeJSONValue writes the JSON value at path below base, base->'$.a.b'
// in the guard of each list a list index step of path reads, and base
// itself for an empty path.
func writeJSONValue(w *strings.Builder, writeBase func() error, path []string) error {
	if len(path) == 0 {
		return writeBase()
	}
	return writeListIndexGuarded(w, writeBase, path, func() error {
		return writeJSONPathAccess(w, writeBase, path, false)
	})
}

// WriteJSONDynMembership writes CASE JSON_TYPE(X) WHEN 'ARRAY' THEN
// JSON_OVERLAPS(JSON_ARRAY('q'), X) WHEN 'OBJECT' THEN 'q' MEMBER
// OF(JSON_KEYS(X)) END. JSON_KEYS gives the keys as they are, so a key
// holding a dot or a quote is found, where a path built from it would read
// another step. It implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONDynMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, coalesce, _, nullableKey bool) error {
	writeX := func() error { return writeJSONValue(w, writeBase, path) }
	w.WriteString("CASE JSON_TYPE(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") WHEN 'ARRAY' THEN ")
	if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
		return d.WriteNestedJSONArrayMembership(w, writeKey, writeX)
	}); err != nil {
		return err
	}
	w.WriteString(" WHEN 'OBJECT' THEN ")
	if err := dialect.WriteCoalescedFalse(w, nullableKey, func() error { return writeKeyMemberOf(w, writeX, writeKey) }); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONMapKeyMembership writes CASE WHEN JSON_TYPE(X) = 'OBJECT' THEN
// 'q' MEMBER OF(JSON_KEYS(X)) END. It implements
// dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONMapKeyMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, _, nullableKey bool) error {
	writeX := func() error { return writeJSONValue(w, writeBase, path) }
	w.WriteString("CASE WHEN JSON_TYPE(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") = 'OBJECT' THEN ")
	if err := dialect.WriteCoalescedFalse(w, nullableKey, func() error { return writeKeyMemberOf(w, writeX, writeKey) }); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// writeKeyMemberOf writes key MEMBER OF(JSON_KEYS(X)).
func writeKeyMemberOf(w *strings.Builder, writeX, writeKey func() error) error {
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString(" MEMBER OF(JSON_KEYS(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}

// writeElementGuarded writes what write writes, the read of an element of
// the list at path below base, only where that list, and each list path
// indexes, is an array: CASE WHEN JSON_TYPE(base->'$.labels') = 'ARRAY' THEN
// base->>'$.labels[0]' END. MySQL reads [0] of a value that is not an array
// as the value itself, where CEL fails (conformance SPEC.md, "JSON key
// chains", An index reads only a list).
func writeElementGuarded(w *strings.Builder, writeBase func() error, path []string, write func() error) error {
	w.WriteString("CASE WHEN ")
	if dialect.JSONPathHasIndex(path) {
		if err := writeListIndexTests(w, writeBase, path); err != nil {
			return err
		}
		w.WriteString(" AND ")
	}
	w.WriteString("JSON_TYPE(")
	if len(path) == 0 {
		if err := writeBase(); err != nil {
			return err
		}
	} else if err := writeJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'ARRAY' THEN ")
	if err := write(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// writeListIndexTests writes JSON_TYPE(base->'$.rows') = 'ARRAY' for each
// list index step of path, joined by AND: JSON_TYPE(base) for an index at the
// start of the path.
func writeListIndexTests(w *strings.Builder, writeBase func() error, path []string) error {
	first := true
	for i, segment := range path {
		if _, ok := dialect.JSONPathIndexOf(segment); !ok {
			continue
		}
		if !first {
			w.WriteString(" AND ")
		}
		first = false
		w.WriteString("JSON_TYPE(")
		if i == 0 {
			if err := writeBase(); err != nil {
				return err
			}
		} else if err := writeJSONPathAccess(w, writeBase, path[:i], false); err != nil {
			return err
		}
		w.WriteString(") = 'ARRAY'")
	}
	return nil
}

// WriteJSONUintType writes UNSIGNED: a JSON uint is CAST(x->>'$.k' AS UNSIGNED); / is a DIV b (conformance SPEC.md, "JSON uints"). It implements
// dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(w *strings.Builder) error {
	w.WriteString("UNSIGNED")
	return nil
}

// UintDivision returns the form of CEL's / of two JSON uints. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) { return "DIV", false, nil }

// GuardsBuiltListConcatOperand returns true: map() or filter() of a NULL
// list that is an operand of a concatenation is guarded in place, since its
// subquery gives no rows. It implements dialect.BuiltListConcatOperandGuarder.
func (d *Dialect) GuardsBuiltListConcatOperand() bool { return true }

// WriteJSONListIndex writes base->>'$.a[n]', one path read as text
// (conformance SPEC.md, "JSON lists"). It implements
// dialect.JSONListIndexWriter.
func (d *Dialect) WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error {
	return writeElementGuarded(w, writeBase, path, func() error {
		if err := writeBase(); err != nil {
			return err
		}
		w.WriteString("->>'")
		writeJSONIndexPath(w, path, index)
		w.WriteString("'")
		return nil
	})
}

// writeJSONIndexPath writes the JSON path $.a.b[n].
func writeJSONIndexPath(w *strings.Builder, path []string, index int64) {
	w.WriteString("$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	fmt.Fprintf(w, "[%d]", index)
}

// WriteJSONExistence writes a MySQL JSON key existence check.
func (d *Dialect) WriteJSONExistence(w *strings.Builder, _ bool, fieldName string, writeBase func() error) error {
	w.WriteString("JSON_CONTAINS_PATH(")
	if err := writeBase(); err != nil {
		return err
	}
	escaped := escapeJSONFieldName(fieldName)
	w.WriteString(", 'one', '$.")
	w.WriteString(escaped)
	w.WriteString("')")
	return nil
}

// WriteJSONArrayElements writes MySQL JSON array expansion using JSON_TABLE.
// Elements read as text are a TEXT column; elements read as JSON, such as
// objects, are a JSON column, since a TEXT column is NULL for an object.
func (d *Dialect) WriteJSONArrayElements(w *strings.Builder, _ bool, asText bool, writeExpr func() error) error {
	w.WriteString("JSON_TABLE(")
	if err := writeExpr(); err != nil {
		return err
	}
	if asText {
		w.WriteString(", '$[*]' COLUMNS(value TEXT PATH '$'))")
	} else {
		w.WriteString(", '$[*]' COLUMNS(value JSON PATH '$'))")
	}
	return nil
}

// WriteJSONArrayLength writes JSON_LENGTH(expr) for MySQL. The length of an
// empty JSON array is 0, so it takes no COALESCE, which would make a missing
// list 0 (conformance SPEC.md, "Missing keys and JSON null").
func (d *Dialect) WriteJSONArrayLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("JSON_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONExtractPath writes MySQL JSON path extraction using JSON_CONTAINS_PATH.
func (d *Dialect) WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error {
	return writeListIndexGuarded(w, writeRoot, pathSegments, func() error {
		return d.WriteJSONExtractPathInObjectGuard(w, false, pathSegments, writeRoot)
	})
}

// WriteJSONExtractPathInObjectGuard writes JSON_CONTAINS_PATH(root, 'one',
// '$.a.b') without the guard of the lists a list index step reads, which
// the object test around it (WriteJSONObjectTest) makes. It implements
// dialect.JSONObjectGuardedExistenceWriter.
func (d *Dialect) WriteJSONExtractPathInObjectGuard(w *strings.Builder, _ bool, pathSegments []string, writeRoot func() error) error {
	w.WriteString("JSON_CONTAINS_PATH(")
	if err := writeRoot(); err != nil {
		return err
	}
	w.WriteString(", 'one', '$")
	dialect.WriteJSONPathString(w, pathSegments, escapeJSONFieldName)
	w.WriteString("')")
	return nil
}

// WriteJSONArrayMembership writes MySQL JSON array membership using
// JSON_OVERLAPS(JSON_ARRAY(elem), arr).
func (d *Dialect) WriteJSONArrayMembership(w *strings.Builder, _ string, writeElem func() error, writeArray func() error) error {
	w.WriteString("JSON_OVERLAPS(JSON_ARRAY(")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString("), ")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNestedJSONArrayMembership writes MySQL nested JSON array membership using
// JSON_OVERLAPS(JSON_ARRAY(elem), arr).
func (d *Dialect) WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	w.WriteString("JSON_OVERLAPS(JSON_ARRAY(")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString("), ")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Timestamps ---

// WriteDuration writes a MySQL INTERVAL literal. MySQL has no MILLISECOND
// unit (INTERVAL 100 MILLISECOND is a syntax error on 8.0 and 8.4), so a
// duration in milliseconds is written in microseconds (conformance SPEC.md,
// "Durations").
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	if unit == "MILLISECOND" {
		value *= 1000
		unit = "MICROSECOND"
	}
	fmt.Fprintf(w, "INTERVAL %d %s", value, unit)
}

// WriteInterval writes a MySQL INTERVAL expression.
func (d *Dialect) WriteInterval(w *strings.Builder, writeValue func() error, unit string) error {
	w.WriteString("INTERVAL ")
	if err := writeValue(); err != nil {
		return err
	}
	w.WriteString(" ")
	w.WriteString(unit)
	return nil
}

// WriteExtract writes a MySQL date-part extraction.
//
// MySQL has no AT TIME ZONE. With a time zone, the timestamp is converted with
// CONVERT_TZ(expr, '+00:00', tz) first: a DATETIME carries no zone and is taken
// to hold UTC, which is what cel2sql's own timestamp literals produce.
// CONVERT_TZ with a zone name needs the server's time zone tables and returns
// NULL without them.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	writeLocal := writeExpr
	if writeTZ != nil {
		writeLocal = func() error {
			w.WriteString("CONVERT_TZ(")
			if err := writeExpr(); err != nil {
				return err
			}
			w.WriteString(", '+00:00', ")
			if err := writeTZ(); err != nil {
				return err
			}
			w.WriteString(")")
			return nil
		}
	}

	switch part {
	case "DOW":
		// MySQL DAYOFWEEK: 1=Sunday, 2=Monday, ..., 7=Saturday
		// CEL getDayOfWeek: 0=Sunday, 1=Monday, ..., 6=Saturday
		w.WriteString("DAYOFWEEK(")
		if err := writeLocal(); err != nil {
			return err
		}
		w.WriteString(") - 1")
		return nil
	case "DOY":
		// EXTRACT has no day-of-year unit on MySQL.
		w.WriteString("DAYOFYEAR(")
		if err := writeLocal(); err != nil {
			return err
		}
		w.WriteString(")")
		return nil
	case "MILLISECONDS":
		// EXTRACT has no millisecond unit on MySQL. MICROSECOND is the
		// fraction of the second, and DIV drops what is below a millisecond.
		w.WriteString("EXTRACT(MICROSECOND FROM ")
		if err := writeLocal(); err != nil {
			return err
		}
		w.WriteString(") DIV 1000")
		return nil
	}

	w.WriteString("EXTRACT(")
	w.WriteString(part)
	w.WriteString(" FROM ")
	if err := writeLocal(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampArithmetic writes MySQL timestamp arithmetic.
func (d *Dialect) WriteTimestampArithmetic(w *strings.Builder, op string, writeTS, writeDur func() error) error {
	if err := writeTS(); err != nil {
		return err
	}
	w.WriteString(" ")
	w.WriteString(op)
	w.WriteString(" ")
	return writeDur()
}

// --- String Functions ---

// WriteContains writes LOCATE(needle, haystack) > 0 for MySQL.
func (d *Dialect) WriteContains(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("LOCATE(")
	if err := writeNeedle(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeHaystack(); err != nil {
		return err
	}
	w.WriteString(") > 0")
	return nil
}

// WriteSplit reports an unsupported-dialect-feature error. MySQL has no
// function that splits a string into an array. JSON_ARRAY(str) ignores the
// delimiter and is always one element, and building JSON text by replacing
// the delimiter breaks when the delimiter occurs inside an escape that
// JSON_QUOTE writes (n in the \n of a newline).
func (d *Dialect) WriteSplit(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: string split", dialect.ErrUnsupportedFeature)
}

// WriteSplitWithLimit reports an unsupported-dialect-feature error, as
// WriteSplit does.
func (d *Dialect) WriteSplitWithLimit(_ *strings.Builder, _, _ func() error, _ int64) error {
	return fmt.Errorf("%w: string split with limit", dialect.ErrUnsupportedFeature)
}

// WriteJoin reports an unsupported-dialect-feature error: MySQL has no
// function that joins the elements of a JSON array. JSON_UNQUOTE(list) is the
// JSON text of the list whatever the delimiter, and GROUP_CONCAT over
// JSON_TABLE truncates its result at group_concat_max_len and is NULL for an
// empty list, whose join is the empty string (conformance SPEC.md, "Joining a
// list").
func (d *Dialect) WriteJoin(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: array join", dialect.ErrUnsupportedFeature)
}

// --- Comprehensions ---

// WriteUnnest writes MySQL JSON_TABLE for array unnesting.
func (d *Dialect) WriteUnnest(w *strings.Builder, writeSource func() error) error {
	w.WriteString("JSON_TABLE(")
	if err := writeSource(); err != nil {
		return err
	}
	w.WriteString(", '$[*]' COLUMNS(value TEXT PATH '$'))")
	return nil
}

// WriteArraySubqueryOpen writes (SELECT JSON_ARRAYAGG( for MySQL array subqueries.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("(SELECT JSON_ARRAYAGG(")
}

// WriteArraySubqueryExprClose closes the JSON_ARRAYAGG aggregate function for MySQL.
func (d *Dialect) WriteArraySubqueryExprClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Struct ---

// WriteStructOpen writes the MySQL struct literal opening.
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("ROW(")
}

// WriteStructClose writes the MySQL struct literal closing.
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns the MySQL maximum identifier length (64).
func (d *Dialect) MaxIdentifierLength() int {
	return maxMySQLIdentifierLength
}

// maxMySQLAliasLength is MySQL's documented limit on the length of an
// alias, 256 characters.
const maxMySQLAliasLength = 256

// MaxGeneratedNameLength returns 256, MySQL's limit on an alias, which a
// generated loop variable name is; MaxIdentifierLength keeps 64, the limit
// on a column name (dialect.GeneratedNameLengthLimiter).
func (d *Dialect) MaxGeneratedNameLength() int {
	return maxMySQLAliasLength
}

// ValidateLoopVariableName validates the name of a CEL loop variable as
// ValidateFieldName does, but against 256 characters, MySQL's limit on an
// alias (dialect.LoopVariableNameValidator).
func (d *Dialect) ValidateLoopVariableName(name string) error {
	return validateLoopVariableName(name)
}

// ValidateFieldName validates a field name against MySQL naming rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ReservedKeywords returns the set of reserved SQL keywords for MySQL.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex converts an RE2 regex pattern to MySQL-compatible format.
func (d *Dialect) ConvertRegex(re2Pattern string) (string, bool, error) {
	return convertRE2ToMySQL(re2Pattern)
}

// SupportsRegex returns true as MySQL 8.0+ supports ICU regex.
func (d *Dialect) SupportsRegex() bool { return true }

// --- Capabilities ---

// SupportsNativeArrays returns false as MySQL uses JSON arrays.
func (d *Dialect) SupportsNativeArrays() bool { return false }

// SupportsJSONB returns false as MySQL has a single JSON type.
func (d *Dialect) SupportsJSONB() bool { return false }

// SupportsIndexAnalysis returns true as MySQL index analysis is supported.
func (d *Dialect) SupportsIndexAnalysis() bool { return true }

// SupportsSubqueryExpressions returns true: subqueries may be used as values.
func (d *Dialect) SupportsSubqueryExpressions() bool { return true }

// WriteBooleanFieldPredicate writes the boolean column unchanged: it is a
// valid predicate on its own.
func (d *Dialect) WriteBooleanFieldPredicate(_ *strings.Builder, writeField func() error) error {
	return writeField()
}

// --- Internal helpers ---

// escapeJSONFieldName escapes special characters in JSON field names for MySQL.
func escapeJSONFieldName(fieldName string) string {
	return escapeStringLiteral(fieldName)
}

// WriteIterVarRef writes a reference to a comprehension's iteration variable.
//
// The alias is the value itself here: UNNEST binds one element per row to the
// alias, so nothing has to be selected out of it.
func (d *Dialect) WriteIterVarRef(w *strings.Builder, alias string) error {
	// JSON_TABLE is given a COLUMNS(value ...) clause by WriteUnnest and by
	// WriteJSONArrayElements alike, so the alias names a row with one column
	// and a reference to the element is that column.
	w.WriteString(alias)
	w.WriteString(".value")
	return nil
}

// WriteComprehensionExists writes (SELECT COUNT(*) FROM <body>) > 0.
//
// Not EXISTS: the MySQL 8.x optimizer transforms a correlated EXISTS into a
// semijoin and loses the correlation to a JSON_TABLE source, so the subquery
// silently matches nothing (works again from 9.x, and on 8.x only with
// optimizer_switch='semijoin=off'). A COUNT comparison is never transformed.
func (d *Dialect) WriteComprehensionExists(w *strings.Builder, writeBody func() error) error {
	w.WriteString("(SELECT COUNT(*) FROM ")
	if err := writeBody(); err != nil {
		return err
	}
	w.WriteString(") > 0")
	return nil
}

// WriteComprehensionNotExists writes (SELECT COUNT(*) FROM <body>) = 0, for
// the same reason WriteComprehensionExists avoids EXISTS.
func (d *Dialect) WriteComprehensionNotExists(w *strings.Builder, writeBody func() error) error {
	w.WriteString("(SELECT COUNT(*) FROM ")
	if err := writeBody(); err != nil {
		return err
	}
	w.WriteString(") = 0")
	return nil
}

// WriteLikePatternConcat writes CONCAT(lhs, rhs). It implements
// dialect.LikePatternConcatWriter: || is logical OR on MySQL, and
// pattern || '%' ESCAPE ... is a syntax error there.
func (d *Dialect) WriteLikePatternConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	return d.WriteStringConcat(w, writeLHS, writeRHS)
}

// WriteListSubquerySource writes (SELECT elem AS value FROM <from>), a
// derived table with the column value that WriteIterVarRef reads. It
// implements dialect.ListSubquerySourceWriter. A subquery in the argument of
// JSON_TABLE does not see the columns of the row on MySQL 8.0 and 8.4; a
// derived table does.
func (d *Dialect) WriteListSubquerySource(w *strings.Builder, writeElement, writeFrom func() error) error {
	w.WriteString("(SELECT ")
	if err := writeElement(); err != nil {
		return err
	}
	w.WriteString(" AS value FROM ")
	if err := writeFrom(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONIndexNullTest writes JSON_TYPE(base->'$.a[n]') = 'NULL'. It
// implements dialect.JSONIndexNullTestWriter.
func (d *Dialect) WriteJSONIndexNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string, index int64) error {
	w.WriteString("JSON_TYPE(")
	if err := writeElementGuarded(w, writeBase, path, func() error {
		if err := writeBase(); err != nil {
			return err
		}
		w.WriteString("->'")
		writeJSONIndexPath(w, path, index)
		w.WriteString("'")
		return nil
	}); err != nil {
		return err
	}
	w.WriteString(") = 'NULL'")
	return nil
}

// WriteJSONNullTestOf writes JSON_TYPE(<json>) = 'NULL'. It implements
// dialect.JSONNullTestOfWriter.
func (d *Dialect) WriteJSONNullTestOf(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("JSON_TYPE(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(") = 'NULL'")
	return nil
}

// JSONNullTestIsNullForMissing reports true: the JSON type of a missing key
// is NULL, so the JSON-null test is NULL there. It implements
// dialect.JSONNullTestNullForMissing.
func (d *Dialect) JSONNullTestIsNullForMissing() bool { return true }

// JSONNullTestIsNullForMissingOf reports true for a dialect of this type only:
// a type that embeds it may override the JSON-null test. It implements
// dialect.JSONNullTestNullForMissingOf.
func (d *Dialect) JSONNullTestIsNullForMissingOf(of dialect.Dialect) bool {
	_, ok := of.(*Dialect)
	return ok
}

// WriteJSONNullTest writes JSON_TYPE(base->'$.a.b') = 'NULL'. It implements
// dialect.JSONNullTestWriter. ->> gives the text null for a JSON null, which
// compares as CEL does except with the string "null"; the JSON type tells a
// JSON null from every string, and is NULL for a missing key (conformance
// SPEC.md, "Missing keys and JSON null").
func (d *Dialect) WriteJSONNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("JSON_TYPE(")
	if err := d.WriteJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'NULL'")
	return nil
}

// JSONListMembershipPropagatesNull reports true. It implements
// dialect.JSONListMembershipNullPropagator: JSON_OVERLAPS(JSON_ARRAY(x), list)
// is NULL for a NULL list, and v MEMBER OF(list) for a NULL v or list.
func (d *Dialect) JSONListMembershipPropagatesNull() bool { return true }

// CompareAnyOfSubquery reports true. It implements
// dialect.AnyOfComparisonWriter: MySQL 8.0 and 8.4 turn
// NOT (FALSE NOT IN (SELECT ... FROM JSON_TABLE(col, ...) AS i)) into a
// semijoin that selects nothing, where ((FALSE NOT IN (...)) = TRUE) does
// not.
func (d *Dialect) CompareAnyOfSubquery() bool { return true }

// WriteNullSafeComparison writes x <=> v, or with negate NOT (x <=> v): <=>
// is the null-safe equality, true where both sides are NULL and false where
// one is. It implements dialect.NullSafeComparisonWriter.
func (d *Dialect) WriteNullSafeComparison(w *strings.Builder, negate bool, writeLHS, writeRHS func() error) error {
	if negate {
		w.WriteString("NOT (")
	}
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(" <=> ")
	if err := writeRHS(); err != nil {
		return err
	}
	if negate {
		w.WriteString(")")
	}
	return nil
}

// ArrayMembershipIsNullSafe returns true: JSON_OVERLAPS(JSON_ARRAY(x), list)
// is false for a NULL x, as CEL's null in [...] is. It implements
// dialect.NullSafeArrayMembershipDialect.
func (d *Dialect) ArrayMembershipIsNullSafe() bool { return true }

// WriteListLength writes JSON_LENGTH(expr), the length of a list column, which is
// NULL for a NULL list. It implements dialect.ListLengthWriter.
func (d *Dialect) WriteListLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("JSON_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// ListMembershipPropagatesNull returns true: membership in a NULL list column
// is NULL. It implements dialect.ListMembershipNullPropagator.
func (d *Dialect) ListMembershipPropagatesNull() bool { return true }

// DurationsAreValues returns false: a comparison of two durations and the
// difference of two timestamps are not converted. MySQL has no interval value: INTERVAL 10 SECOND > INTERVAL 9 SECOND is
// a syntax error, and updated_at - created_at is a number made of the digits
// of each value. (conformance SPEC.md,
// "Durations outside timestamp arithmetic"). It implements
// dialect.DurationValuesDialect.
func (d *Dialect) DurationsAreValues() bool { return false }

// WriteTimestampIntervalValue fails: MySQL has no interval value, and
// CASE ... THEN INTERVAL 1 HOUR ... END is a syntax error (8.0 and 8.4;
// conformance SPEC.md, "Durations"). It implements
// dialect.TimestampIntervalValueWriter.
func (d *Dialect) WriteTimestampIntervalValue(_ *strings.Builder, _ string, _, _ func() error) error {
	return fmt.Errorf("%w: a timestamp moved by a conditional duration on the mysql dialect", dialect.ErrUnsupportedFeature)
}

// WriteNonNullAggregateList writes COALESCE(x, JSON_ARRAY()): JSON_ARRAYAGG
// over no rows is NULL, which JSON_MERGE_PRESERVE would make the whole
// concatenation. It implements dialect.EmptyAggregateListDialect.
func (d *Dialect) WriteNonNullAggregateList(w *strings.Builder, writeList func() error) error {
	w.WriteString("COALESCE(")
	if err := writeList(); err != nil {
		return err
	}
	w.WriteString(", JSON_ARRAY())")
	return nil
}
