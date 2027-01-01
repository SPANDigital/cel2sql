// Package bigquery implements the BigQuery SQL dialect for cel2sql.
package bigquery

import (
	"fmt"
	"math"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// Dialect implements dialect.Dialect for BigQuery.
type Dialect struct{}

// New creates a new BigQuery dialect.
func New() *Dialect {
	return &Dialect{}
}

func init() {
	dialect.Register(dialect.BigQuery, func() dialect.Dialect { return New() })
}

// Ensure Dialect implements dialect.Dialect at compile time.
var _ dialect.Dialect = (*Dialect)(nil)
var _ dialect.TimestampFromSecondsWriter = (*Dialect)(nil)

// BigQuery writes its own regex match against a pattern expression.
var _ dialect.RegexMatchExprWriter = (*Dialect)(nil)

// Optional interfaces the converter checks for.
var (
	_ dialect.NumericCastWriter            = (*Dialect)(nil)
	_ dialect.StringPositionWriter         = (*Dialect)(nil)
	_ dialect.JSONNullTestWriter           = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissing   = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissingOf = (*Dialect)(nil)
)

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.BigQuery }

// --- Literals ---

// WriteStringLiteral writes a BigQuery string literal, escaping quotes, backslashes and newlines.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	w.WriteString("'")
	w.WriteString(escapeStringLiteral(value))
	w.WriteString("'")
}

// escapeStringLiteral escapes a value for use inside a single-quoted BigQuery
// string literal.
//
// BigQuery treats a backslash inside a quoted string as an escape character, and rejects a quoted
// string that contains a raw newline.
// A value ending in a backslash would otherwise swallow the quote that follows
// it and let the rest of the value run on as SQL, so backslashes are doubled
// before the quote itself is escaped.
func escapeStringLiteral(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)
	escaped = strings.ReplaceAll(escaped, "\n", `\n`)
	escaped = strings.ReplaceAll(escaped, "\r", `\r`)
	return escaped
}

// WriteBytesLiteral writes a BigQuery octal-encoded byte literal (b"...").
func (d *Dialect) WriteBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("b\"")
	for _, b := range value {
		fmt.Fprintf(w, "\\%03o", b)
	}
	w.WriteString("\"")
	return nil
}

// WriteParamPlaceholder writes a BigQuery named parameter (@p1, @p2, ...).
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, paramIndex int) {
	fmt.Fprintf(w, "@p%d", paramIndex)
}

// --- Operators ---

// WriteStringConcat writes BigQuery string concatenation using ||.
func (d *Dialect) WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(" || ")
	return writeRHS()
}

// WriteRegexMatch writes a BigQuery regex match using REGEXP_CONTAINS.
// REGEXP_CONTAINS uses RE2, which reads an inline (?i) itself. ConvertRegex
// keeps the flag in the pattern; a caller that passes caseInsensitive gets it
// put back in front of the pattern, since REGEXP_CONTAINS has no separate
// option for it.
func (d *Dialect) WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, caseInsensitive bool) error {
	w.WriteString("REGEXP_CONTAINS(")
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(", ")
	if caseInsensitive && !strings.HasPrefix(pattern, "(?i)") {
		pattern = "(?i)" + pattern
	}
	d.WriteStringLiteral(w, pattern)
	w.WriteString(")")
	return nil
}

// WriteRegexMatchExpr writes REGEXP_CONTAINS(target, pattern) for a pattern
// that is not a literal. It implements dialect.RegexMatchExprWriter; ~ is not
// a regex operator in GoogleSQL.
func (d *Dialect) WriteRegexMatchExpr(w *strings.Builder, writeTarget, writePattern func() error) error {
	w.WriteString("REGEXP_CONTAINS(")
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writePattern(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteLikeEscape is a no-op for BigQuery.
// BigQuery uses backslash as the default escape character in LIKE patterns
// and does not support the ESCAPE keyword.
func (d *Dialect) WriteLikeEscape(_ *strings.Builder) {
}

// WriteArrayMembership writes a BigQuery array membership test using IN UNNEST().
func (d *Dialect) WriteArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN UNNEST(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Type Casting ---

// WriteCastToNumeric writes a BigQuery numeric cast (CAST(... AS FLOAT64)).
func (d *Dialect) WriteCastToNumeric(w *strings.Builder) {
	// BigQuery has no ::type cast syntax. The converter does not call this for
	// BigQuery: it uses WriteNumericCast (dialect.NumericCastWriter), which
	// writes CAST(expr AS FLOAT64).
	w.WriteString("::FLOAT64")
}

// WriteTypeName writes a BigQuery type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("BOOL")
	case "bytes":
		w.WriteString("BYTES")
	case "double":
		w.WriteString("FLOAT64")
	case "int":
		w.WriteString("INT64")
	case "string":
		w.WriteString("STRING")
	case "uint":
		w.WriteString("INT64")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS <int type>) for BigQuery.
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

// WriteBoolToString writes CAST(expr AS <string type>) for BigQuery, which gives 'true' or 'false'.
func (d *Dialect) WriteBoolToString(w *strings.Builder, writeExpr, _ func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS ")
	d.WriteTypeName(w, "string")
	w.WriteString(")")
	return nil
}

// WriteStringLength writes LENGTH(expr) for BigQuery, which counts characters for a string value.
func (d *Dialect) WriteStringLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEpochExtract writes UNIX_SECONDS(expr) for BigQuery.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("UNIX_SECONDS(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampFromSeconds writes timestamp(n) of an int n, the instant n
// seconds after the Unix epoch, as TIMESTAMP_SECONDS(n) (conformance SPEC.md, "Timestamps
// from numbers"). It implements dialect.TimestampFromSecondsWriter.
func (d *Dialect) WriteTimestampFromSeconds(w *strings.Builder, writeSeconds func() error) error {
	w.WriteString("TIMESTAMP_SECONDS(")
	if err := writeSeconds(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampCast writes a BigQuery CAST to TIMESTAMP.
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS TIMESTAMP)")
	return nil
}

// --- Arrays ---

// WriteArrayLiteralOpen writes the BigQuery array literal opening ([).
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("[")
}

// WriteArrayLiteralClose writes the BigQuery array literal closing (]).
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString("]")
}

// WriteArrayLength writes ARRAY_LENGTH(expr) for BigQuery.
func (d *Dialect) WriteArrayLength(w *strings.Builder, _ int, writeExpr func() error) error {
	w.WriteString("ARRAY_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteListIndex writes BigQuery 0-indexed array access using SAFE_OFFSET (NULL past the end, where CEL fails on that row only).
func (d *Dialect) WriteListIndex(w *strings.Builder, writeArray func() error, writeIndex func() error) error {
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString("[SAFE_OFFSET(")
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(")]")
	return nil
}

// WriteListIndexConst writes BigQuery constant array index access using SAFE_OFFSET (NULL past the end, where CEL fails on that row only).
func (d *Dialect) WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error {
	if err := writeArray(); err != nil {
		return err
	}
	fmt.Fprintf(w, "[SAFE_OFFSET(%d)]", index)
	return nil
}

// WriteEmptyTypedArray writes an empty BigQuery typed array.
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, typeName string) {
	w.WriteString("ARRAY<")
	w.WriteString(bigqueryTypeName(typeName))
	w.WriteString(">[]")
}

// --- JSON ---

// WriteJSONFieldAccess writes BigQuery JSON field access using JSON_VALUE.
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, isFinal bool) error {
	escaped := escapeJSONFieldName(fieldName)
	if isFinal {
		w.WriteString("JSON_VALUE(")
	} else {
		w.WriteString("JSON_QUERY(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$.")
	w.WriteString(escaped)
	w.WriteString("')")
	return nil
}

// WriteJSONPathAccess writes the access of path below writeBase. It
// implements dialect.JSONPathAccessWriter. A path of keys is written a key at
// a time, as WriteJSONFieldAccess writes it: JSON_VALUE(JSON_QUERY(base,
// '$.a'), '$.b'). A path with a list index step in it is one path, as an
// index is (JSON_VALUE(doc, '$.labels[0]')): JSON_VALUE(base,
// '$.rows[0].a.b'), JSON_QUERY where the value is read as JSON (conformance
// SPEC.md, "JSON key chains", A chain after a list index).
func (d *Dialect) WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, isFinal bool) error {
	if !dialect.JSONPathHasIndex(path) {
		access := writeBase
		for i, field := range path {
			prev, field, final := access, field, isFinal && i == len(path)-1
			access = func() error { return d.WriteJSONFieldAccess(w, prev, field, final) }
		}
		return access()
	}
	if isFinal {
		w.WriteString("JSON_VALUE(")
	} else {
		w.WriteString("JSON_QUERY(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	w.WriteString("')")
	return nil
}

// WriteJSONDynMembership writes CASE JSON_TYPE(X) WHEN 'array' THEN 'q' IN
// UNNEST(JSON_VALUE_ARRAY(X)) WHEN 'object' THEN X['q'] IS NOT NULL END. The
// JSON subscript operator takes the key as a STRING value, and is SQL NULL
// where the key is missing or X is not an object, and the JSON null for a
// key holding null, which is present. JSON_KEYS is not used: it quotes a key
// holding "special characters". It implements
// dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONDynMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, coalesce, _, _ bool) error {
	writeX := func() error { return d.WriteJSONPathAccess(w, writeBase, path, false) }
	w.WriteString("CASE JSON_TYPE(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") WHEN 'array' THEN ")
	if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
		return d.WriteNestedJSONArrayMembership(w, writeKey, writeX)
	}); err != nil {
		return err
	}
	w.WriteString(" WHEN 'object' THEN ")
	if err := writeJSONSubscriptTest(w, writeX, writeKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONMapKeyMembership writes CASE WHEN JSON_TYPE(X) = 'object' THEN
// X['q'] IS NOT NULL END. It implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONMapKeyMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, _, _ bool) error {
	writeX := func() error { return d.WriteJSONPathAccess(w, writeBase, path, false) }
	w.WriteString("CASE WHEN JSON_TYPE(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") = 'object' THEN ")
	if err := writeJSONSubscriptTest(w, writeX, writeKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// writeJSONSubscriptTest writes X[key] IS NOT NULL.
func writeJSONSubscriptTest(w *strings.Builder, writeX, writeKey func() error) error {
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString("[")
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString("] IS NOT NULL")
	return nil
}

// WriteJSONObjectTest writes JSON_TYPE(JSON_QUERY(base, '$.a')) = 'object',
// the value read as JSON as WriteJSONPathAccess reads it, and
// JSON_TYPE(base) = 'object' for an empty path. It implements
// dialect.JSONObjectTestWriter.
func (d *Dialect) WriteJSONObjectTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("JSON_TYPE(")
	if err := d.WriteJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'object'")
	return nil
}

// WriteJSONListAsTypedList writes ARRAY(SELECT CAST(e AS INT64) FROM
// UNNEST(JSON_VALUE_ARRAY(x)) AS e), a JSON list of numbers as an array of
// its declared type (conformance SPEC.md, "JSON lists"). It implements
// dialect.TypedJSONListWriter.
func (d *Dialect) WriteJSONListAsTypedList(w *strings.Builder, isJSONB bool, elemType string, writeJSON func() error) error {
	w.WriteString("ARRAY(SELECT CAST(e AS ")
	d.WriteTypeName(w, elemType)
	w.WriteString(") FROM UNNEST(")
	if err := d.WriteJSONListAsNativeList(w, isJSONB, writeJSON); err != nil {
		return err
	}
	w.WriteString(") AS e)")
	return nil
}

// WriteJSONListAsNativeList writes JSON_VALUE_ARRAY(x), a list held in JSON made a native
// list of text before it is concatenated. It implements
// dialect.JSONListAsNativeListWriter.
func (d *Dialect) WriteJSONListAsNativeList(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("JSON_VALUE_ARRAY(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONListIndex writes JSON_VALUE(base, '$.a[n]'): the index is a step of the
// path, read as text (conformance SPEC.md, "JSON lists"). It implements
// dialect.JSONListIndexWriter.
func (d *Dialect) WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error {
	w.WriteString("JSON_VALUE(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	fmt.Fprintf(w, "[%d]')", index)
	return nil
}

// WriteJSONExistence writes a BigQuery JSON key existence check,
// JSON_QUERY(x, '$.k') IS NOT NULL. On a JSON value JSON_QUERY gives the JSON
// value null for a key whose value is null, which is not SQL NULL, and SQL
// NULL for a missing key; JSON_VALUE gives SQL NULL for both, and has() is
// true of a key whose value is null (conformance SPEC.md, "has() on BigQuery
// and Spark"). The form assumes a JSON column.
func (d *Dialect) WriteJSONExistence(w *strings.Builder, _ bool, fieldName string, writeBase func() error) error {
	escaped := escapeJSONFieldName(fieldName)
	w.WriteString("JSON_QUERY(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$.")
	w.WriteString(escaped)
	w.WriteString("') IS NOT NULL")
	return nil
}

// WriteJSONArrayElements writes BigQuery JSON array expansion.
//
// Elements read as text use JSON_VALUE_ARRAY, which gives each string without
// its quotes; JSON_QUERY_ARRAY gives each element as JSON, and a string keeps
// its quotes, so t LIKE 'elec%' would never match.
func (d *Dialect) WriteJSONArrayElements(w *strings.Builder, _ bool, asText bool, writeExpr func() error) error {
	if asText {
		w.WriteString("UNNEST(JSON_VALUE_ARRAY(")
	} else {
		w.WriteString("UNNEST(JSON_QUERY_ARRAY(")
	}
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}

// WriteJSONArrayLength writes ARRAY_LENGTH(JSON_QUERY_ARRAY(expr)) for BigQuery.
func (d *Dialect) WriteJSONArrayLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("ARRAY_LENGTH(JSON_QUERY_ARRAY(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}

// WriteJSONExtractPath writes BigQuery JSON path existence,
// JSON_QUERY(x, '$.a.b') IS NOT NULL, as WriteJSONExistence does for one key.
func (d *Dialect) WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error {
	w.WriteString("JSON_QUERY(")
	if err := writeRoot(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, pathSegments, escapeJSONFieldName)
	w.WriteString("') IS NOT NULL")
	return nil
}

// WriteJSONArrayMembership writes BigQuery JSON array membership using
// elem IN UNNEST(JSON_VALUE_ARRAY(arr)).
func (d *Dialect) WriteJSONArrayMembership(w *strings.Builder, _ string, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN UNNEST(JSON_VALUE_ARRAY(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}

// WriteNestedJSONArrayMembership writes BigQuery nested JSON array membership using
// elem IN UNNEST(JSON_VALUE_ARRAY(arr)).
func (d *Dialect) WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN UNNEST(JSON_VALUE_ARRAY(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}

// --- Timestamps ---

// WriteDuration writes a BigQuery INTERVAL literal.
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	fmt.Fprintf(w, "INTERVAL %d %s", value, unit)
}

// WriteInterval writes a BigQuery INTERVAL expression.
func (d *Dialect) WriteInterval(w *strings.Builder, writeValue func() error, unit string) error {
	w.WriteString("INTERVAL ")
	if err := writeValue(); err != nil {
		return err
	}
	w.WriteString(" ")
	w.WriteString(unit)
	return nil
}

// WriteExtract writes a BigQuery EXTRACT expression.
// BigQuery uses DAYOFWEEK (1=Sunday) instead of DOW (0=Sunday), and names the
// day of the year DAYOFYEAR and the milliseconds MILLISECOND.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	isDOW := part == "DOW"
	bqPart := part
	switch part {
	case "DOW":
		bqPart = "DAYOFWEEK"
		w.WriteString("(")
	case "DOY":
		bqPart = "DAYOFYEAR"
	case "MILLISECONDS":
		// MILLISECOND is the milliseconds within the second, as CEL's is.
		bqPart = "MILLISECOND"
	}
	w.WriteString("EXTRACT(")
	w.WriteString(bqPart)
	w.WriteString(" FROM ")
	if err := writeExpr(); err != nil {
		return err
	}
	if writeTZ != nil {
		w.WriteString(" AT TIME ZONE ")
		if err := writeTZ(); err != nil {
			return err
		}
	}
	w.WriteString(")")
	if isDOW {
		// BigQuery DAYOFWEEK: 1=Sunday, 2=Monday, ..., 7=Saturday
		// CEL getDayOfWeek: 0=Sunday, 1=Monday, ..., 6=Saturday
		w.WriteString(" - 1)")
	}
	return nil
}

// SupportsNestedLists returns false: BigQuery has no array of arrays
// (GoogleSQL data types). It implements dialect.NestedListsDialect.
func (d *Dialect) SupportsNestedLists() bool { return false }

// WriteUintLiteral writes v as its digits, or as NUMERIC '...' above
// 2^63 - 1, where BigQuery's INT64 literal stops (conformance SPEC.md, "JSON
// uints"). It implements dialect.UintLiteralWriter.
func (d *Dialect) WriteUintLiteral(w *strings.Builder, v uint64) {
	if v > math.MaxInt64 {
		fmt.Fprintf(w, "NUMERIC '%d'", v)
		return
	}
	fmt.Fprintf(w, "%d", v)
}

// WriteDurationAccessor writes DIV(UNIX_MICROS(TIMESTAMP_MICROS(0) + d), n):
// the epoch moved by d is d's length in microseconds, divided by the unit
// with truncation toward zero (conformance SPEC.md, "Duration accessors",
// written from BigQuery's documentation). It implements
// dialect.DurationAccessorWriter.
func (d *Dialect) WriteDurationAccessor(w *strings.Builder, unit string, writeDuration func(operand bool) error) error {
	w.WriteString("DIV(UNIX_MICROS(TIMESTAMP_MICROS(0) + ")
	if err := writeDuration(true); err != nil {
		return err
	}
	fmt.Fprintf(w, "), %d)", dialect.DurationAccessorMicros(unit))
	return nil
}

// WriteJSONUintType writes NUMERIC: a JSON uint is CAST(JSON_VALUE(x, '$.k') AS NUMERIC); / is DIV(a, b), which takes NUMERIC (conformance SPEC.md, "JSON uints"). It implements
// dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(w *strings.Builder) error {
	w.WriteString("NUMERIC")
	return nil
}

// UintDivision returns the form of CEL's / of two JSON uints. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) { return "DIV", true, nil }

// WriteTimestampArithmetic writes BigQuery timestamp arithmetic using functions.
// BigQuery uses TIMESTAMP_ADD/TIMESTAMP_SUB instead of + / - operators.
func (d *Dialect) WriteTimestampArithmetic(w *strings.Builder, op string, writeTS, writeDur func() error) error {
	if op == "+" {
		w.WriteString("TIMESTAMP_ADD(")
	} else {
		w.WriteString("TIMESTAMP_SUB(")
	}
	if err := writeTS(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeDur(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- String Functions ---

// WriteContains writes STRPOS(haystack, needle) > 0 for BigQuery.
func (d *Dialect) WriteContains(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("STRPOS(")
	if err := writeHaystack(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeNeedle(); err != nil {
		return err
	}
	w.WriteString(") > 0")
	return nil
}

// WriteSplit writes BigQuery string split using SPLIT.
func (d *Dialect) WriteSplit(w *strings.Builder, writeStr, writeDelim func() error) error {
	w.WriteString("SPLIT(")
	if err := writeStr(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeDelim(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteSplitWithLimit writes CEL's split with a limit of 2 or more for
// BigQuery: at most limit pieces, the last holding the rest of the string.
// SPLIT has no limit, so where the full split A has more than limit pieces the
// first limit - 1 are kept and the rest joined back with the delimiter as the
// last (ARRAY_SLICE counts from 0 and takes -1 for the last element):
//
//	CASE WHEN ARRAY_LENGTH(A) > n THEN ARRAY_CONCAT(ARRAY_SLICE(A, 0, n-2), [ARRAY_TO_STRING(ARRAY_SLICE(A, n-1, -1), d)]) ELSE A END
//
// The split of a NULL string is NULL, and the CASE takes the ELSE. The
// delimiter is written, and bound in a parameterized conversion, each time.
func (d *Dialect) WriteSplitWithLimit(w *strings.Builder, writeStr, writeDelim func() error, limit int64) error {
	split := func() error { return d.WriteSplit(w, writeStr, writeDelim) }
	w.WriteString("CASE WHEN ARRAY_LENGTH(")
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ") > %d THEN ARRAY_CONCAT(ARRAY_SLICE(", limit)
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", 0, %d), [ARRAY_TO_STRING(ARRAY_SLICE(", limit-2)
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", %d, -1), ", limit-1)
	if err := writeDelim(); err != nil {
		return err
	}
	w.WriteString(")]) ELSE ")
	if err := split(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJoin writes BigQuery array join using ARRAY_TO_STRING.
func (d *Dialect) WriteJoin(w *strings.Builder, writeArray, writeDelim func() error) error {
	w.WriteString("ARRAY_TO_STRING(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeDelim(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Comprehensions ---

// WriteUnnest writes BigQuery UNNEST for array unnesting.
func (d *Dialect) WriteUnnest(w *strings.Builder, writeSource func() error) error {
	w.WriteString("UNNEST(")
	if err := writeSource(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteArraySubqueryOpen writes ARRAY(SELECT for BigQuery.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("ARRAY(SELECT ")
}

// WriteArraySubqueryExprClose is a no-op for BigQuery.
func (d *Dialect) WriteArraySubqueryExprClose(_ *strings.Builder) {
}

// --- Struct ---

// WriteStructOpen writes the BigQuery struct literal opening.
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("STRUCT(")
}

// WriteStructClose writes the BigQuery struct literal closing.
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns 300 for BigQuery.
func (d *Dialect) MaxIdentifierLength() int {
	return maxBigQueryAliasLength
}

// ValidateLoopVariableName validates the name of a CEL loop variable as
// ValidateFieldName does, but against 300 characters, BigQuery's limit on an
// alias (dialect.LoopVariableNameValidator), the same as its limit on a
// column name.
func (d *Dialect) ValidateLoopVariableName(name string) error {
	return validateLoopVariableName(name)
}

// ValidateFieldName validates a field name against BigQuery naming rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ReservedKeywords returns the set of reserved SQL keywords for BigQuery.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex converts an RE2 regex pattern for BigQuery.
// BigQuery uses RE2 natively, so minimal conversion is needed.
func (d *Dialect) ConvertRegex(re2Pattern string) (string, bool, error) {
	return convertRE2ToBigQuery(re2Pattern)
}

// SupportsRegex returns true as BigQuery supports RE2 regex natively.
func (d *Dialect) SupportsRegex() bool { return true }

// --- Capabilities ---

// SupportsNativeArrays returns true as BigQuery has native array types.
func (d *Dialect) SupportsNativeArrays() bool { return true }

// SupportsJSONB returns false as BigQuery has a single JSON type.
func (d *Dialect) SupportsJSONB() bool { return false }

// SupportsIndexAnalysis returns true as BigQuery index analysis is supported.
func (d *Dialect) SupportsIndexAnalysis() bool { return true }

// SupportsSubqueryExpressions returns true: subqueries may be used as values.
func (d *Dialect) SupportsSubqueryExpressions() bool { return true }

// WriteBooleanFieldPredicate writes the boolean column unchanged: it is a
// valid predicate on its own.
func (d *Dialect) WriteBooleanFieldPredicate(_ *strings.Builder, writeField func() error) error {
	return writeField()
}

// --- Internal helpers ---

// escapeJSONFieldName escapes special characters in JSON field names for BigQuery.
func escapeJSONFieldName(fieldName string) string {
	return escapeStringLiteral(fieldName)
}

// bigqueryTypeName converts a CEL/common type name to a BigQuery type name.
func bigqueryTypeName(typeName string) string {
	switch strings.ToLower(typeName) {
	case "text", "string", "varchar":
		return "STRING"
	case "int", "integer", "bigint", "int64":
		return "INT64"
	case "double", "float", "real", "float64":
		return "FLOAT64"
	case "boolean", "bool":
		return "BOOL"
	case "bytes", "bytea", "blob":
		return "BYTES"
	default:
		return strings.ToUpper(typeName)
	}
}

// WriteIterVarRef writes a reference to a comprehension's iteration variable.
//
// The alias is the value itself here: UNNEST binds one element per row to the
// alias, so nothing has to be selected out of it.
func (d *Dialect) WriteIterVarRef(w *strings.Builder, alias string) error {
	w.WriteString(alias)
	return nil
}

// WriteComprehensionExists writes EXISTS (SELECT 1 FROM <body>).
func (d *Dialect) WriteComprehensionExists(w *strings.Builder, writeBody func() error) error {
	w.WriteString("EXISTS (SELECT 1 FROM ")
	if err := writeBody(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteComprehensionNotExists writes NOT EXISTS (SELECT 1 FROM <body>).
func (d *Dialect) WriteComprehensionNotExists(w *strings.Builder, writeBody func() error) error {
	w.WriteString("NOT EXISTS (SELECT 1 FROM ")
	if err := writeBody(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNumericCast writes CAST(expr AS FLOAT64). It implements
// dialect.NumericCastWriter: BigQuery has no :: cast.
func (d *Dialect) WriteNumericCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS FLOAT64)")
	return nil
}

// WriteStringPosition writes STRPOS(haystack, needle). It implements
// dialect.StringPositionWriter: BigQuery has no POSITION(needle IN haystack).
func (d *Dialect) WriteStringPosition(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("STRPOS(")
	if err := writeHaystack(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeNeedle(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONIndexNullTest writes JSON_TYPE(JSON_QUERY(base, '$.a[n]')) =
// 'null'. It implements dialect.JSONIndexNullTestWriter.
func (d *Dialect) WriteJSONIndexNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string, index int64) error {
	w.WriteString("JSON_TYPE(JSON_QUERY(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	fmt.Fprintf(w, "[%d]')) = 'null'", index)
	return nil
}

// WriteJSONNullTestOf writes JSON_TYPE(<json>) = 'null'. It implements
// dialect.JSONNullTestOfWriter.
func (d *Dialect) WriteJSONNullTestOf(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("JSON_TYPE(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(") = 'null'")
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

// WriteJSONNullTest writes JSON_TYPE(JSON_QUERY(base, '$.k')) = 'null', one
// JSON_QUERY for each field of the path. It implements
// dialect.JSONNullTestWriter. JSON_VALUE gives SQL NULL for a JSON null and for
// a missing key alike. JSON_TYPE takes JSON, so this assumes a JSON column
// (conformance SPEC.md, "Missing keys and JSON null"; not executed there).
func (d *Dialect) WriteJSONNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("JSON_TYPE(")
	if err := d.WriteJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'null'")
	return nil
}

// WriteTimeIntervalArithmetic writes TIME_ADD(x, interval) or
// TIME_SUB(x, interval): BigQuery's interval operators take a DATE, a
// DATETIME or a TIMESTAMP, not a TIME. It implements
// dialect.TimeIntervalArithmeticWriter.
func (d *Dialect) WriteTimeIntervalArithmetic(w *strings.Builder, op string, writeTime, writeInterval func() error) error {
	if op == "+" {
		w.WriteString("TIME_ADD(")
	} else {
		w.WriteString("TIME_SUB(")
	}
	if err := writeTime(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeInterval(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNullSafeComparison writes x IS NOT DISTINCT FROM v, or with negate
// x IS DISTINCT FROM v, which compare a NULL as a value. It implements
// dialect.NullSafeComparisonWriter.
func (d *Dialect) WriteNullSafeComparison(w *strings.Builder, negate bool, writeLHS, writeRHS func() error) error {
	if err := writeLHS(); err != nil {
		return err
	}
	if negate {
		w.WriteString(" IS DISTINCT FROM ")
	} else {
		w.WriteString(" IS NOT DISTINCT FROM ")
	}
	return writeRHS()
}

// CoalesceJSONListMembership returns true: membership in a list that holds a
// null and not the value is NULL, where CEL's in is false. It implements
// dialect.JSONListMembershipCoalescer.
func (d *Dialect) CoalesceJSONListMembership() bool { return true }

// ListColumnsAreNeverNull returns true: BigQuery stores no NULL array, and a
// NULL written to an ARRAY column is read back as an empty one. It implements
// dialect.NonNullListColumnsDialect.
func (d *Dialect) ListColumnsAreNeverNull() bool { return true }

// IntegerDivision returns the form of CEL's / of two ints. GoogleSQL's / gives a FLOAT64; DIV(a, b) truncates toward zero
// (conformance SPEC.md, "Integer division"). It implements
// dialect.IntegerDivisionDialect.
func (d *Dialect) IntegerDivision() (string, bool) { return "DIV", true }

// WriteTimestampIntervalValue writes ts + (CASE ... END) or ts - (...), the
// TIMESTAMP + INTERVAL operator, for a timestamp moved by an interval value:
// TIMESTAMP_ADD takes only INTERVAL n unit with n an INT64 (conformance
// SPEC.md, "Durations"). It implements dialect.TimestampIntervalValueWriter.
func (d *Dialect) WriteTimestampIntervalValue(w *strings.Builder, op string, writeTS, writeInterval func() error) error {
	if err := writeTS(); err != nil {
		return err
	}
	w.WriteString(" ")
	w.WriteString(op)
	w.WriteString(" ")
	return writeInterval()
}
