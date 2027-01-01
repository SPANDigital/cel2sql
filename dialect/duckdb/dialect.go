// Package duckdb implements the DuckDB SQL dialect for cel2sql.
package duckdb

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// Dialect implements dialect.Dialect for DuckDB.
type Dialect struct{}

// New creates a new DuckDB dialect.
func New() *Dialect {
	return &Dialect{}
}

func init() {
	dialect.Register(dialect.DuckDB, func() dialect.Dialect { return New() })
}

// Ensure Dialect implements dialect.Dialect at compile time.
var _ dialect.Dialect = (*Dialect)(nil)
var _ dialect.TimestampFromSecondsWriter = (*Dialect)(nil)

// DuckDB implements the optional bytes interfaces, and writes its own UNNEST
// alias, nested JSON access, JSON access operands, regex match against a
// pattern expression and comprehension source over a JSON array.
var (
	_ dialect.BytesLengthWriter              = (*Dialect)(nil)
	_ dialect.TypedBytesLiteralWriter        = (*Dialect)(nil)
	_ dialect.UnnestAliasWriter              = (*Dialect)(nil)
	_ dialect.JSONPathAccessWriter           = (*Dialect)(nil)
	_ dialect.JSONAccessOperandParenthesizer = (*Dialect)(nil)
	_ dialect.RegexMatchExprWriter           = (*Dialect)(nil)
	_ dialect.JSONArraySourceWriter          = (*Dialect)(nil)
	_ dialect.JSONNullTestWriter             = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissing     = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissingOf   = (*Dialect)(nil)
	_ dialect.SplitLengthWriter              = (*Dialect)(nil)
)

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.DuckDB }

// --- Literals ---

// WriteStringLiteral writes a DuckDB string literal with ” escaping.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	escaped := strings.ReplaceAll(value, "'", "''")
	w.WriteString("'")
	w.WriteString(escaped)
	w.WriteString("'")
}

// WriteBytesLiteral writes a DuckDB hex-encoded byte literal ('\x...').
func (d *Dialect) WriteBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("'\\x")
	for _, b := range value {
		fmt.Fprintf(w, "%02x", b)
	}
	w.WriteString("'")
	return nil
}

// WriteTypedBytesLiteral writes a DuckDB BLOB literal, '\xHH\xHH...'::BLOB,
// with every byte escaped. It implements dialect.TypedBytesLiteralWriter: an
// untyped string is text on DuckDB, and a string cast to BLOB reads \xHH as one
// byte and any other character as itself, so the hex digits of
// WriteBytesLiteral must not be run together here.
func (d *Dialect) WriteTypedBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("'")
	for _, b := range value {
		fmt.Fprintf(w, "\\x%02X", b)
	}
	w.WriteString("'::BLOB")
	return nil
}

// WriteBytesLength writes octet_length(expr). It implements
// dialect.BytesLengthWriter: DuckDB has no LENGTH for a BLOB.
func (d *Dialect) WriteBytesLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("octet_length(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteParamPlaceholder writes a DuckDB positional parameter ($1, $2, ...).
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, paramIndex int) {
	fmt.Fprintf(w, "$%d", paramIndex)
}

// --- Operators ---

// WriteStringConcat writes DuckDB string concatenation using ||.
func (d *Dialect) WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(" || ")
	return writeRHS()
}

// WriteRegexMatch writes regexp_matches(target, 'pattern'), with the option
// 'i' when the match ignores case.
//
// regexp_matches is true when the pattern matches any part of the string, as
// CEL's matches() is, on every DuckDB version. The ~ operator is not: before
// DuckDB 2.0 it must match the whole string, and ~* does not exist before 2.0.
func (d *Dialect) WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, caseInsensitive bool) error {
	w.WriteString("regexp_matches(")
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(", '")
	w.WriteString(strings.ReplaceAll(pattern, "'", "''"))
	w.WriteString("'")
	if caseInsensitive {
		w.WriteString(", 'i'")
	}
	w.WriteString(")")
	return nil
}

// WriteRegexMatchExpr writes regexp_matches(target, pattern) for a pattern
// that is not a literal. It implements dialect.RegexMatchExprWriter. The ~
// operator would match the whole string before DuckDB 2.0 and any part of it
// from 2.0; regexp_matches matches any part on every version, as CEL does.
func (d *Dialect) WriteRegexMatchExpr(w *strings.Builder, writeTarget, writePattern func() error) error {
	w.WriteString("regexp_matches(")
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

// WriteLikeEscape writes the DuckDB LIKE escape clause.
//
// DuckDB does not treat a backslash as an escape character inside a string
// literal, and requires the escape string to be exactly one character, so the
// backslash is written once.
func (d *Dialect) WriteLikeEscape(w *strings.Builder) {
	w.WriteString(" ESCAPE '\\'")
}

// WriteArrayMembership writes a DuckDB array membership test using = ANY().
func (d *Dialect) WriteArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" = ANY(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Type Casting ---

// WriteCastToNumeric writes a DuckDB numeric cast (::DOUBLE).
func (d *Dialect) WriteCastToNumeric(w *strings.Builder) {
	w.WriteString("::DOUBLE")
}

// WriteTypeName writes a DuckDB type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("BOOLEAN")
	case "bytes":
		w.WriteString("BLOB")
	case "double":
		w.WriteString("DOUBLE")
	case "int":
		w.WriteString("BIGINT")
	case "string":
		w.WriteString("VARCHAR")
	case "uint":
		w.WriteString("UBIGINT")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS <int type>) for DuckDB.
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

// WriteBoolToString writes CAST(expr AS <string type>) for DuckDB, which gives 'true' or 'false'.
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

// WriteStringLength writes LENGTH(expr) for DuckDB, which counts characters for a string value.
func (d *Dialect) WriteStringLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEpochExtract writes EXTRACT(EPOCH FROM expr)::BIGINT for DuckDB.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("EXTRACT(EPOCH FROM ")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")::BIGINT")
	return nil
}

// WriteTimestampFromSeconds writes timestamp(n) of an int n, the instant n
// seconds after the Unix epoch, as to_timestamp(n) (conformance SPEC.md, "Timestamps
// from numbers"). It implements dialect.TimestampFromSecondsWriter.
func (d *Dialect) WriteTimestampFromSeconds(w *strings.Builder, writeSeconds func() error) error {
	w.WriteString("to_timestamp(")
	if err := writeSeconds(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampCast writes a DuckDB CAST to TIMESTAMPTZ.
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS TIMESTAMPTZ)")
	return nil
}

// --- Arrays ---

// WriteArrayLiteralOpen writes the DuckDB array literal opening ([).
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("[")
}

// WriteArrayLiteralClose writes the DuckDB array literal closing (]).
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString("]")
}

// WriteArrayLength writes COALESCE(array_length(expr), 0) for DuckDB.
func (d *Dialect) WriteArrayLength(w *strings.Builder, _ int, writeExpr func() error) error {
	w.WriteString("COALESCE(array_length(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("), 0)")
	return nil
}

// WriteSplitLength writes array_length(expr) for DuckDB, implementing
// dialect.SplitLengthWriter: the length of a NULL split stays NULL, where the
// COALESCE of WriteArrayLength would make it 0.
func (d *Dialect) WriteSplitLength(w *strings.Builder, writeSplit func() error) error {
	w.WriteString("array_length(")
	if err := writeSplit(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteListIndex writes DuckDB 1-indexed array access.
func (d *Dialect) WriteListIndex(w *strings.Builder, writeArray func() error, writeIndex func() error) error {
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString("[")
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(" + 1]")
	return nil
}

// WriteListIndexConst writes DuckDB constant array index access (0-indexed to 1-indexed).
func (d *Dialect) WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error {
	if err := writeArray(); err != nil {
		return err
	}
	fmt.Fprintf(w, "[%d]", index+1)
	return nil
}

// WriteEmptyTypedArray writes an empty DuckDB typed array.
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, typeName string) {
	w.WriteString("[]::") //nolint:gocritic
	w.WriteString(typeName)
	w.WriteString("[]")
}

// --- JSON ---

// WriteJSONFieldAccess writes DuckDB JSON field access using -> or ->> operators.
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, isFinal bool) error {
	if err := writeBase(); err != nil {
		return err
	}
	escaped := escapeJSONFieldName(fieldName)
	if isFinal {
		w.WriteString("->>'")
	} else {
		w.WriteString("->'")
	}
	w.WriteString(escaped)
	w.WriteString("'")
	return nil
}

// GuardsBuiltListConcatOperand returns true: map() or filter() of a NULL
// list that is an operand of a concatenation is guarded in place, since its
// subquery gives no rows. It implements dialect.BuiltListConcatOperandGuarder.
func (d *Dialect) GuardsBuiltListConcatOperand() bool { return true }

// WriteJSONListAsTypedList writes CAST(x AS BIGINT[]), a JSON list of
// numbers as a native list of its declared type (conformance SPEC.md, "JSON
// lists"). It implements dialect.TypedJSONListWriter.
func (d *Dialect) WriteJSONListAsTypedList(w *strings.Builder, _ bool, elemType string, writeJSON func() error) error {
	w.WriteString("CAST(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(" AS ")
	d.WriteTypeName(w, elemType)
	w.WriteString("[])")
	return nil
}

// WriteJSONListAsNativeList writes CAST(x AS VARCHAR[]), a list held in JSON made a native
// list of text before it is concatenated. It implements
// dialect.JSONListAsNativeListWriter.
func (d *Dialect) WriteJSONListAsNativeList(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("CAST(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(" AS VARCHAR[])")
	return nil
}

// WriteJSONListIndex writes base->>n, and (base->'a'->>n) below a field, in
// parentheses as every chain of two or more steps is (conformance SPEC.md,
// "JSON lists" and "JSON access on DuckDB"). A single step is parenthesized
// as an operand where a field access is (ParenthesizeJSONAccessOperand). It
// implements dialect.JSONListIndexWriter.
func (d *Dialect) WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error {
	wrap := len(path) > 0
	if wrap {
		w.WriteString("(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	for _, field := range path {
		writeJSONStep(w, field, false)
	}
	fmt.Fprintf(w, "->>%d", index)
	if wrap {
		w.WriteString(")")
	}
	return nil
}

// writeJSONStep writes one step of a JSON access: ->'k' for a key and ->n
// for a list index step (dialect.JSONPathIndex), with ->> where final.
func writeJSONStep(w *strings.Builder, segment string, final bool) {
	if final {
		w.WriteString("->>")
	} else {
		w.WriteString("->")
	}
	if n, ok := dialect.JSONPathIndexOf(segment); ok {
		w.WriteString(strconv.FormatUint(n, 10))
		return
	}
	w.WriteString("'")
	w.WriteString(escapeJSONFieldName(segment))
	w.WriteString("'")
}

// WriteJSONObjectTest writes json_type(base->'a') = 'OBJECT', the value read
// as JSON as WriteJSONPathAccess writes it (a path of two or more segments in
// parentheses), and json_type(base) = 'OBJECT' for an empty path. It
// implements dialect.JSONObjectTestWriter.
func (d *Dialect) WriteJSONObjectTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("json_type(")
	if err := d.WriteJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'OBJECT'")
	return nil
}

// WriteJSONPathAccess writes a JSON field access below writeBase. It
// implements dialect.JSONPathAccessWriter. One field is base->>'f' (or
// base->'f'). An access of more than one field is written in parentheses,
// (base->'a'->>'b'): DuckDB 2.0 reads base->'a'->>'b' = 'v' as
// base->('a'->>('b' = 'v')), which is an error, where 1.x reads it as a
// comparison of the access. The conformance suite asks for the parentheses on
// every chain, a JSON one read as JSON and a function argument too:
// json_each((base->'a'->'b')) (SPEC.md, "JSON access on DuckDB").
func (d *Dialect) WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, isFinal bool) error {
	wrap := len(path) > 1
	if wrap {
		w.WriteString("(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	for i, field := range path {
		writeJSONStep(w, field, isFinal && i == len(path)-1)
	}
	if wrap {
		w.WriteString(")")
	}
	return nil
}

// WriteJSONDynMembership writes CASE json_type(X) WHEN 'ARRAY' THEN EXISTS
// (SELECT 1 FROM json_each(X) WHERE json_extract_string(value, '$') = 'q')
// WHEN 'OBJECT' THEN list_contains(json_keys(X), 'q') END, X the JSON value
// as WriteJSONPathAccess reads it. It implements
// dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONDynMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, coalesce, outerKey, nullableKey bool) error {
	writeX := func() error { return d.WriteJSONPathAccess(w, writeBase, path, false) }
	w.WriteString("CASE json_type(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") WHEN 'ARRAY' THEN ")
	if outerKey {
		if err := d.WriteJSONOuterMembership(w, writeKey, writeX, false); err != nil {
			return err
		}
	} else if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
		return d.WriteNestedJSONArrayMembership(w, writeKey, writeX)
	}); err != nil {
		return err
	}
	w.WriteString(" WHEN 'OBJECT' THEN ")
	if err := dialect.WriteCoalescedFalse(w, nullableKey, func() error { return writeJSONKeysContains(w, writeX, writeKey) }); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONMapKeyMembership writes CASE WHEN json_type(X) = 'OBJECT' THEN
// list_contains(json_keys(X), 'q') END. It implements
// dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONMapKeyMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, _, nullableKey bool) error {
	writeX := func() error { return d.WriteJSONPathAccess(w, writeBase, path, false) }
	w.WriteString("CASE WHEN json_type(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") = 'OBJECT' THEN ")
	if err := dialect.WriteCoalescedFalse(w, nullableKey, func() error { return writeJSONKeysContains(w, writeX, writeKey) }); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONOuterMembership writes COALESCE(v IN (SELECT
// json_extract_string(value, '$') FROM json_each(X)), FALSE), and
// list_contains(json_keys(X), v) where ofKeys, which reads no subquery: the
// value is evaluated outside the subquery, so a column it names, key or
// value, is not read as a column of json_each. It is false for a NULL value,
// as EXISTS (...) is. It implements dialect.JSONOuterMembershipWriter.
func (d *Dialect) WriteJSONOuterMembership(w *strings.Builder, writeElem, writeX func() error, ofKeys bool) error {
	if ofKeys {
		return writeJSONKeysContains(w, writeX, writeElem)
	}
	w.WriteString("COALESCE(")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN (SELECT json_extract_string(value, '$') FROM json_each(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(")), FALSE)")
	return nil
}

// writeJSONKeysContains writes list_contains(json_keys(X), key).
func writeJSONKeysContains(w *strings.Builder, writeX, writeKey func() error) error {
	w.WriteString("list_contains(json_keys(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString("), ")
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// ParenthesizeJSONAccessOperand implements
// dialect.JSONAccessOperandParenthesizer. Before 2.0, DuckDB parses -> and
// ->> with lower precedence than whatever stands to their left in the same
// expression: age > 30 AND page->>'title' = 'test' fails ("Failed to cast
// value to numerical"), and 'test' = page->>'title' is read as
// ('test' = page)->>'title'. (page->>'title') is right on every version. An
// access of more than one field is already written in parentheses by
// WriteJSONPathAccess, so it needs none of its own.
func (d *Dialect) ParenthesizeJSONAccessOperand(path []string, _ bool) bool {
	return len(path) <= 1
}

// WriteJSONExistence writes a DuckDB JSON key existence check using json_exists.
func (d *Dialect) WriteJSONExistence(w *strings.Builder, _ bool, fieldName string, writeBase func() error) error {
	w.WriteString("json_exists(")
	if err := writeBase(); err != nil {
		return err
	}
	escaped := escapeJSONFieldName(fieldName)
	w.WriteString(", '$.")
	w.WriteString(escaped)
	w.WriteString("')")
	return nil
}

// WriteJSONArrayElements writes DuckDB JSON array expansion using json_each.
func (d *Dialect) WriteJSONArrayElements(w *strings.Builder, _ bool, _ bool, writeExpr func() error) error {
	w.WriteString("json_each(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONArrayLength writes json_array_length(expr) for DuckDB. The length of
// an empty JSON array is 0, so it takes no COALESCE, which would make a missing
// list 0 (conformance SPEC.md, "Missing keys and JSON null").
func (d *Dialect) WriteJSONArrayLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("json_array_length(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONExtractPath writes DuckDB JSON path existence using json_exists.
func (d *Dialect) WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error {
	w.WriteString("json_exists(")
	if err := writeRoot(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, pathSegments, escapeJSONFieldName)
	w.WriteString("')")
	return nil
}

// WriteJSONArrayMembership writes DuckDB JSON array membership using
// EXISTS (SELECT 1 FROM json_each(arr) WHERE json_extract_string(value, '$') = elem).
//
// json_each's value column is JSON, so value = 'x' casts 'x' to JSON and fails
// as malformed JSON; json_extract_string gives the element as text.
func (d *Dialect) WriteJSONArrayMembership(w *strings.Builder, _ string, writeElem func() error, writeArray func() error) error {
	w.WriteString("EXISTS (SELECT 1 FROM json_each(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(") WHERE json_extract_string(value, '$') = ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNestedJSONArrayMembership writes DuckDB nested JSON array membership using
// EXISTS (SELECT 1 FROM json_each(arr) WHERE json_extract_string(value, '$') = elem),
// for the same reason as WriteJSONArrayMembership.
func (d *Dialect) WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	w.WriteString("EXISTS (SELECT 1 FROM json_each(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(") WHERE json_extract_string(value, '$') = ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Timestamps ---

// WriteDuration writes a DuckDB INTERVAL literal. A negative count is written
// in parentheses, INTERVAL (-30) MINUTE: DuckDB's parser accepts only an
// unsigned number or a parenthesized expression after INTERVAL, and rejects
// INTERVAL -30 MINUTE.
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	if value < 0 {
		fmt.Fprintf(w, "INTERVAL (%d) %s", value, unit)
		return
	}
	fmt.Fprintf(w, "INTERVAL %d %s", value, unit)
}

// WriteInterval writes a DuckDB INTERVAL expression. The count is written in
// parentheses unless it is an unsigned integer literal, for the reason given
// at WriteDuration: INTERVAL $1 MONTH and INTERVAL -1 MONTH are syntax errors
// on DuckDB, INTERVAL ($1) MONTH and INTERVAL (-1) MONTH are not.
func (d *Dialect) WriteInterval(w *strings.Builder, writeValue func() error, unit string) error {
	w.WriteString("INTERVAL ")
	start := w.Len()
	if err := writeValue(); err != nil {
		return err
	}
	if written := w.String()[start:]; !isUnsignedInteger(written) {
		// The value is already written; put it in parentheses.
		out := w.String()
		w.Reset()
		w.WriteString(out[:start])
		w.WriteString("(")
		w.WriteString(written)
		w.WriteString(")")
	}
	w.WriteString(" ")
	w.WriteString(unit)
	return nil
}

// isUnsignedInteger reports whether s is one or more ASCII digits.
func isUnsignedInteger(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// WriteExtract writes a DuckDB EXTRACT expression.
//
// DOW is 0 for Sunday, as CEL's getDayOfWeek() is, and SECOND is a whole
// number. MILLISECONDS is the seconds field in milliseconds (7123 for
// 07.123 s), where CEL's getMilliseconds() is the 123 within the second, so
// it is reduced with % 1000.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	w.WriteString("EXTRACT(")
	w.WriteString(part)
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
	if part == "MILLISECONDS" {
		w.WriteString(" % 1000")
	}
	return nil
}

// WriteDurationAccessor writes epoch_us(d) // n: epoch_us is the length of
// d in whole microseconds, a BIGINT, a difference of two timestamps too, and
// // truncates it toward zero. EXTRACT(EPOCH FROM d) is a DOUBLE, which loses
// the last digit of a duration that is not a whole number of seconds:
// TRUNC(EXTRACT(EPOCH FROM INTERVAL 1001 MILLISECOND) * 1000) is 1000
// (conformance SPEC.md, "Duration accessors"). The result is an integer, so
// it needs no cast as an operand of / or %. It implements
// dialect.DurationAccessorWriter.
func (d *Dialect) WriteDurationAccessor(w *strings.Builder, unit string, writeDuration func(operand bool) error) error {
	w.WriteString("epoch_us(")
	if err := writeDuration(false); err != nil {
		return err
	}
	fmt.Fprintf(w, ") // %d", dialect.DurationAccessorMicros(unit))
	return nil
}

// WriteJSONUintType writes UBIGINT: a JSON uint is CAST(x->>'k' AS UBIGINT); / is a // b (conformance SPEC.md, "JSON uints"). It implements
// dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(w *strings.Builder) error {
	w.WriteString("UBIGINT")
	return nil
}

// UintDivision returns the form of CEL's / of two JSON uints. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) { return "//", false, nil }

// WriteTimestampArithmetic writes DuckDB timestamp arithmetic.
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

// WriteContains writes CONTAINS(haystack, needle) for DuckDB.
func (d *Dialect) WriteContains(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("CONTAINS(")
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

// WriteSplit writes DuckDB string split using STRING_SPLIT.
func (d *Dialect) WriteSplit(w *strings.Builder, writeStr, writeDelim func() error) error {
	w.WriteString("STRING_SPLIT(")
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

// WriteSplitWithLimit writes CEL's split with a limit of 2 or more for DuckDB:
// at most limit pieces, the last holding the rest of the string. STRING_SPLIT
// has no limit, so where the full split A has more than limit pieces the first
// limit - 1 are kept and the rest joined back with the delimiter as the last:
//
//	CASE WHEN array_length(A) > n THEN A[1:n-1] || [array_to_string(A[n:], d)] ELSE A END
//
// The split of a NULL string is NULL, and the CASE takes the ELSE. The
// delimiter is written, and bound in a parameterized conversion, each time.
func (d *Dialect) WriteSplitWithLimit(w *strings.Builder, writeStr, writeDelim func() error, limit int64) error {
	split := func() error { return d.WriteSplit(w, writeStr, writeDelim) }
	w.WriteString("CASE WHEN array_length(")
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ") > %d THEN ", limit)
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, "[1:%d] || [array_to_string(", limit-1)
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, "[%d:], ", limit)
	if err := writeDelim(); err != nil {
		return err
	}
	w.WriteString(")] ELSE ")
	if err := split(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJoin writes DuckDB array join using ARRAY_TO_STRING.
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

// WriteUnnestAlias writes " AS _t(alias)". It implements
// dialect.UnnestAliasWriter: before DuckDB 2.0, UNNEST(list) AS x names the
// one-column table x, so x is a struct holding the element; naming the column
// binds the element itself on every version.
func (d *Dialect) WriteUnnestAlias(w *strings.Builder, alias string) {
	w.WriteString(" AS _t(")
	w.WriteString(alias)
	w.WriteString(")")
}

// WriteUnnest writes DuckDB UNNEST for array unnesting.
func (d *Dialect) WriteUnnest(w *strings.Builder, writeSource func() error) error {
	w.WriteString("UNNEST(")
	if err := writeSource(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteArraySubqueryOpen writes ARRAY(SELECT for DuckDB.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("ARRAY(SELECT ")
}

// WriteArraySubqueryExprClose is a no-op for DuckDB (no wrapper around the expression).
func (d *Dialect) WriteArraySubqueryExprClose(_ *strings.Builder) {
}

// --- Struct ---

// WriteStructOpen writes the DuckDB struct literal opening.
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("ROW(")
}

// WriteStructClose writes the DuckDB struct literal closing.
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns 0 as DuckDB has no hard identifier length limit.
func (d *Dialect) MaxIdentifierLength() int {
	return 0
}

// ValidateFieldName validates a field name against DuckDB naming rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ReservedKeywords returns the set of reserved SQL keywords for DuckDB.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex converts an RE2 regex pattern to DuckDB-compatible format.
// DuckDB uses RE2 natively, so minimal conversion is needed.
func (d *Dialect) ConvertRegex(re2Pattern string) (string, bool, error) {
	return convertRE2ToDuckDB(re2Pattern)
}

// SupportsRegex returns true as DuckDB supports RE2 regex natively.
func (d *Dialect) SupportsRegex() bool { return true }

// --- Capabilities ---

// SupportsNativeArrays returns true as DuckDB has native array (LIST) types.
func (d *Dialect) SupportsNativeArrays() bool { return true }

// SupportsJSONB returns false as DuckDB has a single JSON type.
func (d *Dialect) SupportsJSONB() bool { return false }

// SupportsIndexAnalysis returns true as DuckDB index analysis is supported.
func (d *Dialect) SupportsIndexAnalysis() bool { return true }

// SupportsSubqueryExpressions returns true: subqueries may be used as values.
func (d *Dialect) SupportsSubqueryExpressions() bool { return true }

// WriteBooleanFieldPredicate writes the boolean column unchanged: it is a
// valid predicate on its own.
func (d *Dialect) WriteBooleanFieldPredicate(_ *strings.Builder, writeField func() error) error {
	return writeField()
}

// --- Internal helpers ---

// escapeJSONFieldName escapes special characters in JSON field names for DuckDB.
func escapeJSONFieldName(fieldName string) string {
	return strings.ReplaceAll(fieldName, "'", "''")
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

// WriteJSONArraySource writes UNNEST(CAST(array AS VARCHAR[])) AS _t(alias),
// or JSON[] in place of VARCHAR[] for elements read as JSON. It implements
// dialect.JSONArraySourceWriter. json_each(array) AS alias binds alias to
// the row of json_each, a struct, so alias = 'x' fails; and UNNEST of the
// ->> text fails, as UNNEST takes a list. The cast gives each element of a
// JSON array of strings as text without its quotes, on 1.4.5, 1.5.6 and
// 2.0.0, and _t(alias) names the element as WriteUnnestAlias does.
func (d *Dialect) WriteJSONArraySource(w *strings.Builder, asText bool, writeArray func() error, alias string) error {
	w.WriteString("UNNEST(CAST(")
	if err := writeArray(); err != nil {
		return err
	}
	if asText {
		w.WriteString(" AS VARCHAR[]))")
	} else {
		w.WriteString(" AS JSON[]))")
	}
	d.WriteUnnestAlias(w, alias)
	return nil
}

// WriteJSONIndexNullTest writes json_type(base->'a'->n) = 'NULL'. It
// implements dialect.JSONIndexNullTestWriter.
func (d *Dialect) WriteJSONIndexNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string, index int64) error {
	// A chain of two steps or more is in parentheses, as in
	// WriteJSONNullTest: json_type((tree->'labels'->0)).
	wrap := len(path) > 0
	w.WriteString("json_type(")
	if wrap {
		w.WriteString("(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	for _, field := range path {
		writeJSONStep(w, field, false)
	}
	fmt.Fprintf(w, "->%d", index)
	if wrap {
		w.WriteString(")")
	}
	w.WriteString(") = 'NULL'")
	return nil
}

// WriteJSONNullTestOf writes json_type(<json>) = 'NULL'. It implements
// dialect.JSONNullTestOfWriter.
func (d *Dialect) WriteJSONNullTestOf(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("json_type(")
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

// WriteJSONNullTest writes json_type(base->'k') = 'NULL', the access read as
// JSON as WriteJSONPathAccess writes it, so a path of more than one field is
// in parentheses. It implements dialect.JSONNullTestWriter. ->> gives SQL NULL
// for a JSON null and for a missing key alike; json_type is 'NULL' for the one
// and NULL for the other (conformance SPEC.md, "Missing keys and JSON null").
func (d *Dialect) WriteJSONNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("json_type(")
	if err := d.WriteJSONPathAccess(w, writeBase, path, false); err != nil {
		return err
	}
	w.WriteString(") = 'NULL'")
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

// WriteListLength writes array_length(expr), the length of a list column, which is
// NULL for a NULL list. It implements dialect.ListLengthWriter.
func (d *Dialect) WriteListLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("array_length(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// IntegerDivision returns the form of CEL's / of two ints. DuckDB's / of two integers gives a DOUBLE; // truncates toward zero, for a negative operand too, and is exact beyond 2^53
// (conformance SPEC.md, "Integer division"). It implements
// dialect.IntegerDivisionDialect.
func (d *Dialect) IntegerDivision() (string, bool) { return "//", false }
