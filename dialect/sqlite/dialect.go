// Package sqlite implements the SQLite SQL dialect for cel2sql.
package sqlite

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/internal/tsfrac"
)

// Dialect implements dialect.Dialect for SQLite.
type Dialect struct{}

// New creates a new SQLite dialect.
func New() *Dialect {
	return &Dialect{}
}

func init() {
	dialect.Register(dialect.SQLite, func() dialect.Dialect { return New() })
}

// Ensure Dialect implements dialect.Dialect at compile time.
var _ dialect.Dialect = (*Dialect)(nil)
var _ dialect.DurationValuesDialect = (*Dialect)(nil)
var _ dialect.TimestampFromSecondsWriter = (*Dialect)(nil)

// A timestamp literal with a fraction of a second is written with strftime.
var _ dialect.TimestampLiteralWriter = (*Dialect)(nil)

var _ dialect.DurationPrecisionDialect = (*Dialect)(nil)

// Optional interfaces the converter checks for.
var (
	_ dialect.ListConcatWriter             = (*Dialect)(nil)
	_ dialect.StringPositionWriter         = (*Dialect)(nil)
	_ dialect.StringReverseWriter          = (*Dialect)(nil)
	_ dialect.JSONNullTestWriter           = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissing   = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissingOf = (*Dialect)(nil)
	_ dialect.JSONPathAccessWriter         = (*Dialect)(nil)
)

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.SQLite }

// --- Literals ---

// WriteStringLiteral writes a SQLite string literal with ” escaping.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	escaped := strings.ReplaceAll(value, "'", "''")
	w.WriteString("'")
	w.WriteString(escaped)
	w.WriteString("'")
}

// WriteBytesLiteral writes a SQLite hex-encoded byte literal (X'...').
func (d *Dialect) WriteBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("X'")
	for _, b := range value {
		fmt.Fprintf(w, "%02x", b)
	}
	w.WriteString("'")
	return nil
}

// WriteParamPlaceholder writes a SQLite positional parameter (?).
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, _ int) {
	w.WriteString("?")
}

// --- Operators ---

// WriteStringConcat writes SQLite string concatenation using ||.
func (d *Dialect) WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(" || ")
	return writeRHS()
}

// WriteRegexMatch returns an error as SQLite does not natively support regex.
func (d *Dialect) WriteRegexMatch(_ *strings.Builder, _ func() error, _ string, _ bool) error {
	return fmt.Errorf("%w: regex matching", dialect.ErrUnsupportedFeature)
}

// WriteLikeEscape writes the SQLite LIKE escape clause.
// SQLite does not use backslash escaping in string literals, so '\' is a single character.
func (d *Dialect) WriteLikeEscape(w *strings.Builder) {
	w.WriteString(" ESCAPE '\\'")
}

// WriteArrayMembership writes a SQLite array membership test using json_each.
func (d *Dialect) WriteArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN (SELECT value FROM json_each(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}

// --- Type Casting ---

// WriteCastToNumeric writes a SQLite numeric cast (CAST(... AS REAL)).
func (d *Dialect) WriteCastToNumeric(w *strings.Builder) {
	w.WriteString(" + 0")
}

// WriteTypeName writes a SQLite type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("INTEGER")
	case "bytes":
		w.WriteString("BLOB")
	case "double":
		w.WriteString("REAL")
	case "int":
		w.WriteString("INTEGER")
	case "string":
		w.WriteString("TEXT")
	case "uint":
		w.WriteString("INTEGER")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS <int type>) for SQLite.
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

// WriteBoolToString writes a CASE expression for SQLite.
//
// SQLite has no boolean type: TRUE is the integer 1, and CAST(TRUE AS TEXT) is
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

// WriteStringLength writes LENGTH(expr) for SQLite, which counts characters for a text value.
func (d *Dialect) WriteStringLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEpochExtract writes strftime('%s', expr) for SQLite.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(strftime('%s', ")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(") AS INTEGER)")
	return nil
}

// WriteTimestampFromSeconds writes timestamp(n) of an int n, the instant n
// seconds after the Unix epoch, as datetime(n, 'unixepoch') (conformance SPEC.md, "Timestamps
// from numbers"). It implements dialect.TimestampFromSecondsWriter.
func (d *Dialect) WriteTimestampFromSeconds(w *strings.Builder, writeSeconds func() error) error {
	w.WriteString("datetime(")
	if err := writeSeconds(); err != nil {
		return err
	}
	w.WriteString(", 'unixepoch')")
	return nil
}

// WriteTimestampCast writes a SQLite datetime cast.
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("datetime(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampLiteral writes timestamp(s) of a string literal: datetime(s)
// for a whole second, or a fraction of zeros only, whose text then equals a
// whole second stored without a fraction; strftime('%Y-%m-%d %H:%M:%f', s)
// for a fraction of one to three digits, as datetime() drops the fraction;
// and an unsupported-dialect-feature error for four digits or more, which
// %f, keeping milliseconds only, cannot hold (conformance SPEC.md, "Timestamp
// literals"). It implements dialect.TimestampLiteralWriter.
func (d *Dialect) WriteTimestampLiteral(w *strings.Builder, literal string, writeLiteral func() error) error {
	switch digits := tsfrac.Digits(literal); {
	case digits == 0:
		return d.WriteTimestampCast(w, writeLiteral)
	case digits > 3:
		return fmt.Errorf("%w: a timestamp literal finer than a millisecond", dialect.ErrUnsupportedFeature)
	}
	w.WriteString(fractionalTimestampOpen)
	if err := writeLiteral(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampComparisonOperand writes one side of a comparison of two
// timestamps as its julianday(): julianday(x) for a column or another
// timestamp expression, julianday(s) for a literal timestamp(s), written as
// it is, julianday(n, 'unixepoch') for timestamp(n) of an int n, and julianday(x, m1, m2, ...) for x moved by durations or intervals
// whose modifiers are m1, m2, ...
// SQLite holds a timestamp as text, which compares as time only when both
// sides have as many digits in their fraction, and julianday() reads either
// to the millisecond (conformance SPEC.md, "Timestamp comparisons on
// SQLite"). A literal with a fraction finer than a millisecond fails, as in
// WriteTimestampLiteral. It implements dialect.TimestampComparisonWriter.
func (d *Dialect) WriteTimestampComparisonOperand(w *strings.Builder, operand dialect.TimestampOperand) error {
	if operand.Literal && tsfrac.Digits(operand.Text) > 3 {
		return fmt.Errorf("%w: a timestamp literal finer than a millisecond", dialect.ErrUnsupportedFeature)
	}
	w.WriteString("julianday(")
	if err := operand.Write(); err != nil {
		return err
	}
	if operand.UnixSeconds {
		w.WriteString(", 'unixepoch'")
	}
	for _, move := range operand.Moves {
		w.WriteString(", ")
		start := w.Len()
		if err := move.Write(); err != nil {
			return err
		}
		if move.Op == "-" {
			negateModifier(w, start)
		}
	}
	w.WriteString(")")
	return nil
}

// fractionalTimestampOpen opens the form of a timestamp with a fraction of a
// second: a timestamp literal with one (WriteTimestampLiteral), and arithmetic
// on such a value (writeDateTimeArithmetic).
const fractionalTimestampOpen = "strftime('%Y-%m-%d %H:%M:%f', "

// writeDateTimeArithmetic writes the timestamp or datetime x, which
// writeValue writes, moved by the modifier m, which writeModifier writes.
//
// A CEL timestamp (timestamp set) is always strftime('%Y-%m-%d %H:%M:%f', x, m):
// datetime(x, m) drops any fraction of a second, the one x holds as well as one
// m adds, so datetime() is not used for arithmetic on a timestamp. Each move is
// one call, so moves nest (SPEC.md, "Durations", Outside a comparison on
// SQLite).
//
// A datetime of the sql-datetime environment keeps datetime(x, m) (SPEC.md,
// "Intervals"), except where the result has a fraction of a second: where x is
// itself written in fractionalTimestampOpen form, and where m is a modifier
// with a fraction of a second, such as '+0.1 seconds' (WriteDuration).
//
// This is the form of arithmetic outside a comparison, such as the operand of
// an accessor; in a comparison of two timestamps each side is julianday(x, m)
// instead (WriteTimestampComparisonOperand; SPEC.md, "Timestamp comparisons
// on SQLite").
func writeDateTimeArithmetic(w *strings.Builder, op string, timestamp bool, writeValue, writeModifier func() error) error {
	open := w.Len()
	w.WriteString("datetime(")
	valueStart := w.Len()
	if err := writeValue(); err != nil {
		return err
	}
	fractional := isFractionalTimestamp(w.String()[valueStart:])
	w.WriteString(", ")
	start := w.Len()
	if err := writeModifier(); err != nil {
		return err
	}
	if op == "-" {
		negateModifier(w, start)
	}
	w.WriteString(")")
	if timestamp || fractional || isFractionalSecondsModifier(w.String()[start:w.Len()-1]) {
		all := w.String()
		w.Reset()
		w.WriteString(all[:open])
		w.WriteString(fractionalTimestampOpen)
		w.WriteString(all[valueStart:])
	}
	return nil
}

// isFractionalSecondsModifier reports whether modifier is one that
// writeFractionalSeconds writes with a fraction, such as '+0.1 seconds'.
func isFractionalSecondsModifier(modifier string) bool {
	body, ok := strings.CutPrefix(modifier, "'")
	if !ok || body == "" || (body[0] != '+' && body[0] != '-') {
		return false
	}
	number, ok := strings.CutSuffix(body[1:], " seconds'")
	if !ok {
		return false
	}
	whole, frac, found := strings.Cut(number, ".")
	return found && isUnsignedInteger(whole) && isUnsignedInteger(frac)
}

// isFractionalTimestamp reports whether sql is one call in
// fractionalTimestampOpen form: it opens with it, and the parenthesis that
// opens closes at the end of sql. Parentheses in quoted text do not count.
func isFractionalTimestamp(sql string) bool {
	if !strings.HasPrefix(sql, fractionalTimestampOpen) {
		return false
	}
	depth := 0
	inQuote := false
	for i := 0; i < len(sql); i++ {
		switch c := sql[i]; {
		case c == '\'':
			inQuote = !inQuote // '' inside quoted text toggles twice
		case inQuote:
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				return i == len(sql)-1
			}
		}
	}
	return false
}

// --- Arrays ---

// WriteArrayLiteralOpen writes the SQLite JSON array literal opening.
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("json_array(")
}

// WriteArrayLiteralClose writes the SQLite JSON array literal closing.
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString(")")
}

// WriteArrayLength writes json_array_length(expr) for SQLite.
func (d *Dialect) WriteArrayLength(w *strings.Builder, _ int, writeExpr func() error) error {
	w.WriteString("COALESCE(json_array_length(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("), 0)")
	return nil
}

// WriteListIndex writes SQLite JSON array index access:
// json_extract(arr, '$[' || (i) || ']'). || binds more tightly than every other
// binary operator on SQLite, so the index is always in parentheses: without
// them '$[' || n + 1 || ']' is ('$[' || n) + (1 || ']'), a number (conformance
// SPEC.md, "Computed list indexes").
func (d *Dialect) WriteListIndex(w *strings.Builder, writeArray func() error, writeIndex func() error) error {
	w.WriteString("json_extract(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", '$[' || (")
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(") || ']')")
	return nil
}

// WriteListIndexConst writes SQLite JSON constant array index access.
func (d *Dialect) WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error {
	w.WriteString("json_extract(")
	if err := writeArray(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", '$[%d]')", index)
	return nil
}

// WriteEmptyTypedArray writes an empty SQLite JSON array.
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, _ string) {
	w.WriteString("json_array()")
}

// --- JSON ---

// WriteJSONFieldAccess writes SQLite JSON field access using json_extract.
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, _ bool) error {
	w.WriteString("json_extract(")
	if err := writeBase(); err != nil {
		return err
	}
	escaped := escapeJSONFieldName(fieldName)
	w.WriteString(", '$.")
	w.WriteString(escaped)
	w.WriteString("')")
	return nil
}

// WriteJSONPathAccess writes json_extract(base, '$.a.b'), a path of several
// fields as one path argument. It implements dialect.JSONPathAccessWriter.
// The nested json_extract(json_extract(base, '$.a'), '$.b') passes the text
// of a JSON string at a to the outer call, which reads it as JSON, where CEL
// cannot select a field of a string (conformance SPEC.md, "JSON lists").
func (d *Dialect) WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, _ bool) error {
	w.WriteString("json_extract(")
	if err := writeBase(); err != nil {
		return err
	}
	writeJSONPath(w, path)
	w.WriteString(")")
	return nil
}

// writeJSONPath writes ", '$.a.b'", the path argument of path.
func writeJSONPath(w *strings.Builder, path []string) {
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	w.WriteString("'")
}

// WriteJSONObjectTest writes json_type(base, '$.a') = 'object', and
// json_type(base) = 'object' for an empty path. It implements
// dialect.JSONObjectTestWriter.
func (d *Dialect) WriteJSONObjectTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("json_type(")
	if err := writeBase(); err != nil {
		return err
	}
	if len(path) > 0 {
		writeJSONPath(w, path)
	}
	w.WriteString(") = 'object'")
	return nil
}

// WriteJSONDynMembership writes CASE json_type(base, '$.a') WHEN 'array'
// THEN EXISTS (SELECT 1 FROM json_each(X) WHERE value = 'q') WHEN 'object'
// THEN EXISTS (SELECT 1 FROM json_each(X) WHERE key = 'q') END, X
// json_extract(base, '$.a'), or base itself for an empty path. It
// implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONDynMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, coalesce, outerKey, _ bool) error {
	writeX := d.jsonValueWriter(w, writeBase, path)
	w.WriteString("CASE ")
	if err := writeJSONType(w, writeBase, path); err != nil {
		return err
	}
	w.WriteString(" WHEN 'array' THEN ")
	if outerKey {
		// COALESCE(..., FALSE) already.
		if err := d.WriteJSONOuterMembership(w, writeKey, writeX, false); err != nil {
			return err
		}
	} else if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
		return d.WriteNestedJSONArrayMembership(w, writeKey, writeX)
	}); err != nil {
		return err
	}
	w.WriteString(" WHEN 'object' THEN ")
	if err := writeJSONEachKey(w, writeX, writeKey, outerKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONMapKeyMembership writes CASE WHEN json_type(base, '$.a') =
// 'object' THEN EXISTS (SELECT 1 FROM json_each(X) WHERE key = 'q') END. It
// implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONMapKeyMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, outerKey, _ bool) error {
	w.WriteString("CASE WHEN ")
	if err := writeJSONType(w, writeBase, path); err != nil {
		return err
	}
	w.WriteString(" = 'object' THEN ")
	if err := writeJSONEachKey(w, d.jsonValueWriter(w, writeBase, path), writeKey, outerKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// jsonValueWriter returns the writer of the JSON value at path below base:
// json_extract(base, '$.a'), or base itself for an empty path.
func (d *Dialect) jsonValueWriter(w *strings.Builder, writeBase func() error, path []string) func() error {
	if len(path) == 0 {
		return writeBase
	}
	return func() error { return d.WriteJSONPathAccess(w, writeBase, path, false) }
}

// writeJSONType writes json_type(base, '$.a'), or json_type(base).
func writeJSONType(w *strings.Builder, writeBase func() error, path []string) error {
	w.WriteString("json_type(")
	if err := writeBase(); err != nil {
		return err
	}
	if len(path) > 0 {
		writeJSONPath(w, path)
	}
	w.WriteString(")")
	return nil
}

// writeJSONEachKey writes EXISTS (SELECT 1 FROM json_each(X) WHERE key = k),
// and where outer, COALESCE(k IN (SELECT key FROM json_each(X)), FALSE)
// (WriteJSONOuterMembership).
func writeJSONEachKey(w *strings.Builder, writeX, writeKey func() error, outer bool) error {
	if outer {
		return writeOuterMembership(w, writeKey, writeX, "key")
	}
	w.WriteString("EXISTS (SELECT 1 FROM json_each(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(") WHERE key = ")
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONOuterMembership writes COALESCE(v IN (SELECT value FROM
// json_each(X)), FALSE), and SELECT key where ofKeys: the value is evaluated
// outside the subquery, so a column it names, key or value, is not read as a
// column of json_each. It is false for a NULL value, as EXISTS (... WHERE
// value = v) is. It implements dialect.JSONOuterMembershipWriter.
func (d *Dialect) WriteJSONOuterMembership(w *strings.Builder, writeElem, writeX func() error, ofKeys bool) error {
	column := "value"
	if ofKeys {
		column = "key"
	}
	return writeOuterMembership(w, writeElem, writeX, column)
}

// writeOuterMembership writes COALESCE(v IN (SELECT column FROM
// json_each(X)), FALSE).
func writeOuterMembership(w *strings.Builder, writeElem, writeX func() error, column string) error {
	w.WriteString("COALESCE(")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN (SELECT " + column + " FROM json_each(")
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(")), FALSE)")
	return nil
}

// WriteJSONLoopElementMembership writes CASE alias.type WHEN 'array' THEN
// EXISTS (SELECT 1 FROM json_each(X) WHERE value = 'q') WHEN 'object' THEN
// EXISTS (SELECT 1 FROM json_each(X) WHERE key = 'q') END: json_each gives a
// string element as its text, and json_type(alias.value) would parse it. It
// implements dialect.JSONLoopElementMembershipWriter.
func (d *Dialect) WriteJSONLoopElementMembership(w *strings.Builder, alias string, writeX, writeKey func() error, coalesce, outerKey bool) error {
	w.WriteString("CASE ")
	w.WriteString(alias)
	w.WriteString(".type WHEN 'array' THEN ")
	if outerKey {
		if err := d.WriteJSONOuterMembership(w, writeKey, writeX, false); err != nil {
			return err
		}
	} else if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
		return d.WriteNestedJSONArrayMembership(w, writeKey, writeX)
	}); err != nil {
		return err
	}
	w.WriteString(" WHEN 'object' THEN ")
	if err := writeJSONEachKey(w, writeX, writeKey, outerKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONLoopElementObjectTest writes alias.type = 'object'. It implements
// dialect.JSONLoopElementTestWriter: json_each gives an element that is a
// string in value as its text, unquoted, and json_type(alias.value, '$.a')
// parses that text, so a string whose text is an object would read as one
// (conformance SPEC.md, "JSON key chains", has() on a loop element).
func (d *Dialect) WriteJSONLoopElementObjectTest(w *strings.Builder, alias string) error {
	w.WriteString(alias)
	w.WriteString(".type = 'object'")
	return nil
}

// WriteJSONListIndex writes json_extract(base, '$.a[n]'): the index is a step of the
// path, read as text (conformance SPEC.md, "JSON lists"). It implements
// dialect.JSONListIndexWriter.
func (d *Dialect) WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error {
	w.WriteString("json_extract(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	fmt.Fprintf(w, "[%d]')", index)
	return nil
}

// WriteJSONExistence writes a SQLite JSON key existence check.
func (d *Dialect) WriteJSONExistence(w *strings.Builder, _ bool, fieldName string, writeBase func() error) error {
	w.WriteString("json_type(")
	if err := writeBase(); err != nil {
		return err
	}
	escaped := escapeJSONFieldName(fieldName)
	w.WriteString(", '$.")
	w.WriteString(escaped)
	w.WriteString("') IS NOT NULL")
	return nil
}

// WriteJSONArrayElements writes SQLite JSON array expansion using json_each.
func (d *Dialect) WriteJSONArrayElements(w *strings.Builder, _ bool, _ bool, writeExpr func() error) error {
	w.WriteString("json_each(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONArrayLength writes json_array_length(expr) for SQLite. The length of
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

// WriteJSONExtractPath writes SQLite JSON path extraction.
func (d *Dialect) WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error {
	w.WriteString("json_type(")
	if err := writeRoot(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, pathSegments, escapeJSONFieldName)
	w.WriteString("') IS NOT NULL")
	return nil
}

// WriteJSONArrayMembership writes SQLite JSON array membership using
// EXISTS (SELECT 1 FROM json_each(arr) WHERE value = elem).
func (d *Dialect) WriteJSONArrayMembership(w *strings.Builder, _ string, writeElem func() error, writeArray func() error) error {
	w.WriteString("EXISTS (SELECT 1 FROM json_each(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(") WHERE value = ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNestedJSONArrayMembership writes SQLite nested JSON array membership using
// EXISTS (SELECT 1 FROM json_each(arr) WHERE value = elem).
func (d *Dialect) WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	w.WriteString("EXISTS (SELECT 1 FROM json_each(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(") WHERE value = ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Timestamps ---

// WriteDuration writes a SQLite duration as a string modifier, such as
// '+90 seconds' or '-1 hours'. SQLite has no millisecond or microsecond
// modifier ('+100 milliseconds' makes datetime() and julianday() return NULL),
// so a duration of a fraction of a second is a number of seconds with the
// fraction, written with the fewest digits: '+0.1 seconds', '-1.5 seconds'
// (conformance SPEC.md, "Durations").
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	switch unit {
	case "MILLISECOND":
		writeFractionalSeconds(w, value, 3)
		return
	case "MICROSECOND":
		writeFractionalSeconds(w, value, 6)
		return
	}
	// SQLite uses datetime modifiers like '+N seconds', '+N minutes', etc.
	fmt.Fprintf(w, "'%+d %s'", value, strings.ToLower(unit)+"s")
}

// DurationPrecision returns time.Millisecond: SQLite computes a time to the
// millisecond, so a duration that is not a whole number of them cannot be
// added exactly. It implements dialect.DurationPrecisionDialect.
func (d *Dialect) DurationPrecision() time.Duration { return time.Millisecond }

// writeFractionalSeconds writes the modifier of value units of 10^-digits
// seconds as a signed number of seconds with no trailing zeros in its
// fraction: 100 milliseconds is '+0.1 seconds'.
func writeFractionalSeconds(w *strings.Builder, value int64, digits int) {
	sign := byte('+')
	if value < 0 {
		sign = '-'
	}
	scale := int64(1)
	for range digits {
		scale *= 10
	}
	// Go's / and % truncate toward zero, so both parts have the sign of
	// value; a duration is far from the int64 limits, whose magnitude
	// could not be negated.
	whole, frac := value/scale, value%scale
	if whole < 0 {
		whole = -whole
	}
	if frac < 0 {
		frac = -frac
	}
	w.WriteByte('\'')
	w.WriteByte(sign)
	w.WriteString(strconv.FormatInt(whole, 10))
	if frac != 0 {
		fraction := strings.TrimRight(fmt.Sprintf("%0*d", digits, frac), "0")
		w.WriteByte('.')
		w.WriteString(fraction)
	}
	w.WriteString(" seconds'")
}

// WriteInterval writes a SQLite interval, which is a modifier of date(),
// datetime() or time() (see WriteIntervalArithmetic): a string such as
// '+2 days', the unit in lower case with an s.
//
// An unsigned integer literal follows '+'||: '+'||2||' days'. Any other
// quantity, a negative literal, an expression or a parameter, is written in
// parentheses with no sign of its own, (-2)||' days', as a modifier needs none:
// '+'||-2||' days' is '+-2 days', which date() rejects, and
// '+'||age - 19||' days' groups as ('+'||age) - (19||' days'), since || binds
// more tightly than -.
func (d *Dialect) WriteInterval(w *strings.Builder, writeValue func() error, unit string) error {
	start := w.Len()
	if err := writeValue(); err != nil {
		return err
	}
	all := w.String()
	quantity := all[start:]
	w.Reset()
	w.WriteString(all[:start])
	if isUnsignedInteger(quantity) {
		w.WriteString("'+'||")
		w.WriteString(quantity)
	} else {
		w.WriteString("(")
		w.WriteString(quantity)
		w.WriteString(")")
	}
	fmt.Fprintf(w, "||' %s'", strings.ToLower(unit)+"s")
	return nil
}

// isUnsignedInteger reports whether s is a non-empty run of decimal digits.
func isUnsignedInteger(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// WriteIntervalArithmetic writes a DATE, TIME, DATETIME or timestamp value
// plus or minus an interval, implementing dialect.IntervalArithmeticWriter.
// SQLite has no interval type: the interval is a modifier of date() for a
// date, time() for a time and datetime() for a datetime or a timestamp, and a
// subtraction takes the negated modifier.
func (d *Dialect) WriteIntervalArithmetic(w *strings.Builder, op, valueType string, writeValue, writeInterval func() error) error {
	switch valueType {
	case "DATE":
		w.WriteString("date(")
	case "TIME":
		w.WriteString("time(")
	default:
		return writeDateTimeArithmetic(w, op, valueType == "TIMESTAMP", writeValue, writeInterval)
	}
	if err := writeValue(); err != nil {
		return err
	}
	w.WriteString(", ")
	start := w.Len()
	if err := writeInterval(); err != nil {
		return err
	}
	if op == "-" {
		negateModifier(w, start)
	}
	w.WriteString(")")
	return nil
}

// WriteExtract writes a SQLite strftime extraction expression.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	// SQLite has no time zone data: strftime can shift by a fixed offset or to
	// the machine's local time, but not to a named zone. Extracting without the
	// conversion would return the UTC value as if it were the answer.
	if writeTZ != nil {
		return fmt.Errorf("%w: time zone conversion in date extraction", dialect.ErrUnsupportedFeature)
	}
	if part == "MILLISECONDS" {
		// %f is the seconds with the fraction, "SS.SSS". The milliseconds
		// within the second are the three digits after the point.
		w.WriteString("CAST(substr(strftime('%f', ")
		if err := writeExpr(); err != nil {
			return err
		}
		w.WriteString("), 4) AS INTEGER)")
		return nil
	}
	format := sqliteExtractFormat(part)
	w.WriteString("CAST(strftime('")
	w.WriteString(format)
	w.WriteString("', ")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(") AS INTEGER)")
	return nil
}

// WriteTimestampArithmetic writes SQLite timestamp arithmetic as
// strftime('%Y-%m-%d %H:%M:%f', x, m), which keeps a fraction of a second (see
// writeDateTimeArithmetic).
//
// SQLite has no interval type: a duration is a datetime() modifier such as
// '+1 hours', and subtracting one means writing the modifier with the opposite
// sign. Prefixing the modifier with another sign does not work, because
// '-+1 hours' is not a valid modifier and makes datetime() return NULL.
func (d *Dialect) WriteTimestampArithmetic(w *strings.Builder, op string, writeTS, writeDur func() error) error {
	return writeDateTimeArithmetic(w, op, true, writeTS, writeDur)
}

// negateModifier negates the datetime() modifier that begins at offset start
// in w. Modifiers are written by WriteDuration and WriteInterval. One that
// opens with a quote followed by an explicit sign has the sign flipped:
// '+'||1||' months' becomes '-'||1||' months'. One whose quantity is in
// parentheses, (-2)||' days', has the quantity negated, -(-2)||' days', as
// flipping a sign in front of it would give '--2 days'.
func negateModifier(w *strings.Builder, start int) {
	all := w.String()
	modifier := all[start:]
	var flipped string
	switch {
	case strings.HasPrefix(modifier, "'+"):
		flipped = "'-" + modifier[2:]
	case strings.HasPrefix(modifier, "'-"):
		flipped = "'+" + modifier[2:]
	case strings.HasPrefix(modifier, "("):
		flipped = "-" + modifier
	default:
		return
	}
	w.Reset()
	w.WriteString(all[:start])
	w.WriteString(flipped)
}

// --- String Functions ---

// WriteContains writes INSTR(haystack, needle) > 0 for SQLite.
func (d *Dialect) WriteContains(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("INSTR(")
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

// WriteSplit returns an error as SQLite does not have a native string split.
func (d *Dialect) WriteSplit(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: string split", dialect.ErrUnsupportedFeature)
}

// WriteSplitWithLimit returns an error as SQLite does not have a native string split.
func (d *Dialect) WriteSplitWithLimit(_ *strings.Builder, _, _ func() error, _ int64) error {
	return fmt.Errorf("%w: string split with limit", dialect.ErrUnsupportedFeature)
}

// WriteJoin returns an error as SQLite does not have a native array join.
func (d *Dialect) WriteJoin(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: array join", dialect.ErrUnsupportedFeature)
}

// --- Comprehensions ---

// WriteUnnest writes SQLite json_each for array unnesting.
func (d *Dialect) WriteUnnest(w *strings.Builder, writeSource func() error) error {
	w.WriteString("json_each(")
	if err := writeSource(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteArraySubqueryOpen writes (SELECT json_group_array( for SQLite array subqueries.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("(SELECT json_group_array(")
}

// WriteArraySubqueryExprClose closes the json_group_array aggregate function for SQLite.
func (d *Dialect) WriteArraySubqueryExprClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Struct ---

// WriteStructOpen writes the SQLite struct literal opening.
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("json_object(")
}

// WriteStructClose writes the SQLite struct literal closing.
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns 0 as SQLite has no hard identifier length limit.
func (d *Dialect) MaxIdentifierLength() int {
	return 0
}

// ValidateFieldName validates a field name against SQLite naming rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ReservedKeywords returns the set of reserved SQL keywords for SQLite.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex returns an error as SQLite does not natively support regex.
func (d *Dialect) ConvertRegex(_ string) (string, bool, error) {
	return "", false, fmt.Errorf("%w: regex matching", dialect.ErrUnsupportedFeature)
}

// SupportsRegex returns false as SQLite does not natively support regex.
func (d *Dialect) SupportsRegex() bool { return false }

// --- Capabilities ---

// SupportsNativeArrays returns false as SQLite uses JSON arrays.
func (d *Dialect) SupportsNativeArrays() bool { return false }

// SupportsJSONB returns false as SQLite has a single JSON type.
func (d *Dialect) SupportsJSONB() bool { return false }

// SupportsIndexAnalysis returns true as SQLite index analysis is supported.
func (d *Dialect) SupportsIndexAnalysis() bool { return true }

// SupportsSubqueryExpressions returns true: subqueries may be used as values.
func (d *Dialect) SupportsSubqueryExpressions() bool { return true }

// WriteBooleanFieldPredicate writes the boolean column unchanged: it is a
// valid predicate on its own.
func (d *Dialect) WriteBooleanFieldPredicate(_ *strings.Builder, writeField func() error) error {
	return writeField()
}

// --- Internal helpers ---

// escapeJSONFieldName escapes special characters in JSON field names for SQLite.
func escapeJSONFieldName(fieldName string) string {
	return strings.ReplaceAll(fieldName, "'", "''")
}

// sqliteExtractFormat maps SQL EXTRACT parts to SQLite strftime format strings.
func sqliteExtractFormat(part string) string {
	switch part {
	case "YEAR":
		return "%Y"
	case "MONTH":
		return "%m"
	case "DAY":
		return "%d"
	case "HOUR":
		return "%H"
	case "MINUTE":
		return "%M"
	case "SECOND":
		return "%S"
	case "DOY":
		return "%j"
	case "DOW":
		return "%w"
	case "MILLISECONDS":
		return "%f"
	default:
		return "%Y"
	}
}

// WriteIterVarRef writes a reference to a comprehension's iteration variable.
//
// json_each is a table-valued function, so the alias names a row of key,
// value, type, atom, id, parent, fullkey and path — not the element. A
// comparison against the array's element wants the value column, and writing
// the bare alias produces "no such column: a" at query time from SQL the
// converter reported as a success.
//
// Unconditional, because both of this dialect's comprehension sources are
// json_each: WriteUnnest and WriteJSONArrayElements write the same function,
// so every iteration variable here names one of its rows.
func (d *Dialect) WriteIterVarRef(w *strings.Builder, alias string) error {
	w.WriteString(alias)
	w.WriteString(".value")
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

// WriteListConcat returns dialect.ErrUnsupportedFeature. It implements
// dialect.ListConcatWriter. A list is JSON text on SQLite, which has no
// function that joins two JSON arrays, and || joins their text:
// json_array(1) || json_array(2, 3) is [1][2,3], which is not JSON.
func (d *Dialect) WriteListConcat(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: list concatenation, as SQLite has no function that joins two JSON arrays", dialect.ErrUnsupportedFeature)
}

// WriteStringPosition writes INSTR(haystack, needle). It implements
// dialect.StringPositionWriter: SQLite has no POSITION(needle IN haystack).
func (d *Dialect) WriteStringPosition(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("INSTR(")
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

// WriteStringReverse returns dialect.ErrUnsupportedFeature. It implements
// dialect.StringReverseWriter: SQLite has no REVERSE function.
func (d *Dialect) WriteStringReverse(_ *strings.Builder, _ func() error) error {
	return fmt.Errorf("%w: string reversal, as SQLite has no REVERSE function", dialect.ErrUnsupportedFeature)
}

// WriteJSONIndexNullTest writes json_type(base, '$.a[n]') = 'null'. It
// implements dialect.JSONIndexNullTestWriter.
func (d *Dialect) WriteJSONIndexNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string, index int64) error {
	w.WriteString("json_type(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	fmt.Fprintf(w, "[%d]') = 'null'", index)
	return nil
}

// WriteJSONNullTestOf writes json_type(<json>) = 'null'. It implements
// dialect.JSONNullTestOfWriter.
func (d *Dialect) WriteJSONNullTestOf(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("json_type(")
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

// WriteJSONNullTest writes json_type(base, '$.a.b') = 'null', the path as
// one argument, as the value is read (WriteJSONPathAccess). It implements
// dialect.JSONNullTestWriter. json_extract gives SQL NULL for a JSON null and
// for a missing key alike; json_type is 'null' for the one and NULL for the
// other (conformance SPEC.md, "Missing keys and JSON null").
func (d *Dialect) WriteJSONNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	if len(path) == 0 {
		return fmt.Errorf("%w: a JSON null test needs a path", dialect.ErrUnsupportedFeature)
	}
	w.WriteString("json_type(")
	if err := writeBase(); err != nil {
		return err
	}
	writeJSONPath(w, path)
	w.WriteString(") = 'null'")
	return nil
}

// WriteTimeFromString writes TIME(s), the text of the time: SQLite has no TIME
// type, and CAST(s AS TIME) is a number there. It implements
// dialect.TimeFromStringWriter.
func (d *Dialect) WriteTimeFromString(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("TIME(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNullSafeComparison writes x IS v, or with negate x IS NOT v: SQLite's
// IS and IS NOT compare a NULL as a value. It implements
// dialect.NullSafeComparisonWriter.
func (d *Dialect) WriteNullSafeComparison(w *strings.Builder, negate bool, writeLHS, writeRHS func() error) error {
	if err := writeLHS(); err != nil {
		return err
	}
	if negate {
		w.WriteString(" IS NOT ")
	} else {
		w.WriteString(" IS ")
	}
	return writeRHS()
}

// WriteListLength writes json_array_length(expr), the length of a list column, which is
// NULL for a NULL list. It implements dialect.ListLengthWriter.
func (d *Dialect) WriteListLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("json_array_length(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONUintType fails: json_extract gives a REAL above 2^63 - 1 (conformance SPEC.md, "JSON uints"). It
// implements dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(_ *strings.Builder) error {
	return fmt.Errorf("%w: a JSON uint, as json_extract gives a REAL above 2^63 - 1", dialect.ErrUnsupportedFeature)
}

// UintDivision fails, as a JSON uint does. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) {
	return "", false, fmt.Errorf("%w: a JSON uint, as json_extract gives a REAL above 2^63 - 1", dialect.ErrUnsupportedFeature)
}

// DurationsAreValues returns false: a comparison of two durations and the
// difference of two timestamps are not converted. SQLite would compare the modifiers as text, and '+10 seconds' >
// '+9 seconds' is false. (conformance SPEC.md,
// "Durations outside timestamp arithmetic"). It implements
// dialect.DurationValuesDialect.
func (d *Dialect) DurationsAreValues() bool { return false }

// ModuloOperator returns %: SQLite's MOD() is a REAL, which reads its
// operands as doubles, so the remainder of an int above 2^53 is wrong
// (MOD(9007199254741025, 4) is 0.0); % takes two INTEGERs and has the sign
// of the dividend, as CEL's % does (conformance SPEC.md, "Integer
// division"). It implements dialect.ModuloOperatorDialect.
func (d *Dialect) ModuloOperator() string { return "%" }
