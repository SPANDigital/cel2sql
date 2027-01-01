// Package postgres implements the PostgreSQL SQL dialect for cel2sql.
package postgres

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// Dialect implements dialect.Dialect for PostgreSQL.
type Dialect struct{}

// New creates a new PostgreSQL dialect.
func New() *Dialect {
	return &Dialect{}
}

func init() {
	dialect.Register(dialect.PostgreSQL, func() dialect.Dialect { return New() })
}

// Ensure Dialect implements dialect.Dialect at compile time.
var _ dialect.Dialect = (*Dialect)(nil)
var _ dialect.TimestampFromSecondsWriter = (*Dialect)(nil)

// PostgreSQL implements the optional typed bytes interfaces, needs a
// subscripted list literal or function call, and a JSON access on the right
// of || or ~, in parentheses, has JSON functions that differ between json
// and jsonb, and has a SUBSTRING that takes integer and not bigint.
var (
	_ dialect.TypedBytesLiteralWriter             = (*Dialect)(nil)
	_ dialect.TypedBytesParamWriter               = (*Dialect)(nil)
	_ dialect.ListIndexOperandParenthesizer       = (*Dialect)(nil)
	_ dialect.JSONAccessRightOperandParenthesizer = (*Dialect)(nil)
	_ dialect.JSONTypeWriter                      = (*Dialect)(nil)
	_ dialect.SubstringBoundWriter                = (*Dialect)(nil)
	_ dialect.JSONNullTestWriter                  = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissing          = (*Dialect)(nil)
	_ dialect.JSONNullTestNullForMissingOf        = (*Dialect)(nil)
	_ dialect.SplitLengthWriter                   = (*Dialect)(nil)
)

// WriteSubstringBound writes CAST(expr AS INTEGER), implementing
// dialect.SubstringBoundWriter: SUBSTRING takes integer, and a CEL int is
// bigint, which PostgreSQL does not convert to integer implicitly.
func (d *Dialect) WriteSubstringBound(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS INTEGER)")
	return nil
}

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.PostgreSQL }

// --- Literals ---

// WriteStringLiteral writes a PostgreSQL string literal with ” escaping.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	escaped := strings.ReplaceAll(value, "'", "''")
	w.WriteString("'")
	w.WriteString(escaped)
	w.WriteString("'")
}

// WriteBytesLiteral writes a PostgreSQL hex-encoded byte literal.
func (d *Dialect) WriteBytesLiteral(w *strings.Builder, value []byte) error {
	w.WriteString("'\\x")
	w.WriteString(hex.EncodeToString(value))
	w.WriteString("'")
	return nil
}

// WriteTypedBytesLiteral writes '\x...'::bytea. It implements
// dialect.TypedBytesLiteralWriter: an untyped '\x...' is text unless something,
// such as a comparison with a bytea, gives it a type, and LENGTH of text counts
// characters.
func (d *Dialect) WriteTypedBytesLiteral(w *strings.Builder, value []byte) error {
	if err := d.WriteBytesLiteral(w, value); err != nil {
		return err
	}
	w.WriteString("::bytea")
	return nil
}

// WriteTypedBytesParam writes $N::bytea. It implements
// dialect.TypedBytesParamWriter: PostgreSQL resolves a parameter that nothing
// else gives a type to text, so LENGTH($1) would measure the bytes as text.
func (d *Dialect) WriteTypedBytesParam(w *strings.Builder, writePlaceholder func()) {
	writePlaceholder()
	w.WriteString("::bytea")
}

// WriteParamPlaceholder writes a PostgreSQL positional parameter ($1, $2, ...).
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, paramIndex int) {
	fmt.Fprintf(w, "$%d", paramIndex)
}

// --- Operators ---

// WriteStringConcat writes a PostgreSQL string concatenation using ||.
func (d *Dialect) WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error {
	if err := writeLHS(); err != nil {
		return err
	}
	w.WriteString(" || ")
	return writeRHS()
}

// WriteRegexMatch writes a PostgreSQL regex match using ~ or ~* operators.
func (d *Dialect) WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, caseInsensitive bool) error {
	if err := writeTarget(); err != nil {
		return err
	}
	if caseInsensitive {
		w.WriteString(" ~* ")
	} else {
		w.WriteString(" ~ ")
	}
	escaped := strings.ReplaceAll(pattern, "'", "''")
	w.WriteString("'")
	w.WriteString(escaped)
	w.WriteString("'")
	return nil
}

// WriteLikeEscape writes the PostgreSQL LIKE escape clause.
func (d *Dialect) WriteLikeEscape(w *strings.Builder) {
	w.WriteString(" ESCAPE E'\\\\'")
}

// WriteArrayMembership writes a PostgreSQL array membership test using = ANY().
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

// WriteCastToNumeric writes a PostgreSQL numeric cast suffix (::numeric).
func (d *Dialect) WriteCastToNumeric(w *strings.Builder) {
	w.WriteString("::numeric")
}

// WriteTypeName writes a PostgreSQL type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("BOOLEAN")
	case "bytes":
		w.WriteString("BYTEA")
	case "double":
		w.WriteString("DOUBLE PRECISION")
	case "int":
		w.WriteString("BIGINT")
	case "string":
		w.WriteString("TEXT")
	case "uint":
		w.WriteString("BIGINT")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS INTEGER) for PostgreSQL.
//
// PostgreSQL casts boolean to integer but has no cast from boolean to bigint,
// which is the type every other source is converted to.
func (d *Dialect) WriteBoolToInt(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS INTEGER)")
	return nil
}

// WriteBoolToString writes CAST(expr AS <string type>) for PostgreSQL, which gives 'true' or 'false'.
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

// WriteStringLength writes LENGTH(expr) for PostgreSQL, which counts characters for a string value.
func (d *Dialect) WriteStringLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteEpochExtract writes EXTRACT(EPOCH FROM expr)::bigint for PostgreSQL.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("EXTRACT(EPOCH FROM ")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")::bigint")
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

// WriteTimestampCast writes CAST(expr AS TIMESTAMP WITH TIME ZONE) for PostgreSQL.
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS TIMESTAMP WITH TIME ZONE)")
	return nil
}

// --- Arrays ---

// WriteArrayLiteralOpen writes the PostgreSQL array literal opening (ARRAY[).
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("ARRAY[")
}

// WriteArrayLiteralClose writes the PostgreSQL array literal closing (]).
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString("]")
}

// WriteArrayLength writes COALESCE(ARRAY_LENGTH(expr, dimension), 0) for PostgreSQL.
func (d *Dialect) WriteArrayLength(w *strings.Builder, dimension int, writeExpr func() error) error {
	w.WriteString("COALESCE(ARRAY_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	fmt.Fprintf(w, ", %d), 0)", dimension)
	return nil
}

// WriteSplitLength writes CARDINALITY(expr) for PostgreSQL, implementing
// dialect.SplitLengthWriter: ARRAY_LENGTH(expr, 1) is NULL for an empty array,
// and the COALESCE of WriteArrayLength would make the length of a NULL split 0.
func (d *Dialect) WriteSplitLength(w *strings.Builder, writeSplit func() error) error {
	w.WriteString("CARDINALITY(")
	if err := writeSplit(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteListIndex writes a PostgreSQL 1-indexed array access (array[index + 1]).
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

// WriteListIndexConst writes a PostgreSQL constant array index (0-indexed to 1-indexed).
func (d *Dialect) WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error {
	if err := writeArray(); err != nil {
		return err
	}
	fmt.Fprintf(w, "[%d]", index+1)
	return nil
}

// WriteEmptyListBranch writes '{}', an untyped literal that takes the array
// type of the other branches of the CASE: ARRAY[] has no type (conformance
// SPEC.md, "NULL lists in a concatenation"). It implements
// dialect.EmptyListBranchWriter.
func (d *Dialect) WriteEmptyListBranch(w *strings.Builder) {
	w.WriteString("'{}'")
}

// WriteEmptyTypedArray writes an empty PostgreSQL typed array (ARRAY[]::type[]).
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, typeName string) {
	fmt.Fprintf(w, "ARRAY[]::%s[]", typeName)
}

// --- JSON ---

// WriteJSONFieldAccess writes PostgreSQL JSON field access using -> or ->> operators.
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, isFinal bool) error {
	if err := writeBase(); err != nil {
		return err
	}
	escapedField := escapeJSONFieldName(fieldName)
	if isFinal {
		w.WriteString("->>'")
	} else {
		w.WriteString("->'")
	}
	w.WriteString(escapedField)
	w.WriteString("'")
	return nil
}

// GuardsListConcatenation returns true: PostgreSQL's || takes a NULL array
// as an empty one (16 and 17), so a concatenation is guarded by the NULL
// tests of its operands. It implements dialect.ListConcatNullGuarder.
func (d *Dialect) GuardsListConcatenation() bool { return true }

// WriteJSONListAsTypedList writes CAST(ARRAY(SELECT
// jsonb_array_elements_text(x)) AS BIGINT[]), a JSON list of numbers as a
// native array of its declared type (conformance SPEC.md, "JSON lists"). It
// implements dialect.TypedJSONListWriter.
func (d *Dialect) WriteJSONListAsTypedList(w *strings.Builder, isJSONB bool, elemType string, writeJSON func() error) error {
	w.WriteString("CAST(")
	if err := d.WriteJSONListAsNativeList(w, isJSONB, writeJSON); err != nil {
		return err
	}
	w.WriteString(" AS ")
	d.WriteTypeName(w, elemType)
	w.WriteString("[])")
	return nil
}

// WriteJSONListAsNativeList writes ARRAY(SELECT jsonb_array_elements_text(x)), json_array_elements_text for a json value, a list held in JSON made a native
// list of text before it is concatenated. It implements
// dialect.JSONListAsNativeListWriter.
func (d *Dialect) WriteJSONListAsNativeList(w *strings.Builder, isJSONB bool, writeJSON func() error) error {
	if isJSONB {
		w.WriteString("ARRAY(SELECT jsonb_array_elements_text(")
	} else {
		w.WriteString("ARRAY(SELECT json_array_elements_text(")
	}
	if err := writeJSON(); err != nil {
		return err
	}
	w.WriteString("))")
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

// WriteJSONPathAccess writes base->'a'->>'b', each segment of path a step,
// the last one read as text when isFinal; a list index step is ->n, so a
// chain after an index is one access: tree->'rows'->0->'a'->>'b'
// (conformance SPEC.md, "JSON key chains", A chain after a list index). It
// implements dialect.JSONPathAccessWriter, and writes what WriteJSONFieldAccess
// writes step by step.
func (d *Dialect) WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, isFinal bool) error {
	if err := writeBase(); err != nil {
		return err
	}
	for i, segment := range path {
		writeJSONStep(w, segment, isFinal && i == len(path)-1)
	}
	return nil
}

// WriteJSONPathAccessTyped writes what WriteJSONPathAccess writes, on jsonb
// in the guard of each list read through a list index step that is the last
// step or that another index follows (writeJSONBGuarded). It implements
// dialect.JSONPathAccessTypedWriter.
func (d *Dialect) WriteJSONPathAccessTyped(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, isFinal bool) error {
	return writeJSONBGuarded(w, isJSONB, writeBase, jsonbGuardedLists(path), func() error {
		return d.WriteJSONPathAccess(w, writeBase, path, isFinal)
	})
}

// WriteJSONObjectTest writes jsonb_typeof(base->'a') = 'object',
// json_typeof for a json value, and jsonb_typeof(base) for an empty path. It
// implements dialect.JSONObjectTestWriter.
func (d *Dialect) WriteJSONObjectTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error {
	if isJSONB {
		w.WriteString("jsonb_typeof(")
	} else {
		w.WriteString("json_typeof(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	for _, segment := range path {
		writeJSONStep(w, segment, false)
	}
	w.WriteString(") = 'object'")
	return nil
}

// WriteJSONListIndex writes base->'a'->>n: the index is a step of the path,
// read as text (conformance SPEC.md, "JSON lists"), as WriteJSONListIndexTyped
// writes it for jsonb. It implements dialect.JSONListIndexWriter.
func (d *Dialect) WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error {
	return d.WriteJSONListIndexTyped(w, true, writeBase, path, index)
}

// WriteJSONListIndexTyped writes base->'a'->>n, guarded on jsonb by the test
// that each list read through an index that is the last step or that another
// index follows is an array: CASE WHEN jsonb_typeof(base->'a') = 'array' THEN
// base->'a'->>n END. jsonb's -> and ->> with an integer read a scalar as a
// list of one, where CEL fails; json's give NULL there, and take no test
// (conformance SPEC.md, "JSON key chains", An index reads only a list). It
// implements dialect.JSONListIndexTypedWriter.
func (d *Dialect) WriteJSONListIndexTyped(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, index int64) error {
	return writeJSONBIndexGuarded(w, isJSONB, writeBase, path, func() error {
		if err := writeBase(); err != nil {
			return err
		}
		for _, field := range path {
			writeJSONStep(w, field, false)
		}
		w.WriteString("->>")
		w.WriteString(strconv.FormatInt(index, 10))
		return nil
	})
}

// writeJSONValue writes the JSON value at path below base, base->'a'->'b',
// the read through a last list index step guarded on jsonb as
// WriteJSONListIndexTyped guards it: CASE WHEN jsonb_typeof(base->'grid') =
// 'array' THEN base->'grid'->1 END.
func writeJSONValue(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error {
	return writeJSONBGuarded(w, isJSONB, writeBase, jsonbGuardedLists(path), func() error {
		if err := writeBase(); err != nil {
			return err
		}
		for _, segment := range path {
			writeJSONStep(w, segment, false)
		}
		return nil
	})
}

// WriteJSONDynMembership writes CASE jsonb_typeof(X) WHEN 'array' THEN
// 'q' = ANY(ARRAY(SELECT jsonb_array_elements_text(X))) WHEN 'object' THEN
// X->'q' IS NOT NULL END, with json_typeof and json_array_elements_text for a
// json value. X->'q' is the JSON value null for a key holding null, which is
// present, as in CEL. It implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONDynMembership(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, writeKey func() error, coalesce, _, _ bool) error {
	writeX := func() error { return writeJSONValue(w, isJSONB, writeBase, path) }
	w.WriteString("CASE ")
	if err := writeJSONTypeof(w, isJSONB, writeX); err != nil {
		return err
	}
	w.WriteString(" WHEN 'array' THEN ")
	if err := dialect.WriteCoalescedFalse(w, coalesce, func() error {
		return d.WriteNestedJSONArrayMembershipTyped(w, isJSONB, writeKey, writeX)
	}); err != nil {
		return err
	}
	w.WriteString(" WHEN 'object' THEN ")
	if err := writeJSONKeyTest(w, writeX, writeKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJSONMapKeyMembership writes CASE WHEN jsonb_typeof(X) = 'object' THEN
// X->'q' IS NOT NULL END. It implements dialect.JSONDynMembershipWriter.
func (d *Dialect) WriteJSONMapKeyMembership(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, writeKey func() error, _, _ bool) error {
	writeX := func() error { return writeJSONValue(w, isJSONB, writeBase, path) }
	w.WriteString("CASE WHEN ")
	if err := writeJSONTypeof(w, isJSONB, writeX); err != nil {
		return err
	}
	w.WriteString(" = 'object' THEN ")
	if err := writeJSONKeyTest(w, writeX, writeKey); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// writeJSONTypeof writes jsonb_typeof(X), or json_typeof(X) for json.
func writeJSONTypeof(w *strings.Builder, isJSONB bool, writeX func() error) error {
	if isJSONB {
		w.WriteString("jsonb_typeof(")
	} else {
		w.WriteString("json_typeof(")
	}
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// writeJSONKeyTest writes X->key IS NOT NULL, the key a value.
func writeJSONKeyTest(w *strings.Builder, writeX, writeKey func() error) error {
	if err := writeX(); err != nil {
		return err
	}
	w.WriteString("->")
	if err := writeKey(); err != nil {
		return err
	}
	w.WriteString(" IS NOT NULL")
	return nil
}

// writeJSONBIndexGuarded writes what write writes, a read through an index
// into the list at path below base, as writeJSONBGuarded guards a read of
// path followed by one more list index step.
func writeJSONBIndexGuarded(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, write func() error) error {
	return writeJSONBGuarded(w, isJSONB, writeBase, append(jsonbGuardedLists(path), path), write)
}

// jsonbGuardedLists returns the lists of path, a JSON path, that a list index
// step reads where that step is the last of path or another index follows
// it: the lists that writeJSONBGuarded tests. A key after an index finds
// nothing in a scalar, and its list takes no test.
func jsonbGuardedLists(path []string) [][]string {
	var lists [][]string
	for i, segment := range path {
		if _, ok := dialect.JSONPathIndexOf(segment); !ok {
			continue
		}
		if i+1 < len(path) {
			if _, next := dialect.JSONPathIndexOf(path[i+1]); !next {
				continue
			}
		}
		lists = append(lists, path[:i])
	}
	return lists
}

// writeJSONBGuarded writes what write writes, on jsonb in the guard CASE
// WHEN <tests> THEN <read> END, the test that each list of lists, a path below
// base, is an array: jsonb_typeof(base->'grid') = 'array' AND
// jsonb_typeof(base->'grid'->0) = 'array' for grid[0][1]. jsonb's -> and ->>
// with an integer read a scalar as a list of one, where CEL fails; json's
// give NULL there (conformance SPEC.md, "JSON key chains", An index reads
// only a list). With no list, or on json, write stands alone.
func writeJSONBGuarded(w *strings.Builder, isJSONB bool, writeBase func() error, lists [][]string, write func() error) error {
	if !isJSONB || len(lists) == 0 {
		return write()
	}
	w.WriteString("CASE WHEN ")
	for i, list := range lists {
		if i > 0 {
			w.WriteString(" AND ")
		}
		if err := writeJSONBArrayTest(w, writeBase, list); err != nil {
			return err
		}
	}
	w.WriteString(" THEN ")
	if err := write(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// writeJSONBArrayTest writes jsonb_typeof(base->'a'...) = 'array'.
func writeJSONBArrayTest(w *strings.Builder, writeBase func() error, path []string) error {
	w.WriteString("jsonb_typeof(")
	if err := writeBase(); err != nil {
		return err
	}
	for _, field := range path {
		writeJSONStep(w, field, false)
	}
	w.WriteString(") = 'array'")
	return nil
}

// WriteJSONExistence writes base->'k' IS NOT NULL, on a jsonb and a json
// value alike. -> gives a key whose value is JSON null as the JSON value null,
// which is not SQL NULL, and SQL NULL where the key is missing or base is not
// an object. jsonb's base ? 'k' is also true of the JSON string "k", where
// CEL fails (conformance SPEC.md, "JSON key chains", has() of a JSON null).
func (d *Dialect) WriteJSONExistence(w *strings.Builder, _ bool, fieldName string, writeBase func() error) error {
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString("->'")
	w.WriteString(escapeJSONFieldName(fieldName))
	w.WriteString("' IS NOT NULL")
	return nil
}

// WriteJSONArrayElements writes a PostgreSQL JSON array expansion function.
func (d *Dialect) WriteJSONArrayElements(w *strings.Builder, isJSONB bool, asText bool, writeExpr func() error) error {
	if isJSONB {
		if asText {
			w.WriteString("jsonb_array_elements_text(")
		} else {
			w.WriteString("jsonb_array_elements(")
		}
	} else {
		if asText {
			w.WriteString("json_array_elements_text(")
		} else {
			w.WriteString("json_array_elements(")
		}
	}
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONArrayLength writes jsonb_array_length(expr) for PostgreSQL.
func (d *Dialect) WriteJSONArrayLength(w *strings.Builder, writeExpr func() error) error {
	return d.WriteJSONArrayLengthTyped(w, true, writeExpr)
}

// WriteJSONArrayLengthTyped writes jsonb_array_length(expr) for a jsonb value
// and json_array_length(expr) for a json one; each function takes only its own
// type. The length of an empty JSON array is 0, so it takes no COALESCE, which
// would make a missing list 0 (conformance SPEC.md, "Missing keys and JSON
// null").
func (d *Dialect) WriteJSONArrayLengthTyped(w *strings.Builder, isJSONB bool, writeExpr func() error) error {
	if isJSONB {
		w.WriteString("jsonb_array_length(")
	} else {
		w.WriteString("json_array_length(")
	}
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteJSONExtractPath writes jsonb_extract_path() IS NOT NULL for PostgreSQL.
// jsonb_extract_path gives a key whose value is JSON null as the JSON value
// null, which is not SQL NULL, so the key counts as present, as CEL's has()
// requires; jsonb_extract_path_text would give SQL NULL for it.
func (d *Dialect) WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error {
	return d.WriteJSONExtractPathTyped(w, true, pathSegments, writeRoot)
}

// WriteJSONExtractPathTyped writes jsonb_extract_path(root, 'a', 'b') IS NOT
// NULL for a jsonb value, as WriteJSONExtractPath does, and root->'a'->'b' IS
// NOT NULL for a json one, on which jsonb_extract_path does not exist. ->
// also gives a key whose value is JSON null as the JSON value null, so the key
// counts as present; a missing key, or a step into a value that is not an
// object, gives SQL NULL.
func (d *Dialect) WriteJSONExtractPathTyped(w *strings.Builder, isJSONB bool, pathSegments []string, writeRoot func() error) error {
	// After a list index the path is a chain of -> on jsonb too: -> with an
	// integer reads only an array, where jsonb_extract_path reads '0' as a
	// key of an object too (conformance SPEC.md, "JSON key chains", A chain
	// after a list index).
	if !isJSONB || dialect.JSONPathHasIndex(pathSegments) {
		if err := writeRoot(); err != nil {
			return err
		}
		for _, segment := range pathSegments {
			writeJSONStep(w, segment, false)
		}
		w.WriteString(" IS NOT NULL")
		return nil
	}
	w.WriteString("jsonb_extract_path(")
	if err := writeRoot(); err != nil {
		return err
	}
	for _, segment := range pathSegments {
		w.WriteString(", '")
		w.WriteString(escapeJSONFieldName(segment))
		w.WriteString("'")
	}
	w.WriteString(") IS NOT NULL")
	return nil
}

// WriteJSONArrayMembership writes elem = ANY(ARRAY(SELECT json_func(arr))) for PostgreSQL.
func (d *Dialect) WriteJSONArrayMembership(w *strings.Builder, jsonFunc string, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" = ANY(ARRAY(SELECT ")
	w.WriteString(jsonFunc)
	w.WriteString("(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")))")
	return nil
}

// WriteNestedJSONArrayMembership writes elem = ANY(ARRAY(SELECT jsonb_array_elements_text(arr))) for PostgreSQL.
func (d *Dialect) WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	return d.WriteNestedJSONArrayMembershipTyped(w, true, writeElem, writeArray)
}

// WriteNestedJSONArrayMembershipTyped writes
// elem = ANY(ARRAY(SELECT jsonb_array_elements_text(arr))) for a jsonb array
// and the same with json_array_elements_text for a json one; each function
// takes only its own type.
func (d *Dialect) WriteNestedJSONArrayMembershipTyped(w *strings.Builder, isJSONB bool, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	if isJSONB {
		w.WriteString(" = ANY(ARRAY(SELECT jsonb_array_elements_text(")
	} else {
		w.WriteString(" = ANY(ARRAY(SELECT json_array_elements_text(")
	}
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(")))")
	return nil
}

// --- Timestamps ---

// WriteDuration writes a PostgreSQL INTERVAL literal (INTERVAL N UNIT).
//
// PostgreSQL requires the quantity and unit to be quoted (INTERVAL '1 HOUR').
// The unquoted form INTERVAL 1 HOUR, which MySQL and others accept, is a
// syntax error here.
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	fmt.Fprintf(w, "INTERVAL '%d %s'", value, unit)
}

// WriteInterval writes a PostgreSQL interval from a quantity and a unit.
//
// PostgreSQL has no INTERVAL expr UNIT form. A whole-number quantity is
// written as INTERVAL 'n UNIT'; any other expression is multiplied by a
// one-unit interval, (expr) * INTERVAL '1 UNIT'.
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
		fmt.Fprintf(w, "INTERVAL '%s %s'", quantity, unit)
	} else {
		fmt.Fprintf(w, "(%s) * INTERVAL '1 %s'", quantity, unit)
	}
	return nil
}

// isIntegerLiteral reports whether s is an optionally signed run of digits.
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

// WriteExtract writes a PostgreSQL EXTRACT expression.
//
// The parts agree with CEL as they stand, with two exceptions that come from
// EXTRACT returning a numeric with the fraction of a second:
//
//   - SECOND is 7.123 for 07.123 s, so it is wrapped in FLOOR.
//   - MILLISECONDS is the seconds field in milliseconds, 7123.000, where CEL's
//     getMilliseconds() is the 123 within the second: FLOOR(...) % 1000.
//
// DOW is 0 for Sunday, as CEL's getDayOfWeek() is.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	floor := part == "SECOND" || part == "MILLISECONDS"
	if floor {
		w.WriteString("FLOOR(")
	}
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
	if floor {
		w.WriteString(")")
	}
	if part == "MILLISECONDS" {
		w.WriteString(" % 1000")
	}
	return nil
}

// WriteDurationAccessor writes TRUNC(EXTRACT(EPOCH FROM d) / n), the
// length of d in seconds divided by the unit and truncated toward zero:
// TRUNC(EXTRACT(EPOCH FROM d)) for seconds and TRUNC(EXTRACT(EPOCH FROM d) *
// 1000) for milliseconds (conformance SPEC.md, "Duration accessors"). It
// implements dialect.DurationAccessorWriter.
func (d *Dialect) WriteDurationAccessor(w *strings.Builder, unit string, writeDuration func(operand bool) error) error {
	w.WriteString("TRUNC(EXTRACT(EPOCH FROM ")
	if err := writeDuration(false); err != nil {
		return err
	}
	w.WriteString(")")
	switch unit {
	case "HOUR":
		w.WriteString(" / 3600")
	case "MINUTE":
		w.WriteString(" / 60")
	case "MILLISECOND":
		w.WriteString(" * 1000")
	}
	w.WriteString(")")
	return nil
}

// WriteJSONUintType writes NUMERIC: a JSON uint is CAST(x->>'k' AS NUMERIC); / is DIV(a, b), whose DIV of two NUMERICs truncates toward zero (16 and 17) (conformance SPEC.md, "JSON uints"). It implements
// dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(w *strings.Builder) error {
	w.WriteString("NUMERIC")
	return nil
}

// UintDivision returns the form of CEL's / of two JSON uints. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) { return "DIV", true, nil }

// WriteTimestampArithmetic writes PostgreSQL timestamp arithmetic (timestamp +/- interval).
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

// WriteContains writes POSITION(needle IN haystack) > 0 for PostgreSQL.
func (d *Dialect) WriteContains(w *strings.Builder, writeHaystack, writeNeedle func() error) error {
	w.WriteString("POSITION(")
	if err := writeNeedle(); err != nil {
		return err
	}
	w.WriteString(" IN ")
	if err := writeHaystack(); err != nil {
		return err
	}
	w.WriteString(") > 0")
	return nil
}

// WriteSplit writes regexp_split_to_array(string, '***=' || delimiter) for
// PostgreSQL. The director ***= makes the rest of the pattern a literal
// string, so no character of the delimiter is special. Unlike
// STRING_TO_ARRAY, which gives {} for an empty string and {s} for an empty
// delimiter, it splits as CEL does: [""] and the characters of s. The
// delimiter is concatenated rather than folded into the pattern, so that it is
// written, and bound, as it is elsewhere (conformance SPEC.md, "Splitting a
// string").
func (d *Dialect) WriteSplit(w *strings.Builder, writeStr, writeDelim func() error) error {
	w.WriteString("regexp_split_to_array(")
	if err := writeStr(); err != nil {
		return err
	}
	w.WriteString(", '***=' || ")
	if err := writeDelim(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteSplitWithLimit writes CEL's split with a limit of 2 or more for
// PostgreSQL: at most limit pieces, the last holding the rest of the string.
// regexp_split_to_array has no limit, so where the full split A has more than limit
// pieces the first limit - 1 are kept and the rest joined back with the
// delimiter as the last one:
//
//	CASE WHEN CARDINALITY(A) > n THEN (A)[1:n-1] || ARRAY_TO_STRING((A)[n:], d) ELSE A END
//
// The split of a NULL string is NULL, and the CASE takes the ELSE. The
// delimiter is written, and bound in a parameterized conversion, each time.
func (d *Dialect) WriteSplitWithLimit(w *strings.Builder, writeStr, writeDelim func() error, limit int64) error {
	split := func() error { return d.WriteSplit(w, writeStr, writeDelim) }
	w.WriteString("CASE WHEN CARDINALITY(")
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ") > %d THEN (", limit)
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ")[1:%d] || ARRAY_TO_STRING((", limit-1)
	if err := split(); err != nil {
		return err
	}
	fmt.Fprintf(w, ")[%d:], ", limit)
	if err := writeDelim(); err != nil {
		return err
	}
	w.WriteString(") ELSE ")
	if err := split(); err != nil {
		return err
	}
	w.WriteString(" END")
	return nil
}

// WriteJoin writes ARRAY_TO_STRING(array, delimiter, ”) for PostgreSQL.
func (d *Dialect) WriteJoin(w *strings.Builder, writeArray, writeDelim func() error) error {
	w.WriteString("ARRAY_TO_STRING(")
	if err := writeArray(); err != nil {
		return err
	}
	w.WriteString(", ")
	if writeDelim != nil {
		if err := writeDelim(); err != nil {
			return err
		}
	} else {
		w.WriteString("''")
	}
	w.WriteString(", '')")
	return nil
}

// --- Comprehensions ---

// WriteUnnest writes UNNEST(source) for PostgreSQL comprehensions.
func (d *Dialect) WriteUnnest(w *strings.Builder, writeSource func() error) error {
	w.WriteString("UNNEST(")
	if err := writeSource(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteArraySubqueryOpen writes ARRAY(SELECT for PostgreSQL.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("ARRAY(SELECT ")
}

// WriteArraySubqueryExprClose is a no-op for PostgreSQL (no wrapper around the expression).
func (d *Dialect) WriteArraySubqueryExprClose(_ *strings.Builder) {
}

// --- Struct ---

// WriteStructOpen writes the PostgreSQL struct/row literal opening (ROW().
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("ROW(")
}

// WriteStructClose writes the PostgreSQL struct/row literal closing ()).
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns the PostgreSQL maximum identifier length (63).
func (d *Dialect) MaxIdentifierLength() int {
	return maxPostgreSQLIdentifierLength
}

// ValidateFieldName validates a field name against PostgreSQL naming rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ReservedKeywords returns the set of reserved SQL keywords for PostgreSQL.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex converts an RE2 regex pattern to PostgreSQL POSIX format.
func (d *Dialect) ConvertRegex(re2Pattern string) (string, bool, error) {
	return convertRE2ToPOSIX(re2Pattern)
}

// SupportsRegex returns true as PostgreSQL supports POSIX regex matching.
func (d *Dialect) SupportsRegex() bool { return true }

// --- Capabilities ---

// SupportsNativeArrays returns true as PostgreSQL has native array types.
func (d *Dialect) SupportsNativeArrays() bool { return true }

// SupportsJSONB returns true as PostgreSQL has a distinct JSONB type.
func (d *Dialect) SupportsJSONB() bool { return true }

// SupportsIndexAnalysis returns true as PostgreSQL index analysis is supported.
func (d *Dialect) SupportsIndexAnalysis() bool { return true }

// SupportsSubqueryExpressions returns true: subqueries may be used as values.
func (d *Dialect) SupportsSubqueryExpressions() bool { return true }

// ParenthesizeListIndexOperand returns true. It implements
// dialect.ListIndexOperandParenthesizer: PostgreSQL allows a subscript only
// after a column reference, a parameter or a parenthesized expression, so
// ARRAY[1, 2, 3][1] is a syntax error and (ARRAY[1, 2, 3])[1] is not.
func (d *Dialect) ParenthesizeListIndexOperand() bool { return true }

// WriteBooleanFieldPredicate writes the boolean column unchanged: it is a
// valid predicate on its own.
func (d *Dialect) WriteBooleanFieldPredicate(_ *strings.Builder, writeField func() error) error {
	return writeField()
}

// --- Internal helpers ---

// escapeJSONFieldName escapes single quotes in JSON field names for safe use in PostgreSQL JSON path operators.
func escapeJSONFieldName(fieldName string) string {
	return strings.ReplaceAll(fieldName, "'", "''")
}

// NamesJSONSourceColumn returns true: jsonb_array_elements_text(x) AS page
// names its column value, so an alias that has the name of a variable of the
// environment is AS page(page). It implements dialect.JSONSourceColumnNamer.
func (d *Dialect) NamesJSONSourceColumn() bool { return true }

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

// ParenthesizeJSONAccessRightOperand reports true for ||, ~ and ->. It
// implements dialect.JSONAccessRightOperandParenthesizer. PostgreSQL gives
// ||, ~ and the JSON operators -> and ->> one precedence, grouped left to
// right, so 'x' || page->>'title' is ('x' || page)->>'title', and the key
// page->tree->>'a' is (page->tree)->>'a'.
func (d *Dialect) ParenthesizeJSONAccessRightOperand(operator string) bool {
	return operator == "||" || operator == "~" || operator == "->"
}

// WriteJSONIndexNullTest writes jsonb_typeof(base->'a'->n) = 'null' (json_typeof
// for a json value). It implements dialect.JSONIndexNullTestWriter.
func (d *Dialect) WriteJSONIndexNullTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, index int64) error {
	if isJSONB {
		w.WriteString("jsonb_typeof(")
	} else {
		w.WriteString("json_typeof(")
	}
	if err := writeJSONBIndexGuarded(w, isJSONB, writeBase, path, func() error {
		if err := writeBase(); err != nil {
			return err
		}
		for _, field := range path {
			writeJSONStep(w, field, false)
		}
		w.WriteString("->")
		w.WriteString(strconv.FormatInt(index, 10))
		return nil
	}); err != nil {
		return err
	}
	w.WriteString(") = 'null'")
	return nil
}

// WriteJSONNullTestOf writes jsonb_typeof(<json>) = 'null', json_typeof for a json value. It implements
// dialect.JSONNullTestOfWriter.
func (d *Dialect) WriteJSONNullTestOf(w *strings.Builder, isJSONB bool, writeJSON func() error) error {
	if err := writeJSONTypeof(w, isJSONB, writeJSON); err != nil {
		return err
	}
	w.WriteString(" = 'null'")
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

// WriteJSONNullTest writes jsonb_typeof(base->'a'->'b') = 'null', with
// json_typeof for a json value, whose jsonb functions do not exist. It
// implements dialect.JSONNullTestWriter. ->> gives SQL NULL for a JSON null
// and for a missing key alike; the JSON type tells them apart, and is NULL
// for a missing key (conformance SPEC.md, "Missing keys and JSON null").
func (d *Dialect) WriteJSONNullTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error {
	if isJSONB {
		w.WriteString("jsonb_typeof(")
	} else {
		w.WriteString("json_typeof(")
	}
	if err := writeBase(); err != nil {
		return err
	}
	for _, field := range path {
		writeJSONStep(w, field, false)
	}
	w.WriteString(") = 'null'")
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

// WriteListLength writes CARDINALITY(expr), the length of a list column, which is
// NULL for a NULL list and 0 for an empty one, where ARRAY_LENGTH(expr, 1) is NULL. It implements dialect.ListLengthWriter.
func (d *Dialect) WriteListLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CARDINALITY(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// ListMembershipPropagatesNull returns true: membership in a NULL list column
// is NULL. It implements dialect.ListMembershipNullPropagator.
func (d *Dialect) ListMembershipPropagatesNull() bool { return true }

// CastsIntegerDivisionOperand reports true for an accessor: EXTRACT is a
// numeric on PostgreSQL 14 and later, which / divides exactly, so an accessor
// in an operand of CEL's / of two ints is cast to BIGINT. It implements
// dialect.IntegerDivisionOperandCaster.
func (d *Dialect) CastsIntegerDivisionOperand(kind dialect.IntOperandKind) bool {
	return kind == dialect.IntOperandAccessor || kind == dialect.IntOperandDurationAccessor
}

// WriteNestedListLength writes COALESCE(ARRAY_LENGTH(x, 1), CARDINALITY(x)),
// the length of the first dimension: CARDINALITY counts every scalar of a
// multidimensional array, and ARRAY_LENGTH(x, 1) is NULL for an empty one,
// whose CARDINALITY is 0; both are NULL for a NULL array. It implements
// dialect.NestedListLengthWriter.
func (d *Dialect) WriteNestedListLength(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("COALESCE(ARRAY_LENGTH(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(", 1), CARDINALITY(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString("))")
	return nil
}
