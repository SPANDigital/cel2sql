// Package spark implements the Apache Spark SQL dialect for cel2sql.
package spark

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

var (
	_ dialect.JSONNullTestWriter               = (*Dialect)(nil)
	_ dialect.JSONPathAccessWriter             = (*Dialect)(nil)
	_ dialect.JSONValueNullTestWriter          = (*Dialect)(nil)
	_ dialect.JSONListMembershipNullPropagator = (*Dialect)(nil)
	_ dialect.HigherOrderComprehensionWriter   = (*Dialect)(nil)
	_ dialect.ListLengthWriter                 = (*Dialect)(nil)
)

// Dialect implements dialect.Dialect for Apache Spark SQL.
type Dialect struct{}

// New creates a new Spark SQL dialect.
func New() *Dialect {
	return &Dialect{}
}

func init() {
	dialect.Register(dialect.Spark, func() dialect.Dialect { return New() })
}

// Ensure Dialect implements dialect.Dialect at compile time.
var _ dialect.Dialect = (*Dialect)(nil)

// Spark writes its own regex match against a pattern expression.
var _ dialect.RegexMatchExprWriter = (*Dialect)(nil)

// Spark writes the length of a split without COALESCE.
var _ dialect.SplitLengthWriter = (*Dialect)(nil)

// Spark's split reads its delimiter as a Java regular expression.
var _ dialect.SplitDelimiterQuoter = (*Dialect)(nil)

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.Spark }

// --- Literals ---

// WriteStringLiteral writes a Spark SQL string literal with backslash escaping.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	w.WriteString("'")
	w.WriteString(escapeStringLiteral(value))
	w.WriteString("'")
}

// escapeStringLiteral escapes a value for use inside a single-quoted Spark SQL
// string literal.
//
// Spark SQL treats a backslash inside a quoted string as an escape character unless
// spark.sql.parser.escapedStringLiterals is set, which it is not by default.
// The quote is written with a backslash and not by doubling it, because before
// Spark 4.1 two adjacent quotes end one literal and begin another.
// A value ending in a backslash would otherwise swallow the quote that follows
// it and let the rest of the value run on as SQL, so backslashes are doubled
// before the quote itself is escaped.
func escapeStringLiteral(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", `\'`)
	return escaped
}

// WriteBytesLiteral writes a Spark SQL byte literal as X'HEX'.
func (d *Dialect) WriteBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("X'")
	for _, b := range value {
		fmt.Fprintf(w, "%02X", b)
	}
	w.WriteString("'")
	return nil
}

// WriteParamPlaceholder writes a Spark SQL positional parameter (?).
// The paramIndex argument is intentionally unused: Spark JDBC uses
// positional ? placeholders, so the converter relies on parameter order.
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, _ int) {
	w.WriteString("?")
}

// --- Operators ---

// WriteStringConcat writes Spark string concatenation using the concat() function.
// concat() works in all Spark versions; the || operator was added in 3.0+.
func (d *Dialect) WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	w.WriteString("concat(")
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

// WriteRegexMatch writes a Spark SQL regex match using RLIKE.
// Spark regex uses Java pattern syntax; (?i) inline flag is supported,
// so caseInsensitive is folded into the pattern by ConvertRegex.
func (d *Dialect) WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, _ bool) error {
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(" RLIKE ")
	d.WriteStringLiteral(w, pattern)
	return nil
}

// WriteRegexMatchExpr writes target RLIKE pattern for a pattern that is not
// a literal. It implements dialect.RegexMatchExprWriter; ~ is not a regex
// operator in Spark SQL.
func (d *Dialect) WriteRegexMatchExpr(w *strings.Builder, writeTarget, writePattern func() error) error {
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(" RLIKE ")
	return writePattern()
}

// WriteLikeEscape writes the Spark SQL LIKE escape clause.
func (d *Dialect) WriteLikeEscape(w *strings.Builder) {
	w.WriteString(" ESCAPE '\\\\'")
}

// WriteArrayMembership writes a Spark array membership test using array_contains().
func (d *Dialect) WriteArrayMembership(w *strings.Builder, writeElem, writeArray func() error) error {
	w.WriteString("array_contains(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Type Casting ---

// WriteCastToNumeric writes a Spark numeric coercion suffix.
// Spark does not support PostgreSQL-style `::TYPE` postfix casts, so we use the
// arithmetic coercion `+ 0` (same convention MySQL and SQLite use): `'5' + 0`
// evaluates as a number in Spark, ensuring JSON text extractions are compared
// numerically rather than lexicographically.
func (d *Dialect) WriteCastToNumeric(w *strings.Builder) {
	w.WriteString(" + 0")
}

// WriteTypeName writes a Spark SQL type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("BOOLEAN")
	case "bytes":
		w.WriteString("BINARY")
	case "double":
		w.WriteString("DOUBLE")
	case "int":
		w.WriteString("BIGINT")
	case "string":
		w.WriteString("STRING")
	case "uint":
		w.WriteString("BIGINT")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS <int type>) for Spark.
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

// WriteBoolToString writes CAST(expr AS <string type>) for Spark, which gives 'true' or 'false'.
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

// WriteStringLength writes LENGTH(expr) for Spark, which counts characters for a string value.
func (d *Dialect) WriteStringLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEpochExtract writes UNIX_TIMESTAMP(expr) for Spark.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("UNIX_TIMESTAMP(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampCast writes a Spark CAST to TIMESTAMP.
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS TIMESTAMP)")
	return nil
}

// --- Arrays ---

// WriteArrayLiteralOpen writes the Spark array literal opening (array().
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("array(")
}

// WriteArrayLiteralClose writes the Spark array literal closing.
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString(")")
}

// WriteArrayLength writes COALESCE(array_size(expr), 0) for Spark.
// array_size() is NULL for a NULL array whatever the settings, where size()
// is -1 with spark.sql.legacy.sizeOfNull (the Spark 3 default, and Spark 4
// without ANSI mode), which COALESCE would keep (conformance SPEC.md, "NULL
// list columns").
func (d *Dialect) WriteArrayLength(w *strings.Builder, dimension int, writeExpr func() error) error {
	if dimension > 1 {
		return fmt.Errorf("%w: spark dialect does not support multi-dimensional arrays (dimension=%d)", dialect.ErrUnsupportedFeature, dimension)
	}
	w.WriteString("COALESCE(array_size(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("), 0)")
	return nil
}

// WriteSplitLength writes array_size(expr) for Spark, implementing
// dialect.SplitLengthWriter: the length of a NULL split is NULL, where the
// COALESCE of WriteArrayLength would make it 0 and size() is -1 with
// spark.sql.legacy.sizeOfNull (conformance SPEC.md, "Splitting a string").
func (d *Dialect) WriteSplitLength(w *strings.Builder, writeSplit func() error) error {
	w.WriteString("array_size(")
	if err := writeSplit(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteListIndex writes a Spark list index, get(L, i): it counts from 0 and
// is NULL past the end with and without ANSI mode, where L[i] fails the whole
// query under ANSI mode (conformance SPEC.md "Computed list indexes"; Spark
// 3.4 or later).
func (d *Dialect) WriteListIndex(w *strings.Builder, writeArray, writeIndex func() error) error {
	w.WriteString("get(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeIndex(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteListIndexConst writes a constant Spark list index, get(L, n).
func (d *Dialect) WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error {
	w.WriteString("get(")
	if err := writeArray(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", %d)", index)
	return nil
}

// WriteEmptyTypedArray writes an empty Spark typed array.
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, typeName string) {
	w.WriteString("CAST(array() AS ARRAY<")
	w.WriteString(sparkTypeName(typeName))
	w.WriteString(">)")
}

// --- JSON ---

// WriteJSONFieldAccess writes Spark JSON field access using get_json_object.
// Spark's get_json_object always returns a string; the same function is used
// for both intermediate and final access (Spark has no JSON_QUERY equivalent).
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, _ bool) error {
	w.WriteString("get_json_object(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$.")
	w.WriteString(escapeJSONFieldName(fieldName))
	w.WriteString("')")
	return nil
}

// WriteJSONPathAccess writes get_json_object(base, '$.a.b'), a path of
// several fields as one path argument. It implements
// dialect.JSONPathAccessWriter. The nested
// get_json_object(get_json_object(base, '$.a'), '$.b') reads the text of a
// JSON string at a as JSON, where CEL cannot select a field of a string
// (conformance SPEC.md, "JSON lists").
func (d *Dialect) WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, _ bool) error {
	w.WriteString("get_json_object(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	w.WriteString("')")
	return nil
}

// WriteJSONListAsTypedList writes from_json(x, 'ARRAY<BIGINT>'), a JSON
// list of numbers as an array of its declared type (conformance SPEC.md,
// "JSON lists"). It implements dialect.TypedJSONListWriter.
func (d *Dialect) WriteJSONListAsTypedList(w *strings.Builder, _ bool, elemType string, writeJSON func() error) error {
	w.WriteString("from_json(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<")
	d.WriteTypeName(w, elemType)
	w.WriteString(">')")
	return nil
}

// WriteJSONListAsNativeList writes from_json(x, 'ARRAY<STRING>'), a list held in JSON made a native
// list of text before it is concatenated. It implements
// dialect.JSONListAsNativeListWriter.
func (d *Dialect) WriteJSONListAsNativeList(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("from_json(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<STRING>')")
	return nil
}

// WriteJSONListIndex writes get_json_object(base, '$.a[n]'): the index is a step of the
// path, read as text (conformance SPEC.md, "JSON lists"). It implements
// dialect.JSONListIndexWriter.
func (d *Dialect) WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error {
	w.WriteString("get_json_object(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(", '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	fmt.Fprintf(w, "[%d]')", index)
	return nil
}

// WriteJSONExistence writes a Spark JSON key existence check,
// array_contains(json_object_keys(x), 'k'). json_object_keys lists a key whose
// value is null, where get_json_object(x, '$.k') is NULL for it, and has() is
// true of such a key (conformance SPEC.md, "has() on BigQuery and Spark"). It
// is NULL when x is NULL or not an object.
func (d *Dialect) WriteJSONExistence(w *strings.Builder, _ bool, fieldName string, writeBase func() error) error {
	w.WriteString("array_contains(json_object_keys(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString("), ")
	d.WriteStringLiteral(w, fieldName)
	w.WriteString(")")
	return nil
}

// WriteJSONArrayElements writes Spark JSON array expansion as EXPLODE(from_json(...)).
// The converter uses this in `FROM <here> AS iter`, so the result must be a
// set-returning expression. EXPLODE turns the parsed array into a relation of
// element rows. Element type is fixed to STRING in v1; comparisons coerce via
// arithmetic context (see WriteCastToNumeric).
func (d *Dialect) WriteJSONArrayElements(w *strings.Builder, _, _ bool, writeExpr func() error) error {
	w.WriteString("EXPLODE(from_json(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<STRING>'))")
	return nil
}

// WriteJSONArrayLength writes array_size(from_json(expr, 'ARRAY<STRING>')) for
// Spark. It takes no COALESCE, which would make a missing list 0 (conformance
// SPEC.md, "Missing keys and JSON null"); array_size(NULL) is NULL whatever
// the settings, where size(NULL) is -1 with spark.sql.legacy.sizeOfNull.
func (d *Dialect) WriteJSONArrayLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("array_size(from_json(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<STRING>'))")
	return nil
}

// WriteJSONExtractPath writes the test that the last key of pathSegments is
// present in the object the keys before it reach (conformance SPEC.md,
// "has() on BigQuery and Spark"). One key is WriteJSONExistence's
// array_contains(json_object_keys(x), 'k'). A longer path reads the parent
// with from_json from the value at the root, with a schema that types each
// key before the last as a struct field and the parent as a map, and tests
// the map: map_contains_key(from_json(x, 'STRUCT<`a`: MAP<STRING,
// STRING>>').`a`, 'b'). After a list index the root is the element, read
// with get_json_object and parsed by itself, where it is an object holding
// the next key: CASE WHEN get_json_object(x, '$.rows[0].a') IS NOT NULL THEN
// map_contains_key(from_json(get_json_object(x, '$.rows[0]'), 'STRUCT<`a`:
// MAP<STRING, STRING>>').`a`, 'b') END; a key right after the index has no
// form. The test is NULL where the parent is not an object, is missing or the
// root is NULL, as CEL fails there; get_json_object of the parent, which
// gives a string without its quotes, read the string {"b":null} as an
// object.
func (d *Dialect) WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error {
	if len(pathSegments) == 0 {
		return errors.New("spark: JSON path existence check without a key")
	}
	parent, last := pathSegments[:len(pathSegments)-1], pathSegments[len(pathSegments)-1]
	if len(parent) == 0 {
		return d.WriteJSONExistence(w, false, last, writeRoot)
	}
	if _, ok := dialect.JSONPathIndexOf(last); ok {
		return errors.New("spark: JSON path existence check of a list index")
	}
	// After a list index the root is the element, read with
	// get_json_object of the path up to the last index and parsed by
	// itself, where the element is an object holding the next key:
	// CASE WHEN get_json_object(x, '$.rows[0].a') IS NOT NULL THEN
	// map_contains_key(from_json(get_json_object(x, '$.rows[0]'), ...)) END.
	lastIndex := -1
	for i, segment := range parent {
		if _, ok := dialect.JSONPathIndexOf(segment); ok {
			lastIndex = i
		}
	}
	if lastIndex < 0 {
		return writeFromJSONExistence(w, d, parent, last, writeRoot)
	}
	if lastIndex == len(parent)-1 {
		return fmt.Errorf("%w: has() of a key of a list element", dialect.ErrUnsupportedFeature)
	}
	readPath := func(path []string) func() error {
		return func() error {
			w.WriteString("get_json_object(")
			if err := writeRoot(); err != nil {
				return err
			}
			w.WriteString(", '$")
			dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
			w.WriteString("')")
			return nil
		}
	}
	w.WriteString("CASE WHEN ")
	if err := readPath(parent[:lastIndex+2])(); err != nil {
		return err
	}
	w.WriteString(" IS NOT NULL THEN ")
	if err := writeFromJSONExistence(w, d, parent[lastIndex+1:], last, readPath(parent[:lastIndex+1])); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONDynMembership writes CASE WHEN A IS NOT NULL THEN
// array_contains(A, 'q') ELSE map_contains_key(M, 'q') END, A and M the value
// read with from_json from the root of the path as ARRAY<STRING> and as
// MAP<STRING, STRING>, each NULL for any other value: from_json(x,
// 'STRUCT<`a`: ARRAY<STRING>>').`a`, and at the root itself from_json(x,
// 'ARRAY<STRING>'). After a list index the root is the element, read with
// get_json_object, under the test that the key after the index is present,
// as for has(); a value at a last list index, whose text get_json_object
// gives for a string element holding JSON as for a list, has no form
// (conformance SPEC.md, "JSON lists", Membership in a dyn value). It
// implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONDynMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, coalesce, _, nullableKey bool) error {
	return d.writeFromJSONMembership(w, writeBase, path, func(readAs func(string) func() error) error {
		readList, readMap := readAs("ARRAY<STRING>"), readAs("MAP<STRING, STRING>")
		w.WriteString("CASE WHEN ")
		if err := readList(); err != nil {
			return err
		}
		w.WriteString(" IS NOT NULL THEN ")
		if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
			return writeArrayContains(w, readList, writeKey)
		}); err != nil {
			return err
		}
		w.WriteString(" ELSE ")
		if err := writeMapContainsKeyOf(w, readMap, writeKey, nullableKey); err != nil {
			return err
		}
		w.WriteString(" END")
		return nil
	})
}

// WriteJSONMapKeyMembership writes map_contains_key(M, 'q'), M the value read
// as WriteJSONDynMembership reads it, NULL where it is not an object. It
// implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONMapKeyMembership(w *strings.Builder, _ bool, writeBase func() error, path []string, writeKey func() error, _, nullableKey bool) error {
	return d.writeFromJSONMembership(w, writeBase, path, func(readAs func(string) func() error) error {
		return writeMapContainsKeyOf(w, readAs("MAP<STRING, STRING>"), writeKey, nullableKey)
	})
}

// JSONMapKeyMembershipIsCall reports true: WriteJSONMapKeyMembership writes
// map_contains_key(...). It implements dialect.JSONMapKeyMembershipCall.
func (d *Dialect) JSONMapKeyMembershipIsCall() bool { return true }

// writeFromJSONMembership calls write with readAs, which returns the writer
// of the value at path read with from_json as the type it is given, from the
// root of the path or, after a list index, from the element, under the test
// of the key after the index.
func (d *Dialect) writeFromJSONMembership(w *strings.Builder, writeBase func() error, path []string, write func(readAs func(string) func() error) error) error {
	lastIndex := -1
	for i, segment := range path {
		if _, ok := dialect.JSONPathIndexOf(segment); ok {
			lastIndex = i
		}
	}
	if lastIndex == len(path)-1 && lastIndex >= 0 {
		return fmt.Errorf("%w: membership in a JSON value at a list index", dialect.ErrUnsupportedFeature)
	}
	root, keys := writeBase, path
	if lastIndex >= 0 {
		readPath := func(p []string) func() error {
			return func() error {
				w.WriteString("get_json_object(")
				if err := writeBase(); err != nil {
					return err
				}
				w.WriteString(", '$")
				dialect.WriteJSONPathString(w, p, escapeJSONFieldName)
				w.WriteString("')")
				return nil
			}
		}
		root, keys = readPath(path[:lastIndex+1]), path[lastIndex+1:]
		w.WriteString("CASE WHEN ")
		if err := readPath(path[:lastIndex+2])(); err != nil {
			return err
		}
		w.WriteString(" IS NOT NULL THEN ")
		defer w.WriteString(" END")
	}
	for _, key := range keys {
		if !dialect.IsJSONPathKey(key) {
			return fmt.Errorf("%w: spark: JSON key %q in a from_json schema must be a plain name", dialect.ErrInvalidJSONPathKey, key)
		}
	}
	readAs := func(typ string) func() error {
		return func() error { return writeFromJSONAs(w, root, keys, typ) }
	}
	return write(readAs)
}

// writeFromJSONAs writes from_json(root, 'STRUCT<`a`: ... typ>').`a`..., and
// from_json(root, 'typ') for no keys; the keys are plain names.
func writeFromJSONAs(w *strings.Builder, writeRoot func() error, keys []string, typ string) error {
	schema := typ
	for i := len(keys) - 1; i >= 0; i-- {
		schema = "STRUCT<`" + keys[i] + "`: " + schema + ">"
	}
	w.WriteString("from_json(")
	if err := writeRoot(); err != nil {
		return err
	}
	w.WriteString(", '")
	w.WriteString(schema)
	w.WriteString("'")
	if len(keys) > 0 {
		writeCorruptRecordOption(w, keys[0])
	}
	w.WriteString(")")
	for _, key := range keys {
		w.WriteString(".`")
		w.WriteString(key)
		w.WriteString("`")
	}
	return nil
}

// writeArrayContains writes array_contains(A, key).
func writeArrayContains(w *strings.Builder, writeA, writeKey func() error) error {
	w.WriteString("array_contains(")
	if err := writeA(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// writeMapContainsKeyOf writes map_contains_key(M, k) and, where nullableKey,
// COALESCE(map_contains_key(M, k), CASE WHEN M IS NOT NULL THEN FALSE END):
// a NULL key, a NULL column, is in no map, while M stays NULL where the
// value is not an object.
func writeMapContainsKeyOf(w *strings.Builder, writeM, writeKey func() error, nullableKey bool) error {
	if nullableKey {
		w.WriteString("COALESCE(")
		if err := writeMapContainsKeyOf(w, writeM, writeKey, false); err != nil {
			return err
		}
		w.WriteString(", CASE WHEN ")
		if err := writeM(); err != nil {
			return err
		}
		w.WriteString(" IS NOT NULL THEN FALSE END)")
		return nil
	}
	w.WriteString("map_contains_key(")
	if err := writeM(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// corruptRecordField is the default of spark.sql.columnNameOfCorruptRecord.
const corruptRecordField = "_corrupt_record"

// writeCorruptRecordOption writes the third argument of a from_json whose
// struct schema's outermost field is named first, where that name is
// _corrupt_record: , map('columnNameOfCorruptRecord', '-'). from_json takes
// such a field for the column of corrupt records, and refuses the schema
// unless it is a nullable STRING; the option names that column -, which is
// no key (conformance SPEC.md, "has() on BigQuery and Spark",
// _corrupt_record). A field of that name deeper in the schema takes none.
func writeCorruptRecordOption(w *strings.Builder, first string) {
	if first == corruptRecordField {
		w.WriteString(", map('columnNameOfCorruptRecord', '-')")
	}
}

// WriteJSONLoopElementObjectTest returns dialect.ErrUnsupportedFeature. It
// implements dialect.JSONLoopElementTestWriter. The elements of a JSON list
// are read through from_json(..., 'ARRAY<STRING>'), which gives an element
// that is a string holding JSON text as that text, as it gives an object, so
// has() of a key of the element cannot tell them apart, where CEL fails on
// the string (conformance SPEC.md, "has() on BigQuery and Spark").
func (d *Dialect) WriteJSONLoopElementObjectTest(_ *strings.Builder, _ string) error {
	return fmt.Errorf("%w: has() of a key of the element of a comprehension over a JSON list", dialect.ErrUnsupportedFeature)
}

// WriteJSONLoopElementMembership returns dialect.ErrUnsupportedFeature. It
// implements dialect.JSONLoopElementMembershipWriter: the elements of a JSON
// list are read as ARRAY<STRING>, which gives a string holding JSON text as
// it gives an array or an object, so membership in the element cannot tell
// them apart, where CEL fails on the string.
func (d *Dialect) WriteJSONLoopElementMembership(_ *strings.Builder, _ string, _, _ func() error, _, _ bool) error {
	return fmt.Errorf("%w: membership in the element of a comprehension over a JSON list", dialect.ErrUnsupportedFeature)
}

// writeFromJSONExistence writes map_contains_key(from_json(root, '<schema>')
// .`a`..., 'last'), parent the keys from root to the object tested, none of
// them a list index.
func writeFromJSONExistence(w *strings.Builder, d *Dialect, parent []string, last string, writeRoot func() error) error {
	// Each key before the last is written inside a backquoted name, in the
	// schema string and in the field access, where it has no escape here:
	// only a plain name may stand there. The last key is a string literal.
	for _, segment := range parent {
		if !dialect.IsJSONPathKey(segment) {
			return fmt.Errorf("%w: spark: JSON key %q in a has() path must be a plain name", dialect.ErrInvalidJSONPathKey, segment)
		}
	}
	schema := "MAP<STRING, STRING>"
	for i := len(parent) - 1; i >= 0; i-- {
		schema = "STRUCT<`" + parent[i] + "`: " + schema + ">"
	}
	w.WriteString("map_contains_key(from_json(")
	if err := writeRoot(); err != nil {
		return err
	}
	w.WriteString(", '")
	w.WriteString(schema)
	w.WriteString("'")
	writeCorruptRecordOption(w, parent[0])
	w.WriteString(")")
	for _, segment := range parent {
		w.WriteString(".`")
		w.WriteString(segment)
		w.WriteString("`")
	}
	w.WriteString(", ")
	d.WriteStringLiteral(w, last)
	w.WriteString(")")
	return nil
}

// WriteJSONArrayMembership writes Spark JSON array membership using
// array_contains(from_json(arr, 'ARRAY<STRING>'), elem). The dialect owns the
// full boolean predicate, parsing the JSON array and testing for the element.
func (d *Dialect) WriteJSONArrayMembership(w *strings.Builder, _ string, writeElem func() error, writeArray func() error) error {
	w.WriteString("array_contains(from_json(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<STRING>'), ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteNestedJSONArrayMembership writes Spark nested JSON array membership using
// array_contains(from_json(arr, 'ARRAY<STRING>'), elem).
func (d *Dialect) WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	w.WriteString("array_contains(from_json(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<STRING>'), ")
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// --- Timestamps ---

// WriteDuration writes a Spark INTERVAL literal.
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	fmt.Fprintf(w, "INTERVAL %d %s", value, unit)
}

// WriteInterval writes a Spark interval from a quantity and a unit.
//
// A Spark interval literal takes a number, signed or not, and nothing else
// (Spark SQL reference, literals): an integer literal is written as
// INTERVAL n UNIT, and any other quantity, a parameter included, multiplies an
// interval of one unit, (expr) * INTERVAL 1 UNIT, which ANSI intervals allow
// (Spark 3.2 and later).
func (d *Dialect) WriteInterval(w *strings.Builder, writeValue func() error, unit string) error {
	start := w.Len()
	if err := writeValue(); err != nil {
		return err
	}
	all := w.String()
	quantity := all[start:]
	w.Reset()
	w.WriteString(all[:start])
	if isIntegerLiteral(quantity) {
		fmt.Fprintf(w, "INTERVAL %s %s", quantity, unit)
	} else {
		fmt.Fprintf(w, "(%s) * INTERVAL 1 %s", quantity, unit)
	}
	return nil
}

// isIntegerLiteral reports whether s is an integer literal, with or without a
// leading minus sign.
func isIntegerLiteral(s string) bool {
	digits := strings.TrimPrefix(s, "-")
	if digits == "" {
		return false
	}
	for _, r := range digits {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// WriteExtract writes a Spark EXTRACT expression.
// Spark dayofweek() returns 1=Sunday..7=Saturday; CEL convention is 0=Sunday..6=Saturday.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	// Spark's EXTRACT has no millisecond field: the documented fields end at
	// SECOND. Until a form has been run on Spark, the accessor is rejected
	// rather than written as SQL that Spark does not accept.
	if part == "MILLISECONDS" {
		return fmt.Errorf("%w: getMilliseconds", dialect.ErrUnsupportedFeature)
	}
	isDOW := part == "DOW"
	if isDOW {
		w.WriteString("(dayofweek(")
		if err := writeLocalTime(w, writeExpr, writeTZ); err != nil {
			return err
		}
		w.WriteString(") - 1)")
		return nil
	}
	if part == "SECOND" {
		// Spark's EXTRACT(SECOND ...) keeps the fraction of a second;
		// second() is the whole second, which is what CEL's getSeconds() is.
		// second(...) is one term, so it is never parenthesized in arithmetic.
		w.WriteString("second(")
	} else {
		w.WriteString("EXTRACT(")
		w.WriteString(part)
		w.WriteString(" FROM ")
	}
	if err := writeLocalTime(w, writeExpr, writeTZ); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// writeLocalTime writes the timestamp an accessor reads: the value itself, or
// with a zone its local time there, from_utc_timestamp(x, zone). Spark has no
// AT TIME ZONE; from_utc_timestamp reads x in the session time zone, which
// the conformance suite requires to be UTC (SPEC.md "Timestamp accessors").
func writeLocalTime(w *strings.Builder, writeExpr, writeTZ func() error) error {
	if writeTZ == nil {
		return writeExpr()
	}
	w.WriteString("from_utc_timestamp(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeTZ(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteDurationAccessor writes unix_micros(timestamp_micros(0) + d) div n:
// Spark has no length of a day-time interval, and the epoch moved by d is
// its length in microseconds in any session time zone (conformance SPEC.md,
// "Duration accessors"). It implements dialect.DurationAccessorWriter.
func (d *Dialect) WriteDurationAccessor(w *strings.Builder, unit string, writeDuration func(operand bool) error) error {
	w.WriteString("unix_micros(timestamp_micros(0) + ")
	if err := writeDuration(true); err != nil {
		return err
	}
	fmt.Fprintf(w, ") div %d", dialect.DurationAccessorMicros(unit))
	return nil
}

// WriteJSONUintType writes DECIMAL(20, 0), which holds every uint and
// compares and takes MOD() exactly (conformance SPEC.md, "JSON uints"). It
// implements dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(w *strings.Builder) error {
	w.WriteString("DECIMAL(20, 0)")
	return nil
}

// UintDivision fails: Spark's div of a DECIMAL is a BIGINT, which wraps
// around above 2^63 - 1 with and without ANSI mode. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) {
	return "", false, fmt.Errorf("%w: division of a JSON uint, as Spark's div of a DECIMAL wraps around above 2^63 - 1", dialect.ErrUnsupportedFeature)
}

// WriteTimestampArithmetic writes Spark timestamp arithmetic.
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

// WriteContains writes Spark string contains using LOCATE() > 0.
// LOCATE(substr, str) returns 1-based position or 0 when not found.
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

// WriteSplit writes Spark string split using split().
func (d *Dialect) WriteSplit(w *strings.Builder, writeStr, writeDelim func() error) error {
	w.WriteString("split(")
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

// QuoteSplitDelimiter returns delimiter as a Java regular expression that
// matches it as text: a backslash before each of \^$.|?*+()[]{}. Spark's
// split takes a regular expression, where CEL's delimiter is a plain string:
// split('bob@example.com', '.') splits at every character (conformance
// SPEC.md, "Splitting a string"). It implements dialect.SplitDelimiterQuoter.
func (d *Dialect) QuoteSplitDelimiter(delimiter string) string {
	var b strings.Builder
	b.Grow(len(delimiter))
	for _, r := range delimiter {
		if strings.ContainsRune(`\^$.|?*+()[]{}`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WriteSplitWithLimit writes Spark string split with limit (3-arg split, Spark 3.x+).
func (d *Dialect) WriteSplitWithLimit(w *strings.Builder, writeStr, writeDelim func() error, limit int64) error {
	w.WriteString("split(")
	if err := writeStr(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeDelim(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", %d)", limit)
	return nil
}

// WriteJoin writes Spark array join using array_join().
func (d *Dialect) WriteJoin(w *strings.Builder, writeArray, writeDelim func() error) error {
	w.WriteString("array_join(")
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

// WriteUnnest writes Spark explode-style unnesting via lateral view replacement.
// Note: cel2sql wraps this in an ARRAY-building subquery; Spark uses array
// higher-order functions (transform/filter/exists/forall) which don't need UNNEST.
// For the SELECT FROM UNNEST() pattern Spark requires a lateral view. We emit
// EXPLODE() and rely on the converter's subquery scaffolding.
func (d *Dialect) WriteUnnest(w *strings.Builder, writeSource func() error) error {
	w.WriteString("EXPLODE(")
	if err := writeSource(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteArraySubqueryOpen writes the Spark array-building subquery prefix.
// Spark has no ARRAY(SELECT ...) constructor; collect_list() inside a subquery
// is the closest equivalent.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("(SELECT collect_list(")
}

// WriteArraySubqueryExprClose closes the collect_list() argument list.
func (d *Dialect) WriteArraySubqueryExprClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Struct ---

// WriteStructOpen writes the Spark struct literal opening using struct().
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("struct(")
}

// WriteStructClose writes the Spark struct literal closing.
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns 0: Spark has no limit on the length of an
// identifier (3.5.3 and 4.3.0 accept names of 1,000 characters; conformance
// SPEC.md, "JSON lists"). Before v4.25.0 it returned 128.
func (d *Dialect) MaxIdentifierLength() int {
	return 0
}

// ValidateFieldName validates a field name against Spark naming rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ReservedKeywords returns the set of reserved SQL keywords for Spark.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex converts an RE2 regex pattern to Spark/Java regex format.
// Spark uses java.util.regex.Pattern, which is largely a superset of RE2 for
// the safe patterns cel2sql accepts.
func (d *Dialect) ConvertRegex(re2Pattern string) (string, bool, error) {
	return convertRE2ToSpark(re2Pattern)
}

// SupportsRegex returns true as Spark supports regex via RLIKE.
func (d *Dialect) SupportsRegex() bool { return true }

// --- Capabilities ---

// SupportsNativeArrays returns true as Spark has native ARRAY<T> types.
func (d *Dialect) SupportsNativeArrays() bool { return true }

// SupportsJSONB returns false as Spark has no separate JSONB type.
func (d *Dialect) SupportsJSONB() bool { return false }

// SupportsIndexAnalysis returns false. Spark indexing is highly storage-layer-specific
// (Delta Z-order vs Iceberg sort vs plain Parquet) and out of scope for v1.
func (d *Dialect) SupportsIndexAnalysis() bool { return false }

// SupportsSubqueryExpressions returns true: subqueries may be used as values.
func (d *Dialect) SupportsSubqueryExpressions() bool { return true }

// WriteBooleanFieldPredicate writes the boolean column unchanged: it is a
// valid predicate on its own.
func (d *Dialect) WriteBooleanFieldPredicate(_ *strings.Builder, writeField func() error) error {
	return writeField()
}

// --- Internal helpers ---

// escapeJSONFieldName escapes single quotes in JSON field names for Spark.
func escapeJSONFieldName(fieldName string) string {
	return escapeStringLiteral(fieldName)
}

// sparkTypeName converts a CEL/common type name to a Spark type name.
func sparkTypeName(typeName string) string {
	switch strings.ToLower(typeName) {
	case "text", "string", "varchar", "char":
		return "STRING"
	case "int", "integer", "bigint", "int64", "long":
		return "BIGINT"
	case "double", "float", "real", "float64":
		return "DOUBLE"
	case "boolean", "bool":
		return "BOOLEAN"
	case "bytes", "bytea", "blob", "binary":
		return "BINARY"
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

// WriteHigherOrderFunction writes exists(L, x -> p), forall(L, x -> p),
// filter(L, x -> p) or transform(L, x -> e). It implements
// dialect.HigherOrderComprehensionWriter: a subquery over EXPLODE does not run
// on Spark (conformance SPEC.md, "Comprehensions on Spark").
func (d *Dialect) WriteHigherOrderFunction(w *strings.Builder, fn dialect.HigherOrderFunction, writeList func() error, iterVar string, writeBody func() error) error {
	switch fn {
	case dialect.HigherOrderExists:
		w.WriteString("exists(")
	case dialect.HigherOrderForall:
		w.WriteString("forall(")
	case dialect.HigherOrderFilter:
		w.WriteString("filter(")
	case dialect.HigherOrderTransform:
		w.WriteString("transform(")
	default:
		return fmt.Errorf("%w: higher-order function %d", dialect.ErrUnsupportedFeature, fn)
	}
	if err := writeList(); err != nil {
		return err
	}
	w.WriteString(", ")
	w.WriteString(iterVar)
	w.WriteString(" -> ")
	if err := writeBody(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteHigherOrderStrictFilterAccumulator writes aggregate(L, CAST(array() AS
// ARRAY<T>), (__result__, x) -> CASE p WHEN TRUE THEN concat(__result__,
// array(x)) WHEN FALSE THEN __result__ END): one pass that keeps the elements
// on which p is true and is NULL where p is NULL on any element, concat() of
// a NULL array being NULL, and NULL for a NULL L. array() alone has no element
// type, so the start is cast to the type of the result; where that type is
// not known (elemType empty) the start is slice(L, 1, 0), an empty array of
// L's own type, and L is written twice. The accumulator is named by the
// converter: __result__, the name CEL's macros gave theirs, or the first of
// __result_1__, __result_2__, ... that L and p leave free (conformance
// SPEC.md, "Comprehensions on Spark"). It implements
// dialect.HigherOrderStrictFilterAccumulatorWriter.
func (d *Dialect) WriteHigherOrderStrictFilterAccumulator(w *strings.Builder, writeList func() error, elemType, iterVar, accumulator string, writeBody func() error) error {
	w.WriteString("aggregate(")
	if err := writeList(); err != nil {
		return err
	}
	if elemType == "" {
		w.WriteString(", slice(")
		if err := writeList(); err != nil {
			return err
		}
		w.WriteString(", 1, 0), (")
	} else {
		w.WriteString(", CAST(array() AS ARRAY<")
		d.WriteTypeName(w, elemType)
		w.WriteString(">), (")
	}
	w.WriteString(accumulator)
	w.WriteString(", ")
	w.WriteString(iterVar)
	w.WriteString(") -> CASE ")
	if err := writeBody(); err != nil {
		return err
	}
	w.WriteString(" WHEN TRUE THEN concat(")
	w.WriteString(accumulator)
	w.WriteString(", array(")
	w.WriteString(iterVar)
	w.WriteString(")) WHEN FALSE THEN ")
	w.WriteString(accumulator)
	w.WriteString(" END)")
	return nil
}

// WriteHigherOrderStrictFilter writes the strict filter with the accumulator
// __result__. It implements dialect.HigherOrderStrictFilterWriter.
func (d *Dialect) WriteHigherOrderStrictFilter(w *strings.Builder, writeList func() error, elemType, iterVar string, writeBody func() error) error {
	return d.WriteHigherOrderStrictFilterAccumulator(w, writeList, elemType, iterVar, "__result__", writeBody)
}

// WriteJSONArrayAsList writes from_json(x, 'ARRAY<STRING>'), the JSON array x
// as the list a higher-order function takes. It implements
// dialect.HigherOrderComprehensionWriter.
func (d *Dialect) WriteJSONArrayAsList(w *strings.Builder, writeArray func() error) error {
	w.WriteString("from_json(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", 'ARRAY<STRING>')")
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

// WriteJSONIndexNullTest writes
// is_variant_null(variant_get(parse_json(base), '$.a[n]')). It implements
// dialect.JSONIndexNullTestWriter.
func (d *Dialect) WriteJSONIndexNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string, index int64) error {
	return writeVariantTest(w, "is_variant_null(", ")", writeBase, path, &index)
}

// WriteJSONNullTestOf writes is_variant_null(<variant>). It implements
// dialect.JSONNullTestOfWriter.
func (d *Dialect) WriteJSONNullTestOf(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("is_variant_null(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONValueNullTestOf writes schema_of_variant(<variant>) = 'VOID'. It
// implements dialect.JSONValueNullTestOfWriter.
func (d *Dialect) WriteJSONValueNullTestOf(w *strings.Builder, _ bool, writeJSON func() error) error {
	w.WriteString("schema_of_variant(")
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString(") = 'VOID'")
	return nil
}

// WriteJSONNullTest writes is_variant_null(variant_get(parse_json(base),
// '$.a.b')) (Spark 4.0 or later), which is true for a JSON null and false for a
// missing key. It implements dialect.JSONNullTestWriter. get_json_object
// gives SQL NULL for a JSON null and for a missing key alike (conformance
// SPEC.md, "Missing keys and JSON null"; not executed there).
func (d *Dialect) WriteJSONNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	return writeVariantTest(w, "is_variant_null(", ")", writeBase, path, nil)
}

// WriteJSONValueNullTest writes schema_of_variant(variant_get(parse_json(base),
// '$.a.b')) = 'VOID' (Spark 4.0 or later), which is true for a JSON null,
// false for another value and NULL for a missing key, where is_variant_null()
// is false. It implements dialect.JSONValueNullTestWriter (conformance
// SPEC.md, "Missing keys and JSON null", Two values that can be null).
func (d *Dialect) WriteJSONValueNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	return writeVariantTest(w, "schema_of_variant(", ") = 'VOID'", writeBase, path, nil)
}

// WriteJSONIndexValueNullTest writes
// schema_of_variant(variant_get(parse_json(base), '$.a[0]')) = 'VOID'. It
// implements dialect.JSONValueNullTestWriter.
func (d *Dialect) WriteJSONIndexValueNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string, index int64) error {
	return writeVariantTest(w, "schema_of_variant(", ") = 'VOID'", writeBase, path, &index)
}

// writeVariantTest writes open variant_get(parse_json(base), '$.a.b[i]') close,
// the index step only where index is not nil.
func writeVariantTest(w *strings.Builder, open, closing string, writeBase func() error, path []string, index *int64) error {
	w.WriteString(open)
	w.WriteString("variant_get(parse_json(")
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString("), '$")
	dialect.WriteJSONPathString(w, path, escapeJSONFieldName)
	if index != nil {
		fmt.Fprintf(w, "[%d]", *index)
	}
	w.WriteString("')")
	w.WriteString(closing)
	return nil
}

// JSONListMembershipPropagatesNull reports true. It implements
// dialect.JSONListMembershipNullPropagator: array_contains is NULL when the
// array or the value is NULL.
func (d *Dialect) JSONListMembershipPropagatesNull() bool { return true }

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

// CoalesceJSONListMembership returns true: membership in a list that holds a
// null and not the value is NULL, where CEL's in is false. It implements
// dialect.JSONListMembershipCoalescer.
func (d *Dialect) CoalesceJSONListMembership() bool { return true }

// WriteListLength writes array_size(expr), the length of a list column, which
// is NULL for a NULL list whatever the settings; size() is -1 for one with
// spark.sql.legacy.sizeOfNull, the Spark 3 default and Spark 4's without ANSI
// mode (conformance SPEC.md, "NULL list columns"). array_size() needs Spark
// 3.3 or later. It implements dialect.ListLengthWriter.
func (d *Dialect) WriteListLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("array_size(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// ListMembershipPropagatesNull returns true: membership in a NULL list column
// is NULL. It implements dialect.ListMembershipNullPropagator.
func (d *Dialect) ListMembershipPropagatesNull() bool { return true }

// IntegerDivision returns the form of CEL's / of two ints. Spark's / gives a DOUBLE; div truncates toward zero, with and without ANSI mode
// (conformance SPEC.md, "Integer division"). It implements
// dialect.IntegerDivisionDialect.
func (d *Dialect) IntegerDivision() (string, bool) { return "div", false }
