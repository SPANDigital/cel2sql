// Package dialect defines the interface for SQL dialect-specific code generation.
// Each supported database implements this interface to produce correct SQL syntax.
package dialect

import (
	"errors"
	"strings"
	"time"
)

// Name represents a SQL dialect name.
type Name string

// Supported SQL dialect names.
const (
	PostgreSQL Name = "postgresql"
	MySQL      Name = "mysql"
	SQLite     Name = "sqlite"
	DuckDB     Name = "duckdb"
	BigQuery   Name = "bigquery"
	Spark      Name = "spark"
	OpenSearch Name = "opensearch"
)

// ErrUnsupportedFeature indicates that the requested feature is not supported by this dialect.
// cel2sql.ErrUnsupportedDialectFeature is the same value, so errors.Is matches either name.
var ErrUnsupportedFeature = errors.New("unsupported dialect feature")

// Dialect defines the interface for SQL dialect-specific code generation.
// The converter calls these methods at every point where SQL syntax diverges
// between databases. Methods receive a *strings.Builder that shares the
// converter's output buffer, and callback functions for writing sub-expressions.
type Dialect interface {
	// Name returns the dialect name.
	Name() Name

	// --- Literals ---

	// WriteStringLiteral writes a string literal in the dialect's syntax.
	// For PostgreSQL: 'value' with '' escaping.
	WriteStringLiteral(w *strings.Builder, value string)

	// WriteBytesLiteral writes a byte array literal in the dialect's syntax.
	// For PostgreSQL: '\xDEADBEEF'.
	WriteBytesLiteral(w *strings.Builder, value []byte) error

	// WriteParamPlaceholder writes a parameter placeholder.
	// For PostgreSQL: $1, $2. For MySQL: ?, ?. For BigQuery: @p1, @p2.
	WriteParamPlaceholder(w *strings.Builder, paramIndex int)

	// --- Operators ---

	// WriteStringConcat writes a string concatenation expression.
	// For PostgreSQL: lhs || rhs. For MySQL: CONCAT(lhs, rhs).
	WriteStringConcat(w *strings.Builder, writeLHS, writeRHS func() error) error

	// WriteRegexMatch writes a regex match expression.
	// For PostgreSQL: expr ~ 'pattern' or expr ~* 'pattern'.
	WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, caseInsensitive bool) error

	// WriteLikeEscape writes the LIKE escape clause.
	// For PostgreSQL: ESCAPE E'\\'. For MySQL: ESCAPE '\\'.
	WriteLikeEscape(w *strings.Builder)

	// WriteBooleanFieldPredicate writes a boolean column that is used directly
	// as a predicate: the whole WHERE condition, an operand of AND/OR/NOT or a
	// CASE WHEN condition. Most engines accept the bare column; OpenSearch
	// ignores one, so it spells the comparison out as column = true.
	WriteBooleanFieldPredicate(w *strings.Builder, writeField func() error) error

	// WriteArrayMembership writes an array membership test.
	// For PostgreSQL: elem = ANY(array). For MySQL: JSON_CONTAINS(array, elem).
	WriteArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error

	// --- Type Casting ---

	// WriteCastToNumeric writes a cast to numeric type.
	// For PostgreSQL: ::numeric. For MySQL: CAST(... AS DECIMAL).
	WriteCastToNumeric(w *strings.Builder)

	// WriteTypeName writes a type name for CAST expressions.
	// For PostgreSQL: BOOLEAN, BYTEA, DOUBLE PRECISION, BIGINT, TEXT.
	WriteTypeName(w *strings.Builder, celTypeName string)

	// WriteBoolToInt writes the conversion of a boolean expression to an integer.
	// For PostgreSQL: CAST(expr AS INTEGER), because boolean does not cast to bigint.
	WriteBoolToInt(w *strings.Builder, writeExpr func() error) error

	// WriteBoolToString writes the conversion of a boolean expression to the
	// strings 'true' and 'false', as CEL's string(bool) gives. A NULL expression
	// must give NULL, never 'false'.
	//
	// For PostgreSQL: CAST(expr AS TEXT). A dialect without a boolean type, where
	// that cast gives '1' and '0', writes
	// CASE WHEN expr THEN 'true' WHEN NOT expr THEN 'false' END, which is NULL
	// for NULL. writeNot writes the negated expression, "NOT expr". It is nil
	// when the expression cannot be NULL, as a boolean literal cannot; the
	// dialect may then write the shorter CASE WHEN expr THEN 'true' ELSE 'false' END.
	WriteBoolToString(w *strings.Builder, writeExpr, writeNot func() error) error

	// WriteStringLength writes the length of a string expression in characters,
	// as CEL's size() counts it. For PostgreSQL: LENGTH(expr).
	WriteStringLength(w *strings.Builder, writeExpr func() error) error

	// WriteEpochExtract writes extraction of epoch from a timestamp.
	// For PostgreSQL: EXTRACT(EPOCH FROM expr)::bigint.
	WriteEpochExtract(w *strings.Builder, writeExpr func() error) error

	// WriteTimestampCast writes a cast to timestamp type.
	// For PostgreSQL: CAST(expr AS TIMESTAMP WITH TIME ZONE).
	WriteTimestampCast(w *strings.Builder, writeExpr func() error) error

	// --- Arrays ---

	// WriteArrayLiteralOpen writes the opening of an array literal.
	// For PostgreSQL: ARRAY[. For DuckDB: [.
	WriteArrayLiteralOpen(w *strings.Builder)

	// WriteArrayLiteralClose writes the closing of an array literal.
	// For PostgreSQL: ]. For DuckDB: ].
	WriteArrayLiteralClose(w *strings.Builder)

	// WriteArrayLength writes an array length expression.
	// For PostgreSQL: COALESCE(ARRAY_LENGTH(expr, dimension), 0).
	WriteArrayLength(w *strings.Builder, dimension int, writeExpr func() error) error

	// WriteListIndex writes a list index expression.
	// For PostgreSQL: array[index + 1] (1-indexed).
	WriteListIndex(w *strings.Builder, writeArray func() error, writeIndex func() error) error

	// WriteListIndexConst writes a constant list index.
	// For PostgreSQL: array[idx+1] (converts 0-indexed to 1-indexed).
	WriteListIndexConst(w *strings.Builder, writeArray func() error, index int64) error

	// WriteEmptyTypedArray writes an empty typed array literal.
	// For PostgreSQL: ARRAY[]::text[].
	WriteEmptyTypedArray(w *strings.Builder, typeName string)

	// --- JSON ---

	// WriteJSONFieldAccess writes JSON field access.
	// For PostgreSQL: base->>'field' (text) or base->'field' (json).
	// For SQLite: json_extract(base, '$.field').
	// writeBase writes the base expression; the dialect wraps or appends as needed.
	WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, isFinal bool) error

	// WriteJSONExistence writes a JSON key existence check.
	// For PostgreSQL (JSONB): ? 'key'. For PostgreSQL (JSON): ->'key' IS NOT NULL.
	WriteJSONExistence(w *strings.Builder, isJSONB bool, fieldName string, writeBase func() error) error

	// WriteJSONArrayElements writes a call to extract JSON array elements.
	// For PostgreSQL: jsonb_array_elements(expr) or json_array_elements(expr).
	WriteJSONArrayElements(w *strings.Builder, isJSONB bool, asText bool, writeExpr func() error) error

	// WriteJSONArrayLength writes a JSON array length expression.
	// For PostgreSQL: jsonb_array_length(expr), without COALESCE: the length of
	// an empty JSON array is 0, and a missing one stays NULL.
	WriteJSONArrayLength(w *strings.Builder, writeExpr func() error) error

	// WriteJSONExtractPath writes a JSON path extraction function.
	// For PostgreSQL: jsonb_extract_path(root, 'seg1', 'seg2').
	WriteJSONExtractPath(w *strings.Builder, pathSegments []string, writeRoot func() error) error

	// WriteJSONArrayMembership writes a JSON array membership test for the IN operator.
	// The dialect owns the complete boolean predicate, emitting both the element
	// and the array expressions.
	// For PostgreSQL: elem = ANY(ARRAY(SELECT jsonb_func(arr))).
	WriteJSONArrayMembership(w *strings.Builder, jsonFunc string, writeElem func() error, writeArray func() error) error

	// WriteNestedJSONArrayMembership writes a nested JSON array membership test.
	// The dialect owns the complete boolean predicate, emitting both the element
	// and the array expressions.
	// For PostgreSQL: elem = ANY(ARRAY(SELECT jsonb_array_elements_text(arr))).
	WriteNestedJSONArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error

	// --- Timestamps ---

	// WriteDuration writes a duration/interval literal.
	// For PostgreSQL: INTERVAL N UNIT.
	WriteDuration(w *strings.Builder, value int64, unit string)

	// WriteInterval writes an INTERVAL expression from a variable.
	// For PostgreSQL: INTERVAL expr UNIT.
	WriteInterval(w *strings.Builder, writeValue func() error, unit string) error

	// WriteExtract writes a timestamp field extraction expression.
	// Handles DOW conversion, Month/DOY adjustment, and timezone support.
	WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error

	// WriteTimestampArithmetic writes timestamp arithmetic.
	// For PostgreSQL: timestamp +/- interval.
	WriteTimestampArithmetic(w *strings.Builder, op string, writeTS, writeDur func() error) error

	// --- String Functions ---

	// WriteContains writes a string contains expression.
	// For PostgreSQL: POSITION(needle IN haystack) > 0.
	WriteContains(w *strings.Builder, writeHaystack, writeNeedle func() error) error

	// WriteSplit writes a string split expression.
	// For PostgreSQL: regexp_split_to_array(string, '***=' || delimiter).
	WriteSplit(w *strings.Builder, writeStr, writeDelim func() error) error

	// WriteSplitWithLimit writes a string split expression with a limit of 2
	// or more: at most limit pieces, the last holding the rest of the string,
	// as CEL's split(delimiter, limit). The converter calls it only for a
	// literal limit of 2 or more; a negative limit is WriteSplit, and 0 and 1
	// are written by the converter (conformance SPEC.md, "Splitting a string").
	// For PostgreSQL: CASE WHEN CARDINALITY(A) > n THEN (A)[1:n-1] ||
	// ARRAY_TO_STRING((A)[n:], delimiter) ELSE A END, with A the
	// regexp_split_to_array of the string (see WriteSplit).
	WriteSplitWithLimit(w *strings.Builder, writeStr, writeDelim func() error, limit int64) error

	// WriteJoin writes an array join expression.
	// For PostgreSQL: ARRAY_TO_STRING(array, delimiter, '').
	WriteJoin(w *strings.Builder, writeArray, writeDelim func() error) error

	// --- Comprehensions ---

	// WriteIterVarRef writes a reference to a comprehension's iteration
	// variable, given the alias the source was bound to.
	//
	// The alias is the whole value where the source is an UNNEST-style
	// binding, which is why the default implementation writes it unchanged.
	// Where the source is a table-valued function it is not: SQLite's
	// json_each yields rows of key, value, type and more, so a comparison
	// against the array's element has to name the column that holds it.
	//
	// No flag for which source bound it: a dialect writes both of them, so it
	// already knows. SQLite renders json_each for either, MySQL renders
	// JSON_TABLE with a value column for either, and DuckDB's UNNEST binds
	// the element itself.
	WriteIterVarRef(w *strings.Builder, alias string) error

	// WriteComprehensionExists wraps a comprehension's existential subquery.
	// writeBody writes everything between FROM and the subquery's closing
	// paren: the source, its alias, and the predicate's WHERE clause.
	//
	// Most dialects write EXISTS (SELECT 1 FROM <body>). MySQL cannot: its
	// 8.x optimizer turns a correlated EXISTS into a semijoin and loses the
	// correlation to a JSON_TABLE source, silently matching nothing, so it
	// writes (SELECT COUNT(*) FROM <body>) > 0 instead.
	WriteComprehensionExists(w *strings.Builder, writeBody func() error) error

	// WriteComprehensionNotExists is WriteComprehensionExists negated: NOT
	// EXISTS (SELECT 1 FROM <body>) for most dialects, (SELECT COUNT(*) FROM
	// <body>) = 0 for MySQL.
	WriteComprehensionNotExists(w *strings.Builder, writeBody func() error) error

	// WriteUnnest writes the UNNEST source for comprehensions.
	// For PostgreSQL: UNNEST(array). For MySQL: JSON_TABLE(...).
	WriteUnnest(w *strings.Builder, writeSource func() error) error

	// WriteArraySubqueryOpen writes the prefix before the transform expression
	// in an array-building subquery.
	// For PostgreSQL: "ARRAY(SELECT ". For SQLite: "(SELECT json_group_array(".
	WriteArraySubqueryOpen(w *strings.Builder)

	// WriteArraySubqueryExprClose writes the suffix after the transform expression
	// and before FROM in an array-building subquery.
	// For PostgreSQL: "" (nothing). For SQLite: ")".
	WriteArraySubqueryExprClose(w *strings.Builder)

	// --- Struct ---

	// WriteStructOpen writes the opening of a struct/row literal.
	// For PostgreSQL: ROW(. For BigQuery: STRUCT(.
	WriteStructOpen(w *strings.Builder)

	// WriteStructClose writes the closing of a struct/row literal.
	// For PostgreSQL: ). For BigQuery: ).
	WriteStructClose(w *strings.Builder)

	// --- Validation ---

	// MaxIdentifierLength returns the maximum identifier length for this dialect.
	// For PostgreSQL: 63. For MySQL: 64. For SQLite: unlimited (0).
	MaxIdentifierLength() int

	// ValidateFieldName validates a field name for this dialect.
	ValidateFieldName(name string) error

	// ReservedKeywords returns the set of reserved SQL keywords for this dialect.
	ReservedKeywords() map[string]bool

	// --- Regex ---

	// ConvertRegex converts an RE2 regex pattern to the dialect's native format.
	// Returns: (convertedPattern, caseInsensitive, error).
	ConvertRegex(re2Pattern string) (pattern string, caseInsensitive bool, err error)

	// SupportsRegex indicates whether this dialect supports regex matching.
	SupportsRegex() bool

	// --- Capabilities ---

	// SupportsNativeArrays indicates whether this dialect has native array types.
	SupportsNativeArrays() bool

	// SupportsJSONB indicates whether this dialect has a distinct JSONB type.
	SupportsJSONB() bool

	// SupportsIndexAnalysis indicates whether index analysis is supported.
	SupportsIndexAnalysis() bool

	// SupportsSubqueryExpressions indicates whether a subquery may appear as a
	// value expression: ARRAY(SELECT …), (SELECT collect_list(…)) or
	// (SELECT COUNT(*) …) = 1. The filter, map and exists_one comprehensions
	// are written in that form, so the converter rejects them for dialects
	// that only allow a subquery inside an EXISTS or IN predicate.
	SupportsSubqueryExpressions() bool
}

// BytesLengthWriter is an optional interface for a dialect whose length of a
// bytes value is not LENGTH(expr). The converter uses it for CEL size() of a
// bytes value, chosen by the checked CEL type; a dialect that does not
// implement it gets LENGTH(expr), which counts bytes for a binary value on
// PostgreSQL, MySQL, SQLite, BigQuery and Spark. DuckDB implements it, since it
// has no LENGTH for a BLOB.
type BytesLengthWriter interface {
	// WriteBytesLength writes the length of a bytes expression in bytes.
	// For DuckDB: octet_length(expr).
	WriteBytesLength(w *strings.Builder, writeExpr func() error) error
}

// SplitLengthWriter is an optional interface for a dialect whose length of the
// array a string split gives is not what WriteArrayLength writes. The split of
// a NULL string is NULL, and CEL fails on null.split(...), so its length must
// stay NULL: WriteArrayLength's COALESCE(..., 0) made it 0, and
// name.split(" ").size() == 0 would then select a row whose name is NULL
// (conformance SPEC.md, "Splitting a string"). The converter uses it for CEL
// size() of a split(); a dialect that does not implement it gets
// WriteArrayLength, which is right where that writes no COALESCE (BigQuery's
// ARRAY_LENGTH).
type SplitLengthWriter interface {
	// WriteSplitLength writes the length of the array that writeSplit writes,
	// a split of a string: NULL for a NULL array and 0 for an empty one. For
	// PostgreSQL: CARDINALITY(expr), as ARRAY_LENGTH(expr, 1) is NULL for an
	// empty array.
	WriteSplitLength(w *strings.Builder, writeSplit func() error) error
}

// IntervalArithmeticWriter is an optional interface for a dialect whose sum
// or difference of a date, time, datetime or timestamp and an interval
// (interval(n, UNIT) of the SQL date types) is not x + interval or
// x - interval. SQLite has no interval type: the interval is a modifier of
// date(), time() or datetime(), chosen by the type of x (conformance SPEC.md,
// "Intervals"). A dialect that does not implement it gets x + interval, or
// DATE_ADD and DATE_SUB through WriteTimestampArithmetic on a search-query
// dialect.
type IntervalArithmeticWriter interface {
	// WriteIntervalArithmetic writes writeValue op writeInterval, with op "+"
	// or "-". valueType is the type of the value: "DATE", "TIME", "DATETIME"
	// or "TIMESTAMP". The interval is always the second operand.
	WriteIntervalArithmetic(w *strings.Builder, op, valueType string, writeValue, writeInterval func() error) error
}

// TypedBytesLiteralWriter is an optional interface for a dialect whose bytes
// literal from WriteBytesLiteral is binary only when something else gives it a
// type, as a comparison with a binary column does. On PostgreSQL and DuckDB an
// untyped '\x...' is text. The converter uses it where nothing else gives the
// literal a type, which is the operand of size(); a dialect that does not
// implement it gets WriteBytesLiteral there, which is right for a literal that
// is binary by itself (X'...' on MySQL, SQLite and Spark, b"..." on BigQuery).
type TypedBytesLiteralWriter interface {
	// WriteTypedBytesLiteral writes a byte array literal that is a binary
	// value by itself. For PostgreSQL: '\x...'::bytea.
	WriteTypedBytesLiteral(w *strings.Builder, value []byte) error
}

// TypedBytesParamWriter is the counterpart of TypedBytesLiteralWriter for
// ConvertParameterized, for a dialect where a bound bytes parameter takes its
// type from the statement rather than from the value. PostgreSQL resolves
// LENGTH($1) to LENGTH(text), so a placeholder that nothing else gives a type
// must be cast to bytea there. A dialect that does not implement it writes the
// placeholder alone, and the driver binds the []byte as a binary value.
type TypedBytesParamWriter interface {
	// WriteTypedBytesParam writes a bound bytes parameter that is a binary
	// value by itself. writePlaceholder writes the placeholder.
	// For PostgreSQL: $1::bytea.
	WriteTypedBytesParam(w *strings.Builder, writePlaceholder func())
}

// ListIndexOperandParenthesizer is an optional interface for a dialect on
// which a subscript may follow only a column reference or a parenthesized
// expression. On PostgreSQL ARRAY[1, 2, 3][1] and STRING_TO_ARRAY(s, ',')[1]
// are syntax errors; (ARRAY[1, 2, 3])[1] is not. A dialect that implements it
// and returns true gets the indexed list in parentheses whenever it is not a
// variable or a field; a dialect that does not implement it gets them only
// around an operator expression, which every dialect needs.
type ListIndexOperandParenthesizer interface {
	// ParenthesizeListIndexOperand reports whether an indexed list that is
	// not a variable or a field must be written in parentheses.
	ParenthesizeListIndexOperand() bool
}

// UnnestAliasWriter is an optional interface for a dialect whose alias after
// a comprehension's UNNEST source is not " AS <alias>". On DuckDB before 2.0,
// UNNEST(list) AS x names a one-column table x, so x is a struct and not the
// element; UNNEST(list) AS _t(x) names the column, and means the element on
// every version. The converter uses it only after UNNEST, never after a JSON
// array source such as json_each, whose rows have several columns (a dialect
// whose JSON array source is an UNNEST writes its alias itself, through
// JSONArraySourceWriter). A dialect
// that does not implement it gets " AS <alias>".
type UnnestAliasWriter interface {
	// WriteUnnestAlias writes the alias of an UNNEST source, including the
	// leading space. For DuckDB: " AS _t(x)".
	WriteUnnestAlias(w *strings.Builder, alias string)
}

// JSONPathAccessWriter is an optional interface for a dialect that writes a
// nested JSON field access as one expression, rather than as the chain of
// WriteJSONFieldAccess steps the converter otherwise builds. MySQL allows ->
// and ->> only directly after a column, so a.b.c must be a->>'$.b.c'; DuckDB
// before and after 2.0 reads a->'b'->>'c' = 'v' differently, so the chain is
// written in parentheses.
type JSONPathAccessWriter interface {
	// WriteJSONPathAccess writes the access of path, one or more field names
	// in order, below the JSON value that writeBase writes. isFinal is true
	// when the result is compared or returned as text (->> on PostgreSQL),
	// false when it is used as JSON, such as the source of an array
	// membership test.
	WriteJSONPathAccess(w *strings.Builder, writeBase func() error, path []string, isFinal bool) error
}

// JSONListIndexWriter is an optional interface for a dialect that can read
// an element of a list held in JSON by a constant index, as a step of the JSON
// path read as text, as a field is: doc.labels[0] is doc->'labels'->>0 on
// PostgreSQL and doc->>'$.labels[0]' on MySQL (conformance SPEC.md, "JSON
// lists", An index). A dialect that does not implement it indexes the list
// with WriteListIndexConst.
type JSONListIndexWriter interface {
	// WriteJSONListIndex writes, as text, the element at index of the list
	// read by the fields of path, zero or more in order, below the JSON value
	// that writeBase writes.
	WriteJSONListIndex(w *strings.Builder, writeBase func() error, path []string, index int64) error
}

// JSONListIndexTypedWriter is an optional interface for a JSONListIndexWriter
// whose read of an element differs between PostgreSQL's jsonb and json
// values. jsonb's ->> with an integer reads a scalar as a list of one
// ('"x"'::jsonb->>0 is x), where CEL fails, so on jsonb the read is made
// only where the list indexed is an array (conformance SPEC.md, "JSON key
// chains", An index reads only a list). Where a dialect implements it the
// converter calls it in place of WriteJSONListIndex.
type JSONListIndexTypedWriter interface {
	// WriteJSONListIndexTyped writes what WriteJSONListIndex writes, isJSONB
	// false for a PostgreSQL json value.
	WriteJSONListIndexTyped(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, index int64) error
}

// JSONDynMembershipWriter is an optional interface for a dialect that can
// write membership in a JSON value whose type the schema does not give (a
// dyn value: a dyn variable, a JSON column of a row, a key of either, an
// element read at a list index), and in a map held in JSON. In CEL in over a
// map tests its keys, over a list its elements, and fails over any other
// value, so the membership is a CASE on the value's JSON type, NULL for any
// other type and a missing value (conformance SPEC.md, "JSON lists",
// Membership in a dyn value). The key sought is a value, never written into a
// path, so it need not be a plain name. A dialect that does not implement it
// gets the membership of a JSON list.
type JSONDynMembershipWriter interface {
	// WriteJSONDynMembership writes the membership of the value writeKey
	// writes in the JSON value at path (zero or more segments, a list
	// index step among them) below the JSON value writeBase writes: the
	// elements where it is an array, the keys where it is an object. With
	// coalesce, the list's test is COALESCE(<test>, FALSE), false for a
	// list that holds a JSON null and not the value. isJSONB is false for a
	// PostgreSQL json value. For PostgreSQL: CASE jsonb_typeof(X) WHEN
	// 'array' THEN 'q' = ANY(ARRAY(SELECT jsonb_array_elements_text(X))) WHEN
	// 'object' THEN X->'q' IS NOT NULL END. outerKey says the value sought
	// names a column that a subquery over X could read instead, such as
	// key or value: a dialect whose test reads X in a subquery writes the
	// value outside it (JSONOuterMembershipWriter). nullableKey says the
	// value sought is a column that may be NULL, away from the top of a
	// condition: CEL's null is in no object, so a dialect whose key test is
	// NULL for a NULL key coalesces it to FALSE (MySQL's MEMBER OF, DuckDB's
	// list_contains).
	WriteJSONDynMembership(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, writeKey func() error, coalesce, outerKey, nullableKey bool) error
	// WriteJSONMapKeyMembership writes the test that the key writeKey
	// writes is a key of the map held in JSON at path below writeBase's
	// value, NULL where that value is not an object. For PostgreSQL:
	// CASE WHEN jsonb_typeof(X) = 'object' THEN X->'q' IS NOT NULL END.
	// outerKey and nullableKey are as for WriteJSONDynMembership.
	WriteJSONMapKeyMembership(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, writeKey func() error, outerKey, nullableKey bool) error
}

// JSONOuterMembershipWriter is an optional interface for a dialect whose
// membership in a JSON array, or in the keys of a JSON object, reads X in a
// subquery (SQLite's and DuckDB's json_each), where a column the value sought
// names, key or value, would be read as a column of json_each. The converter
// uses it where the value names such a column.
type JSONOuterMembershipWriter interface {
	// WriteJSONOuterMembership writes the membership with the value
	// evaluated outside the subquery, false for a NULL value as the
	// subquery's EXISTS is: for SQLite COALESCE(v IN (SELECT value FROM
	// json_each(X)), FALSE), and SELECT key where ofKeys.
	WriteJSONOuterMembership(w *strings.Builder, writeElem, writeX func() error, ofKeys bool) error
}

// JSONMapKeyMembershipCall is an optional interface for a
// JSONDynMembershipWriter whose WriteJSONMapKeyMembership writes a function
// call, which NOT takes without parentheses: Spark's
// NOT map_contains_key(...).
type JSONMapKeyMembershipCall interface {
	// JSONMapKeyMembershipIsCall reports whether WriteJSONMapKeyMembership
	// writes a function call.
	JSONMapKeyMembershipIsCall() bool
}

// JSONPathAccessTypedWriter is an optional interface for a
// JSONPathAccessWriter whose access differs between PostgreSQL's jsonb and
// json values: on jsonb a read through a list index that is the last step of
// the path, or that another index follows, is made only where the list
// indexed is an array (conformance SPEC.md, "JSON key chains", An index reads
// only a list). Where a dialect implements it the converter calls it in
// place of WriteJSONPathAccess.
type JSONPathAccessTypedWriter interface {
	// WriteJSONPathAccessTyped writes what WriteJSONPathAccess writes,
	// isJSONB false for a PostgreSQL json value.
	WriteJSONPathAccessTyped(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, isFinal bool) error
}

// JSONAccessOperandParenthesizer is an optional interface for a dialect on
// which a JSON field access must be written in parentheses when it is an
// operand of an operator and something may stand to its left in the same
// expression. DuckDB before 2.0 parses -> and ->> with lower precedence than
// whatever stands to their left: age > 30 AND page->>'title' = 'test' is read
// with age > 30 AND page as the left operand of ->>, and 'test' =
// page->>'title' as ('test' = page)->>'title'. A dialect that does not
// implement it gets the access bare.
//
// The converter asks only about an access that is the direct operand of an
// operator: of a comparison, IN, LIKE, arithmetic or concatenation. It leaves
// the access bare where nothing can precede it: as the left operand of a
// comparison that is a whole condition (the whole WHERE condition, a CASE
// WHEN condition, a comprehension's WHERE clause) or the whole of a
// parenthesized group, such as the operand of NOT. An access that is a
// function argument begins its own expression and is never asked about.
type JSONAccessOperandParenthesizer interface {
	// ParenthesizeJSONAccessOperand reports whether the access of path below
	// a JSON value, as WriteJSONPathAccess or WriteJSONFieldAccess writes it,
	// must be put in parentheses as such an operand. isFinal is as for
	// WriteJSONPathAccess. A dialect returns false for an access that it
	// already writes in parentheses.
	ParenthesizeJSONAccessOperand(path []string, isFinal bool) bool
}

// RegexMatchExprWriter is an optional interface for a dialect whose match
// against a pattern that is not a literal, such as a column, is not
// "target ~ pattern". Such a pattern is passed to the engine unchanged: it
// cannot be converted or checked the way WriteRegexMatch's literal is. A
// dialect that does not implement it gets the PostgreSQL operator ~, so every
// dialect whose regex match is not ~ implements it with the operator or
// function that its WriteRegexMatch uses.
type RegexMatchExprWriter interface {
	// WriteRegexMatchExpr writes a match of the target against the pattern
	// expression that writePattern writes.
	// For MySQL: target REGEXP pattern. For DuckDB: regexp_matches(target, pattern).
	WriteRegexMatchExpr(w *strings.Builder, writeTarget, writePattern func() error) error
}

// ListConcatWriter is an optional interface for a dialect on which two lists
// are not joined with ||. On MySQL a list is a JSON array and || is logical
// OR, so [1] + [2, 3] is JSON_MERGE_PRESERVE(JSON_ARRAY(1), JSON_ARRAY(2, 3)).
// A dialect that does not implement it gets lhs || rhs.
type ListConcatWriter interface {
	// WriteListConcat writes the list that holds the elements of the list
	// writeLHS writes followed by those of the list writeRHS writes. Each is
	// written as a whole function argument, never in parentheses.
	WriteListConcat(w *strings.Builder, writeLHS, writeRHS func() error) error
}

// NumericCastWriter is an optional interface for a dialect whose conversion of
// a JSON value to a number is not "(expr)" followed by WriteCastToNumeric. A
// JSON value whose CEL type is a number is extracted as text, and is converted
// wherever it is compared or is an operand of arithmetic. BigQuery has no ::
// cast, so it writes CAST(expr AS FLOAT64). A dialect that does not implement
// it gets "(expr)" and then WriteCastToNumeric: (expr)::numeric on PostgreSQL,
// (expr) + 0 on MySQL.
type NumericCastWriter interface {
	// WriteNumericCast writes the number that the text writeExpr writes holds.
	// For BigQuery: CAST(expr AS FLOAT64).
	WriteNumericCast(w *strings.Builder, writeExpr func() error) error
}

// JSONArraySourceWriter is an optional interface for a dialect whose source
// for a comprehension over a JSON array is not WriteJSONArrayElements followed
// by " AS <alias>". On DuckDB json_each(x) AS t binds t to the row of
// json_each, a struct, so the array is cast to a list and unnested, which binds
// the element on every version: UNNEST(CAST(x AS VARCHAR[])) AS _t(t).
type JSONArraySourceWriter interface {
	// WriteJSONArraySource writes the source of a comprehension over the JSON
	// array that writeArray writes, and the alias that binds each element to
	// alias. asText is true when the elements are read as text, as
	// WriteJSONArrayElements's asText.
	WriteJSONArraySource(w *strings.Builder, asText bool, writeArray func() error, alias string) error
}

// JSONSourceColumnNamer is an optional interface for a dialect whose
// function over the elements of a JSON array names its column apart from its
// alias, so that a name in the comprehension's predicate may find a column of
// the outer row instead. On PostgreSQL jsonb_array_elements_text names its
// column value, and AS page names only the row: page = 'x' found the outer
// jsonb column page. Where the iteration variable has the name of a variable
// of the environment, the alias names the column too, AS page(page)
// (conformance SPEC.md, "JSON lists", An iteration variable with the name of
// a variable).
type JSONSourceColumnNamer interface {
	// NamesJSONSourceColumn reports whether such an alias names the column.
	NamesJSONSourceColumn() bool
}

// JSONAccessRightOperandParenthesizer is an optional interface for a dialect
// on which a JSON field access must be written in parentheses when it is the
// right operand of string concatenation or of a regex match against a pattern
// that is not a literal. On PostgreSQL ||, ~ and ->> have the same precedence
// and group left to right, so 'x' || page->>'title' is ('x' || page)->>'title'.
// The left operand needs none: page->>'title' || 'x' groups as intended. A
// dialect that does not implement it gets the access bare there, unless
// JSONAccessOperandParenthesizer asks for parentheses.
type JSONAccessRightOperandParenthesizer interface {
	// ParenthesizeJSONAccessRightOperand reports whether a JSON access that is
	// the right operand of operator, "||" or "~" as the converter writes
	// them, must be put in parentheses.
	ParenthesizeJSONAccessRightOperand(operator string) bool
}

// LikePatternConcatWriter is an optional interface for a dialect on which the
// LIKE pattern that startsWith and endsWith build from a value that is not a
// literal cannot be joined to '%' with ||. On MySQL || is logical OR, so
// the pattern is CONCAT(REPLACE(...), '%'). A dialect that does not implement
// it gets pattern || '%' and '%' || pattern.
type LikePatternConcatWriter interface {
	// WriteLikePatternConcat writes the string writeLHS writes followed by the
	// string writeRHS writes.
	WriteLikePatternConcat(w *strings.Builder, writeLHS, writeRHS func() error) error
}

// StringPositionWriter is an optional interface for a dialect without the
// syntax POSITION(needle IN haystack). The converter uses it for indexOf and
// lastIndexOf. SQLite reads POSITION(x IN name) as a subquery of a table
// named name, so it writes INSTR(haystack, needle); BigQuery writes
// STRPOS(haystack, needle). A dialect that does not implement it gets
// POSITION(needle IN haystack).
type StringPositionWriter interface {
	// WriteStringPosition writes the 1-based position of the first occurrence
	// of the string writeNeedle writes in the string writeHaystack writes, 0
	// when there is none.
	WriteStringPosition(w *strings.Builder, writeHaystack, writeNeedle func() error) error
}

// StringReverseWriter is an optional interface for a dialect whose reversal
// of a string is not REVERSE(expr), or which has none. The converter uses it
// for reverse and lastIndexOf. SQLite has no REVERSE function, so it returns
// ErrUnsupportedFeature. A dialect that does not implement it gets
// REVERSE(expr).
type StringReverseWriter interface {
	// WriteStringReverse writes the string that writeExpr writes, reversed.
	WriteStringReverse(w *strings.Builder, writeExpr func() error) error
}

// SubstringBoundWriter is an optional interface for a dialect whose SUBSTRING
// does not take every integer type as its position and length. PostgreSQL
// declares SUBSTRING(text, integer [, integer]) only, and a CEL int is bigint,
// which does not convert to integer implicitly ("function substring(text,
// bigint, bigint) does not exist"): a bigint column, or an int bound as a
// parameter, fails there. The converter calls it for each position or length
// term of SUBSTRING that is not an integer literal (substring, charAt, and
// indexOf and lastIndexOf with an offset). A dialect that does not implement
// it gets the expression as it stands.
type SubstringBoundWriter interface {
	// WriteSubstringBound writes the integer that writeExpr writes as a
	// position or length term of SUBSTRING. For PostgreSQL: CAST(expr AS
	// INTEGER), which also keeps an expression of several terms in one piece.
	WriteSubstringBound(w *strings.Builder, writeExpr func() error) error
}

// ListSubquerySourceWriter is an optional interface for a dialect on which the
// list that a map or filter comprehension builds cannot be the source of
// another comprehension as the subquery that WriteArraySubqueryOpen begins. On
// MySQL a subquery inside the argument of JSON_TABLE does not see the columns
// of the row, so string_list.map(x, x + "!").exists(y, ...) fails ("Unknown
// column 'string_list' in 'a table function argument'"). Such a dialect writes
// the elements as a derived table instead, one row per element, whose rows
// WriteIterVarRef reads. A dialect that does not implement it gets the array
// subquery inside WriteUnnest.
type ListSubquerySourceWriter interface {
	// WriteListSubquerySource writes, as a comprehension source, the rows of
	// the subquery that selects the element writeElement writes from the
	// source and condition that writeFrom writes (everything after FROM). The
	// converter writes the alias after it. For MySQL:
	// (SELECT elem AS value FROM <from>).
	WriteListSubquerySource(w *strings.Builder, writeElement, writeFrom func() error) error
}

// JSONTypeWriter is an optional interface for a dialect with two JSON types
// whose functions do not take each other's values, as PostgreSQL's json and
// jsonb: jsonb_extract_path, jsonb_array_length and jsonb_array_elements_text
// take only jsonb ("function jsonb_extract_path(json, ...) does not exist"),
// and the json_ functions only json. WriteJSONExtractPath,
// WriteJSONArrayLength and WriteNestedJSONArrayMembership cannot be told which
// type the value is, so on such a dialect they write the jsonb form. Where the
// dialect implements this interface, the converter calls it in their place
// and says whether the JSON value is jsonb.
type JSONTypeWriter interface {
	// WriteJSONExtractPathTyped writes the test that the path of
	// pathSegments is present in the JSON value writeRoot writes, as
	// WriteJSONExtractPath does. A key whose value is JSON null is present.
	WriteJSONExtractPathTyped(w *strings.Builder, isJSONB bool, pathSegments []string, writeRoot func() error) error

	// WriteJSONArrayLengthTyped writes the length of the JSON array
	// writeExpr writes, as WriteJSONArrayLength does.
	WriteJSONArrayLengthTyped(w *strings.Builder, isJSONB bool, writeExpr func() error) error

	// WriteNestedJSONArrayMembershipTyped writes the test that the element
	// writeElem writes is in the JSON array writeArray writes, as
	// WriteNestedJSONArrayMembership does.
	WriteNestedJSONArrayMembershipTyped(w *strings.Builder, isJSONB bool, writeElem func() error, writeArray func() error) error
}

// JSONValueMembershipWriter is an optional interface for a dialect whose
// WriteArrayMembership does not give NULL for a NULL element. A JSON value read
// from a document that lacks the key is NULL, where CEL fails, so its
// membership in a list must be NULL too, and so must the negation of that. On
// MySQL WriteArrayMembership writes JSON_OVERLAPS(JSON_ARRAY(elem), list),
// which is false for a NULL element, as JSON_ARRAY(NULL) is [null], and its
// NOT true. Where the dialect implements this interface, the converter calls it
// in place of WriteArrayMembership when the element is a JSON value read as
// text (conformance SPEC.md, "A JSON value in a list"). A dialect that does
// not implement it gets WriteArrayMembership.
type JSONValueMembershipWriter interface {
	// WriteJSONValueMembership writes the test that the JSON value writeElem
	// writes, as text, is in the list writeArray writes. For MySQL:
	// elem MEMBER OF(list).
	WriteJSONValueMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error
}

// JSONNullTestWriter is an optional interface for a dialect that can tell a
// JSON null from a missing key. A field of a JSON value whose CEL type is dyn
// may be JSON null, which CEL compares as null: null == "x" is false and
// null != "x" true. The text the dialect reads it as is NULL there, as for a
// missing key, so the converter tests the JSON type first and writes
// CASE WHEN <test> THEN FALSE ELSE <comparison> END for == and in below the
// top of a condition, and THEN TRUE for != everywhere (conformance SPEC.md,
// "Missing keys and JSON null"). A dialect that does not implement it gets the
// comparison alone.
type JSONNullTestWriter interface {
	// WriteJSONNullTest writes the condition that the JSON value at path below
	// the JSON value writeBase writes is JSON null: TRUE there, and FALSE or
	// NULL for any other value and for a missing key. The value is read as
	// JSON, as has() reads it. isJSONB is false for a PostgreSQL json value.
	// For PostgreSQL: jsonb_typeof(base->'k') = 'null'.
	WriteJSONNullTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error
}

// JSONIndexNullTestWriter is an optional interface for a dialect that can
// tell a JSON null element of a JSON list from a missing one. An element of a
// list whose type says nothing of its elements (a dyn JSON variable, a
// repeated JSON column without an element type) is a dyn value, and an index
// is a step of the JSON path as a key is: it gets the test of
// JSONNullTestWriter (conformance SPEC.md, "Missing keys and JSON null").
// An index past the end, or a missing list, gives a NULL type, so the test is
// not TRUE there. A dialect that does not implement it gets the comparison
// alone.
type JSONIndexNullTestWriter interface {
	// WriteJSONIndexNullTest writes the condition that the element at index
	// of the list read by the fields of path below the JSON value writeBase
	// writes is JSON null. isJSONB is false for a PostgreSQL json value.
	// For PostgreSQL: jsonb_typeof(base->0) = 'null'.
	WriteJSONIndexNullTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, index int64) error
}

// JSONComputedIndexWriter is an optional interface for a dialect that reads
// a JSON list through an index that is not a constant, as a step of the JSON
// path (conformance SPEC.md, "Computed list indexes", An index into a JSON
// list). The index is K, an int that is NULL wherever CEL fails on the index
// itself, written by WriteJSONIntIndex or WriteJSONNumberIndex.
type JSONComputedIndexWriter interface {
	// WriteJSONIntIndex writes K for an index whose CEL type is int:
	// CASE WHEN i BETWEEN 0 AND 2147483647 THEN i END, i written by
	// writeIndex.
	WriteJSONIntIndex(w *strings.Builder, writeIndex func() error) error
	// WriteJSONNumberIndex writes K for an index read from JSON at path
	// below writeBase's value: CASE WHEN <JSON number> THEN CASE WHEN v
	// BETWEEN 0 AND 2147483647 AND v = FLOOR(v) THEN CAST(v AS <int>) END END.
	WriteJSONNumberIndex(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error
	// WriteJSONComputedIndexRead writes form of the read of rest, the keys
	// after the index, below the element K (writeIndex) of the list at list
	// below writeBase's value: for PostgreSQL tree->'rows'->(K)->'a'->>'b'.
	WriteJSONComputedIndexRead(w *strings.Builder, isJSONB bool, writeBase func() error, list []string, writeIndex func() error, rest []string, form JSONComputedIndexForm) error
}

// JSONNullTestOfWriter is an optional interface for a JSONNullTestWriter that
// can test a JSON value given as an expression, rather than as a path below
// a base: the converter writes the test of NULL, the JSON read through a list
// index that reads nothing, keeping the form around it (conformance SPEC.md,
// "JSON key chains", List indexes that read nothing).
type JSONNullTestOfWriter interface {
	// WriteJSONNullTestOf writes the condition that the JSON value writeJSON
	// writes is JSON null, as WriteJSONNullTest writes it for a path. For
	// PostgreSQL: jsonb_typeof(<json>) = 'null'; for Spark
	// is_variant_null(<variant>).
	WriteJSONNullTestOf(w *strings.Builder, isJSONB bool, writeJSON func() error) error
}

// JSONValueNullTestOfWriter is an optional interface for a
// JSONValueNullTestWriter that can write its test of a JSON value given as an
// expression, as JSONNullTestOfWriter does.
type JSONValueNullTestOfWriter interface {
	// WriteJSONValueNullTestOf writes what WriteJSONValueNullTest writes, of
	// the value writeJSON writes.
	WriteJSONValueNullTestOf(w *strings.Builder, isJSONB bool, writeJSON func() error) error
}

// JSONNullTestNullForMissing is an optional interface for a dialect whose
// JSONNullTestWriter test (and JSONIndexNullTestWriter test, where it has
// one) is NULL, not FALSE, for a missing key or an index past the end. Where
// both operands of == or != are values that can be null and one is a dyn
// JSON value, the converter writes the form for two values that can be null
// (see JSONValueNullTestWriter) only on a dialect that implements this
// interface and returns true, or that implements JSONValueNullTestWriter: the
// form is wrong for a test that is FALSE for a missing key. On any other
// dialect the comparison keeps the form it had before (conformance SPEC.md,
// "Missing keys and JSON null", Two values that can be null). The built-in
// dialects other than Spark (which implements JSONValueNullTestWriter) and
// OpenSearch implement it.
type JSONNullTestNullForMissing interface {
	// JSONNullTestIsNullForMissing reports whether the JSON-null tests are
	// NULL for a missing key.
	JSONNullTestIsNullForMissing() bool
}

// JSONNullTestNullForMissingOf is an optional interface that says what
// JSONNullTestNullForMissing says, for the dialect the converter was given.
// The converter asks it in preference to JSONNullTestNullForMissing, passing
// that dialect, so that a type embedding a dialect cannot inherit the answer
// by accident: a wrapper that embeds a built-in dialect and overrides only
// WriteJSONNullTest, with a test that is FALSE for a missing key, would
// otherwise get the form for two values that can be null, and doc.brand !=
// name would select a row with a missing brand and a NULL name. The built-in
// dialects that implement JSONNullTestNullForMissing implement this too, and
// report true only for a dialect of their own concrete type; a wrapper whose
// JSON-null tests are still NULL for a missing key opts in by implementing it
// itself.
type JSONNullTestNullForMissingOf interface {
	// JSONNullTestIsNullForMissingOf reports whether the JSON-null tests of
	// d, the dialect being converted to (the receiver or a type embedding
	// it), are NULL for a missing key.
	JSONNullTestIsNullForMissingOf(d Dialect) bool
}

// JSONValueNullTestWriter is an optional interface for a dialect whose test
// of JSONNullTestWriter (and of JSONIndexNullTestWriter) is FALSE for a
// missing key, where the null test of a value that can be null must be NULL.
// Where both operands of == or != are values that can be null, a dyn JSON
// value or a column, and one is a dyn JSON value, the converter writes
// CASE WHEN Na OR Nb THEN Na AND Nb ELSE a = b END (NOT (Na AND Nb) and !=
// for !=), Na and Nb the null tests of the operands: TRUE for a JSON null,
// FALSE for another value and NULL for a missing key (conformance SPEC.md,
// "Missing keys and JSON null", Two values that can be null). Where the
// dialect implements this interface the converter calls it for those null
// tests in place of JSONNullTestWriter and JSONIndexNullTestWriter. A dialect
// that does not implement it gets those tests where it implements
// JSONNullTestNullForMissing, and otherwise the form from before.
type JSONValueNullTestWriter interface {
	// WriteJSONValueNullTest writes the null test of the JSON value at path
	// below the JSON value writeBase writes. For Spark:
	// schema_of_variant(variant_get(parse_json(base), '$.k')) = 'VOID'.
	WriteJSONValueNullTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string) error
	// WriteJSONIndexValueNullTest writes the null test of the element at
	// index of the list read by the fields of path below the JSON value
	// writeBase writes.
	WriteJSONIndexValueNullTest(w *strings.Builder, isJSONB bool, writeBase func() error, path []string, index int64) error
}

// AnyOfComparisonWriter is an optional interface for a dialect whose
// optimizer may rewrite TRUE IN (SELECT p FROM <elements>) and
// FALSE NOT IN (...), the forms of exists() and all() over a list of objects
// (conformance SPEC.md, "Missing keys and JSON null"), into a semijoin that
// selects other rows. MySQL 8.0 and 8.4 do so for a correlated JSON_TABLE:
// NOT (FALSE NOT IN (SELECT ... FROM JSON_TABLE(product.items, ...) AS i))
// selects nothing. Where CompareAnyOfSubquery returns true, the converter
// writes (<form>) = TRUE in every position but the two the conformance suite
// asserts, TRUE IN directly under NOT and FALSE NOT IN at the top of the
// condition, which run as written, and inside the CASE of a guarded list.
type AnyOfComparisonWriter interface {
	// CompareAnyOfSubquery reports whether an any-of subquery is compared
	// with TRUE.
	CompareAnyOfSubquery() bool
}

// JSONListMembershipNullPropagator is an optional interface for a dialect
// whose membership in a JSON list (WriteNestedJSONArrayMembership, and
// WriteJSONValueMembership for a JSON value) is already NULL where the list or
// the value sought is NULL. A list read from a JSON key is NULL where the key
// is missing, and membership in it must then be NULL below the top of a
// condition, so that its negation selects nothing; where the dialect does not
// implement this interface, or returns false, the converter guards it with
// CASE WHEN <list> IS NOT NULL THEN ... END there (conformance SPEC.md,
// "Missing keys and JSON null").
type JSONListMembershipNullPropagator interface {
	// JSONListMembershipPropagatesNull reports whether membership in a NULL
	// JSON list, and of a NULL JSON value in one, is NULL. True for MySQL's
	// JSON_OVERLAPS and MEMBER OF, and Spark's array_contains.
	JSONListMembershipPropagatesNull() bool
}

// SearchQueryDialect is an optional interface for a dialect whose engine does
// not evaluate a WHERE condition as SQL but translates it to a search query:
// the SQL plugin of OpenSearch. Where SearchQuerySemantics returns true, the
// converter follows the rules that such an engine needs (SPEC.md of the
// conformance suite, "OpenSearch"):
//
//   - NOT c is a must_not query, which also selects a document whose field is
//     missing or null, so a negation is pushed down to the leaves of c: De
//     Morgan's laws, the inverse comparison operator, x != a AND x != b for
//     NOT (x IN (a, b)), IS NULL and IS NOT NULL swapped, and b = false for a
//     boolean column b. For a column x, x = v and NOT x = v are each other's
//     negation, and x != v is NOT x = v, which like CEL's null != v selects a
//     document with no x. ! of an exists() and any other operand of ! fail
//     with ErrUnsupportedFeature.
//   - A comparison with a boolean literal is written x = true, x = false,
//     NOT x = true and NOT x = false, never IS TRUE or IS FALSE, which run on
//     the legacy engine only.
//   - Of the comprehensions only exists() is translated, without a subquery: a
//     comparison of the element with a constant over a multi-valued field is
//     that comparison on the field; over a literal list it is the OR of the
//     predicate for each element; over a list of objects it is a comparison of
//     nested(list.field, list). Everything else fails.
//   - has() on a field of a JSON or map value fails, since a JSON null is not
//     indexed and cannot be told from a missing key.
//   - A boolean literal that is a condition, as the whole condition or an
//     operand of AND, OR or NOT, is 1 = 0 for false and 1 = 1 for true: the
//     plugin drops a bare TRUE or FALSE there. So is membership in, or
//     exists() over, an empty list literal, which is false.
//   - Unary minus of anything but a number literal is 0 - x; a date and an
//     interval are added and subtracted with WriteTimestampArithmetic; format()
//     fails.
//
// A dialect that does not implement it, or returns false, gets SQL semantics.
type SearchQueryDialect interface {
	// SearchQuerySemantics reports whether the engine runs a WHERE condition
	// as a search query.
	SearchQuerySemantics() bool
}

// StringAffixWriter is an optional interface for a dialect on which LIKE does
// not compare exactly. On OpenSearch LIKE ignores case, on a keyword field too,
// so startsWith and endsWith are written with LOCATE. A dialect that does not
// implement it gets s LIKE 'prefix%' and s LIKE '%suffix', with the pattern
// escaped.
type StringAffixWriter interface {
	// WriteStartsWith writes the condition that the string writeString writes
	// begins with the string writePrefix writes, which the dialect takes as it
	// is, not as a pattern. For OpenSearch: LOCATE(prefix, s) = 1.
	WriteStartsWith(w *strings.Builder, writeString, writePrefix func() error) error

	// WriteEndsWith writes the condition that the string writeString writes
	// ends with the string writeSuffix writes. For OpenSearch:
	// LOCATE(REVERSE(suffix), REVERSE(s)) = 1.
	WriteEndsWith(w *strings.Builder, writeString, writeSuffix func() error) error
}

// UniformCaseTypesDialect is an optional interface for a dialect whose CASE
// requires every branch to have the same type, and whose SUBSTRING takes a
// narrower integer type than a CEL int (see SubstringBoundWriter). indexOf with
// an offset adds the offset back to a position found in SUBSTRING, in one
// branch of a CASE whose other branch is -1: on OpenSearch the sum of an
// INTEGER position and a LONG offset is a LONG, and the plugin rejects the
// CASE ("All result types of CASE clause must be the same"). Where
// UniformCaseTypes returns true, the converter writes that offset through
// SubstringBoundWriter as well.
type UniformCaseTypesDialect interface {
	// UniformCaseTypes reports whether every branch of a CASE must have the
	// same type.
	UniformCaseTypes() bool
}

// TimeFromStringWriter is an optional interface for a dialect without a TIME
// type, on which time(s), the SQL TIME of a string, is not CAST(s AS TIME),
// the form every other dialect gets. On SQLite CAST('08:30:00' AS TIME) is the
// number 8, and the time is TIME(s), the text of the time.
type TimeFromStringWriter interface {
	// WriteTimeFromString writes the TIME of the string writeExpr writes.
	// For SQLite: TIME(s).
	WriteTimeFromString(w *strings.Builder, writeExpr func() error) error
}

// TimeIntervalArithmeticWriter is an optional interface for a dialect whose
// sum or difference of a SQL TIME and an interval is not x + interval or
// x - interval (nor, on a search-query dialect, DATE_ADD and DATE_SUB).
// BigQuery's interval operators do not take a TIME; OpenSearch's DATE_ADD of a
// TIME is a TIMESTAMP on the current day (conformance SPEC.md, "Intervals",
// Times). A dialect that implements IntervalArithmeticWriter is not asked.
type TimeIntervalArithmeticWriter interface {
	// WriteTimeIntervalArithmetic writes writeTime op writeInterval, with op
	// "+" or "-". For BigQuery: TIME_ADD(x, interval) and TIME_SUB(x,
	// interval).
	WriteTimeIntervalArithmetic(w *strings.Builder, op string, writeTime, writeInterval func() error) error
}

// NullSafeComparisonWriter is an optional interface for a dialect with a
// null-safe comparison. A NULL column is CEL's null, and null != "a" is true
// and null == "a" false, where SQL's != and = give NULL. The converter writes
// != of a column (a variable, a field of a row-typed variable, or an element
// of a list of scalars) and a literal, a parameter or another column through
// it wherever it is, and == below the top of the condition, where FALSE and
// NULL do not select the same rows (conformance SPEC.md, "NULL columns"). A
// dialect that does not implement it gets the plain operators.
type NullSafeComparisonWriter interface {
	// WriteNullSafeComparison writes writeLHS == writeRHS, or with negate
	// writeLHS != writeRHS, true or false where either side is NULL. For
	// PostgreSQL: x IS NOT DISTINCT FROM v and x IS DISTINCT FROM v; for
	// MySQL: x <=> v and NOT (x <=> v); for SQLite: x IS v and x IS NOT v.
	WriteNullSafeComparison(w *strings.Builder, negate bool, writeLHS, writeRHS func() error) error
}

// GeneratedNameLengthLimiter is an optional interface for a dialect whose
// limit on the length of a name the converter generates for a loop variable,
// an alias, differs from MaxIdentifierLength, which also bounds field names.
// MySQL: 256 characters for an alias, where a column name has 64. A
// generated name longer than the limit has its base truncated to leave room
// for its suffix (conformance SPEC.md, "JSON lists").
type GeneratedNameLengthLimiter interface {
	// MaxGeneratedNameLength returns the limit, 0 for none.
	MaxGeneratedNameLength() int
}

// JSONKeyValidator is an optional interface for a dialect that writes a key
// of a JSON value bare, as a segment of a path that its grammar reads as
// identifiers (OpenSearch: page.update), so that a key meets the rules for a
// field name. A dialect without it writes each key as data inside a quoted
// string or path, and the converter checks only that a key is a plain name:
// no reserved word and no limit on the length of a column applies to it
// (conformance SPEC.md, "Reserved words", JSON keys).
type JSONKeyValidator interface {
	// ValidateJSONKey validates name as a key of a JSON value.
	ValidateJSONKey(name string) error
}

// LoopVariableNameValidator is an optional interface for a dialect that
// validates the name of a CEL loop variable differently from a field name.
// A loop variable is written as a table alias, a column alias or a lambda
// parameter, never as a table column, so its length limit is the dialect's
// limit on an alias (conformance SPEC.md, "Identifier length"). MySQL: 256
// characters, where ValidateFieldName keeps 64, the limit on a column name;
// BigQuery: 300, the same as its limit on a column name; OpenSearch: none,
// where ValidateFieldName keeps 50,000, its limit on a field of a mapping. A
// dialect without it
// validates loop variables with ValidateFieldName.
type LoopVariableNameValidator interface {
	// ValidateLoopVariableName validates name as ValidateFieldName does,
	// but against the dialect's limit on the length of an alias.
	ValidateLoopVariableName(name string) error
}

// NullSafeArrayMembershipDialect is an optional interface for a dialect whose
// membership in a list literal (WriteArrayMembership) is already false for a
// NULL element, as CEL's null in ["a"] is. Below the top of a condition the
// converter otherwise writes the membership of a column as
// CASE WHEN x IS NULL THEN FALSE ELSE <membership> END (conformance SPEC.md,
// "NULL columns"). MySQL's JSON_OVERLAPS(JSON_ARRAY(x), ...) is false for a
// NULL x.
type NullSafeArrayMembershipDialect interface {
	// ArrayMembershipIsNullSafe reports whether membership of a NULL element
	// in a list literal is false.
	ArrayMembershipIsNullSafe() bool
}

// JSONListMembershipCoalescer is an optional interface for a dialect whose
// membership in a JSON list is NULL where the list holds a null and not the
// value sought: PostgreSQL's = ANY, BigQuery's IN UNNEST and Spark's
// array_contains. CEL's "a" in [null, "b"] is false. Where
// CoalesceJSONListMembership returns true, membership in a list read from a
// JSON key, below the top of a condition, is written
// CASE WHEN <list> IS NOT NULL THEN COALESCE(<membership>, FALSE) END, guarded
// also on a dialect that implements JSONListMembershipNullPropagator
// (conformance SPEC.md, "NULL columns").
type JSONListMembershipCoalescer interface {
	// CoalesceJSONListMembership reports whether membership in a JSON list
	// is wrapped in COALESCE(..., FALSE) inside its guard.
	CoalesceJSONListMembership() bool
}

// ListLengthWriter is an optional interface for a dialect whose length of a
// list column is not what WriteArrayLength writes. A NULL list column is CEL's
// null, on which size() fails, so its length must stay NULL: WriteArrayLength's
// COALESCE(..., 0) made it 0, and size(list) == 0 selected a row whose list is
// NULL (conformance SPEC.md, "NULL list columns"). The converter uses it for
// size() of a variable declared as a list of one dimension; a dialect that
// does not implement it gets WriteArrayLength, which is right where that
// writes no COALESCE (BigQuery's ARRAY_LENGTH).
type ListLengthWriter interface {
	// WriteListLength writes the length of the list column writeExpr writes:
	// NULL for a NULL list and 0 for an empty one. For PostgreSQL:
	// CARDINALITY(expr), as ARRAY_LENGTH(expr, 1) is NULL for an empty array.
	WriteListLength(w *strings.Builder, writeExpr func() error) error
}

// NonNullListColumnsDialect is an optional interface for a dialect on which a
// list column is never NULL. BigQuery stores no NULL array: a NULL written to
// an ARRAY column is read back as an empty one. Where ListColumnsAreNeverNull
// returns true the converter does not guard all(), exists(), exists_one() or
// membership over a list column (conformance SPEC.md, "NULL list columns").
type NonNullListColumnsDialect interface {
	// ListColumnsAreNeverNull reports whether a list column is never NULL.
	ListColumnsAreNeverNull() bool
}

// JSONUintDialect is an optional interface for a dialect that writes a JSON
// uint, a value of a map<string,uint> variable, with its own forms. A JSON
// uint may be as large as 2^64 - 1, which no signed 64-bit integer holds and
// a DOUBLE rounds, so it is cast to an exact type wherever it is, compared or
// an operand of arithmetic (conformance SPEC.md, "JSON uints"). A dialect
// that does not implement it casts a JSON uint to its "uint" type name as an
// operand of / or %, and converts it as any JSON number elsewhere.
type JSONUintDialect interface {
	// WriteJSONUintType writes the exact type a JSON uint is cast to, such
	// as NUMERIC or DECIMAL(20, 0), or returns an error wrapping
	// ErrUnsupportedFeature where the dialect cannot read one exactly.
	WriteJSONUintType(w *strings.Builder) error
	// UintDivision returns the form of CEL's / of two uints, as
	// IntegerDivisionDialect.IntegerDivision does for ints, or an error
	// wrapping ErrUnsupportedFeature where the dialect has no exact one.
	UintDivision() (name string, function bool, err error)
}

// UintLiteralWriter is an optional interface for a dialect that writes some
// uint literals other than as their digits: BigQuery's INT64 literal stops at
// 2^63 - 1, and a larger one is NUMERIC '...' (conformance SPEC.md, "JSON
// uints").
type UintLiteralWriter interface {
	// WriteUintLiteral writes the inline uint literal v.
	WriteUintLiteral(w *strings.Builder, v uint64)
}

// DurationAccessorWriter is an optional interface for a dialect that writes
// the accessors of a CEL duration, getHours(), getMinutes(), getSeconds() and
// getMilliseconds(), as the whole number of units in the duration, truncated
// toward zero: 90 minutes is 1 hour, 90 minutes and 5400 seconds. They are not
// the fields of an interval, which EXTRACT gives (conformance SPEC.md,
// "Duration accessors"). A dialect that does not implement it writes the
// accessor with WriteExtract.
type DurationAccessorWriter interface {
	// WriteDurationAccessor writes the number of units, HOUR, MINUTE, SECOND
	// or MILLISECOND, in the duration writeDuration writes. writeDuration
	// takes whether the duration is an operand of an operator, where it is
	// put in parentheses if it is one itself.
	WriteDurationAccessor(w *strings.Builder, unit string, writeDuration func(operand bool) error) error
}

// DurationAccessorMicros returns the number of microseconds in unit, HOUR,
// MINUTE, SECOND or MILLISECOND, for a DurationAccessorWriter that divides a
// length in microseconds.
func DurationAccessorMicros(unit string) int64 {
	switch unit {
	case "HOUR":
		return 3600000000
	case "MINUTE":
		return 60000000
	case "SECOND":
		return 1000000
	}
	return 1000
}

// DurationValuesDialect is an optional interface for a dialect that has no
// value for a duration outside timestamp arithmetic. MySQL has no interval
// value (INTERVAL 10 SECOND > INTERVAL 9 SECOND is a syntax error, and
// updated_at - created_at is a number made of the digits of each value),
// SQLite compares its modifiers as text ('+10 seconds' > '+9 seconds' is
// false), and OpenSearch compares an interval of microseconds wrongly and has
// no - between two timestamps. Where DurationsAreValues returns false the
// converter fails with ErrUnsupportedFeature for a comparison of two durations
// and for the difference of two timestamps (conformance SPEC.md, "Durations
// outside timestamp arithmetic"). A timestamp plus or minus a duration is
// unaffected.
type DurationValuesDialect interface {
	// DurationsAreValues reports whether a duration may be used as a value
	// outside timestamp arithmetic.
	DurationsAreValues() bool
}

// ListMembershipNullPropagator is an optional interface for a dialect whose
// membership in a list column (WriteArrayMembership, or a JSON array
// membership on a dialect that holds a list as JSON) is already NULL for a
// NULL list. Below the top of a condition the converter otherwise guards it,
// CASE WHEN <column> IS NOT NULL THEN ... END, as SQLite's
// x IN (SELECT value FROM json_each(NULL)) and DuckDB's x = ANY(NULL) are
// false (conformance SPEC.md, "NULL list columns"). True for PostgreSQL's
// = ANY, MySQL's JSON_OVERLAPS and Spark's array_contains.
type ListMembershipNullPropagator interface {
	// ListMembershipPropagatesNull reports whether membership in a NULL list
	// column is NULL.
	ListMembershipPropagatesNull() bool
}

// SplitDelimiterQuoter is an optional interface for a dialect whose split
// function reads its delimiter as a regular expression, where CEL's delimiter
// is a plain string. Spark's split(s, d) takes a Java regular expression:
// split('bob@example.com', '.') splits at every character. The converter
// writes a string-literal delimiter as QuoteSplitDelimiter gives it, inline or
// as the bound value, and fails with ErrUnsupportedFeature for a delimiter
// that is not a literal, which cannot be quoted (conformance SPEC.md,
// "Splitting a string").
type SplitDelimiterQuoter interface {
	// QuoteSplitDelimiter returns the pattern that matches delimiter as
	// text. For Spark: a backslash before each of \^$.|?*+()[]{}.
	QuoteSplitDelimiter(delimiter string) string
}

// TimestampOperand is one side of a comparison of two timestamps, as the
// converter hands it to a TimestampComparisonWriter.
type TimestampOperand struct {
	// Write writes the timestamp. For timestamp(s) of a string s, a literal
	// or not, or of a dyn value such as a JSON field, it writes s alone (a
	// literal inline or as a bind placeholder);
	// for any other timestamp, the expression as the dialect otherwise
	// writes it.
	Write func() error
	// Literal reports that the timestamp is timestamp(s) of a string
	// literal, and Text is s.
	Literal bool
	Text    string
	// UnixSeconds reports that the timestamp is timestamp(n) of an int n,
	// the instant n seconds after the Unix epoch, and Write writes n alone
	// (SQLite: julianday(n, 'unixepoch'); conformance SPEC.md, "Timestamps
	// from numbers").
	UnixSeconds bool
	// Moves are the durations or intervals the timestamp is moved by, in
	// order: x + d1 - d2 has two. It is empty for an operand that is not
	// timestamp arithmetic.
	Moves []TimestampMove
}

// TimestampMove is a duration or an interval added to or subtracted from a
// timestamp in a TimestampOperand.
type TimestampMove struct {
	// Op is "+" or "-".
	Op string
	// Write writes the duration or interval, as WriteDuration or
	// WriteInterval does.
	Write func() error
	// Conditional says the move is a conditional of durations, an
	// interval value, which Write writes in parentheses.
	Conditional bool
}

// TimestampComparisonWriter is an optional interface for a dialect that
// compares two timestamps by a value computed from each side rather than as
// they are written. SQLite holds a timestamp as text, which compares as time
// only when both sides have as many digits in their fraction of a second, so
// it compares the julianday() of each side (conformance SPEC.md, "Timestamp
// comparisons on SQLite"). The converter writes each operand of ==, !=, <,
// <=, > and >= whose two sides are timestamps through it, the null-safe forms
// of == and != included.
type TimestampComparisonWriter interface {
	// WriteTimestampComparisonOperand writes one operand of a comparison of
	// two timestamps. It returns ErrUnsupportedFeature for a literal whose
	// fraction the dialect cannot hold.
	WriteTimestampComparisonOperand(w *strings.Builder, operand TimestampOperand) error
}

// TimestampLiteralWriter is an optional interface for a dialect whose
// timestamp(s) of a string literal depends on the literal's fraction of a
// second. MySQL's CAST(s AS DATETIME) is DATETIME(0), which rounds the
// fraction, and SQLite's datetime(s) drops it (conformance SPEC.md, "Timestamp
// literals"). The converter uses it for timestamp(s) where s is a string
// literal, and WriteTimestampCast for any other s.
type TimestampLiteralWriter interface {
	// WriteTimestampLiteral writes timestamp(literal); writeLiteral writes
	// the literal, inline or as a bind placeholder. It returns
	// ErrUnsupportedFeature for a fraction the dialect cannot hold.
	WriteTimestampLiteral(w *strings.Builder, literal string, writeLiteral func() error) error
}

// TimestampFromSecondsWriter is an optional interface for a dialect whose
// timestamp(n) of an int n, the instant n seconds after the Unix epoch, is not
// the cast it writes for a string. PostgreSQL and DuckDB cannot cast an
// integer to a timestamp, MySQL's cast gives NULL, SQLite's datetime(n) reads
// a Julian day number and GoogleSQL has no such cast (conformance SPEC.md,
// "Timestamps from numbers"). The converter uses it for timestamp(n) of an
// int, and WriteTimestampCast where a dialect does not implement it (Spark,
// whose CAST(n AS TIMESTAMP) reads seconds).
type TimestampFromSecondsWriter interface {
	// WriteTimestampFromSeconds writes timestamp(n); writeSeconds writes n.
	// For example to_timestamp(n), FROM_UNIXTIME(n), datetime(n, 'unixepoch')
	// or TIMESTAMP_SECONDS(n).
	WriteTimestampFromSeconds(w *strings.Builder, writeSeconds func() error) error
}

// HigherOrderFunction names the array higher-order function that a dialect
// implementing HigherOrderComprehensionWriter writes for a comprehension.
type HigherOrderFunction int

const (
	// HigherOrderExists is true if the lambda is true of an element: exists().
	HigherOrderExists HigherOrderFunction = iota
	// HigherOrderForall is true if the lambda is true of every element:
	// all().
	HigherOrderForall
	// HigherOrderFilter keeps the elements of which the lambda is true:
	// filter(), and exists_one() counted by its length.
	HigherOrderFilter
	// HigherOrderTransform maps each element by the lambda: map().
	HigherOrderTransform
)

// HigherOrderComprehensionWriter is an optional interface for a dialect that
// writes a comprehension as an array higher-order function whose lambda takes
// the iteration variable, rather than as a subquery over the unnested list. On
// Spark EXISTS (SELECT 1 FROM EXPLODE(l) AS x WHERE p) does not run: AS x
// names the table EXPLODE gives, not its column, and a subquery over EXPLODE
// of a column of the outer row cannot resolve it (conformance SPEC.md,
// "Comprehensions on Spark"). On such a dialect l.exists(x, p) is
// exists(L, x -> p), l.all(x, p) forall(L, x -> p), l.filter(x, p)
// filter(L, x -> p), l.map(x, e) transform(L, x -> e), and l.exists_one(x, p)
// the length of filter(L, x -> p), by ListLengthWriter, compared with 1.
type HigherOrderComprehensionWriter interface {
	// WriteHigherOrderFunction writes fn over the list writeList writes, with
	// a lambda that binds iterVar and whose body writeBody writes. For Spark:
	// exists(L, x -> p).
	WriteHigherOrderFunction(w *strings.Builder, fn HigherOrderFunction, writeList func() error, iterVar string, writeBody func() error) error

	// WriteJSONArrayAsList writes the JSON array that writeArray writes as a
	// native list, the list a higher-order function takes. For Spark:
	// from_json(x, 'ARRAY<STRING>').
	WriteJSONArrayAsList(w *strings.Builder, writeArray func() error) error
}

// EmptyListBranchWriter is an optional interface for a dialect whose empty
// list literal has no type, as a branch of a conditional whose other branch
// gives the type. On PostgreSQL ARRAY[] has none ("cannot determine type of
// empty array"), and '{}' takes the array type of the other branches of the
// CASE (conformance SPEC.md, "NULL lists in a concatenation").
type EmptyListBranchWriter interface {
	// WriteEmptyListBranch writes an empty list that is a branch of a
	// conditional. For PostgreSQL: '{}'.
	WriteEmptyListBranch(w *strings.Builder)
}

// TextListIndexWriter is an optional interface for a dialect whose list
// index gives an element of a list of strings as JSON, with its quotes. On
// MySQL a list is JSON, and CONCAT(JSON_EXTRACT(l, '$[0]'), name) is
// "a"Alice, so an element of a list of strings is read as text (conformance
// SPEC.md, "Indexes into lists of strings on MySQL"). An element that is not a
// string keeps WriteListIndexConst and WriteListIndex.
type TextListIndexWriter interface {
	// WriteTextListIndexConst writes, as text, the element at index of the
	// list writeArray writes. column says that the list is a column, which
	// may take a shorter form. For MySQL: string_list->>'$[0]' for a column,
	// JSON_UNQUOTE(JSON_EXTRACT(l, '$[0]')) for any other list.
	WriteTextListIndexConst(w *strings.Builder, writeArray func() error, index int64, column bool) error
	// WriteTextListIndex writes, as text, the element at the index writeIndex
	// writes. For MySQL: JSON_UNQUOTE(JSON_EXTRACT(l, CONCAT('$[', i, ']'))).
	WriteTextListIndex(w *strings.Builder, writeArray, writeIndex func() error) error
}

// HigherOrderStrictFilterWriter is an optional interface for a
// HigherOrderComprehensionWriter whose filter() drops an element on which the
// lambda is NULL, where CEL's filter() fails. Where the predicate can fail,
// filter() is written in one pass that is NULL where the predicate is NULL on
// any element, with the list and the predicate each written once, so that a
// filter() of a filter() grows linearly with the depth of the nesting
// (conformance SPEC.md, "Comprehensions on Spark", filter() whose predicate
// can fail).
type HigherOrderStrictFilterWriter interface {
	// WriteHigherOrderStrictFilter writes the elements of the list writeList
	// writes on which the predicate writeBody writes, with iterVar bound to
	// the element, is true, and NULL where it is NULL on any element.
	// elemType is the CEL type name of an element, as WriteTypeName takes it.
	// For Spark: aggregate(L, CAST(array() AS ARRAY<T>), (__result__, x) ->
	// CASE p WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN
	// __result__ END).
	WriteHigherOrderStrictFilter(w *strings.Builder, writeList func() error, elemType, iterVar string, writeBody func() error) error
}

// HigherOrderStrictFilterAccumulatorWriter is an optional interface for a
// HigherOrderStrictFilterWriter that takes the name of the accumulator and
// writes a start value for a list whose element type is not known. The
// converter prefers it; with WriteHigherOrderStrictFilter alone the
// accumulator is __result__ and the start the cast form (conformance
// SPEC.md, "Comprehensions on Spark").
type HigherOrderStrictFilterAccumulatorWriter interface {
	// WriteHigherOrderStrictFilterAccumulator is WriteHigherOrderStrictFilter
	// with the accumulator named accumulator, which no name the list or the
	// predicate references takes. elemType is empty where the type of an
	// element is not known (a dyn list, a repeated JSON column without an
	// element type); writeList may then be called twice. For Spark the start
	// is then slice(L, 1, 0).
	WriteHigherOrderStrictFilterAccumulator(w *strings.Builder, writeList func() error, elemType, iterVar, accumulator string, writeBody func() error) error
}

// DurationPrecisionDialect is an optional interface for a dialect that keeps
// a time to a coarser unit than a microsecond. No dialect keeps less than a
// microsecond, so a duration that is not a whole number of microseconds fails
// with ErrUnsupportedFeature on every dialect: it was written as an interval
// of 0 microseconds, which adds nothing. SQLite computes a time to the
// millisecond, '+0.0015 seconds' moving a time by 2 milliseconds, so there a
// duration that is not a whole number of milliseconds fails too (conformance
// SPEC.md, "Durations", Durations finer than a dialect keeps).
type DurationPrecisionDialect interface {
	// DurationPrecision returns the unit of which a duration must be a whole
	// number, coarser than a microsecond. For SQLite: time.Millisecond.
	DurationPrecision() time.Duration
}

// IntegerDivisionDialect is an optional interface for a dialect whose / of
// two integers does not truncate toward zero, as CEL's / of two ints does.
// MySQL's / gives a DECIMAL, DuckDB's and Spark's a DOUBLE and BigQuery's a
// FLOAT64; each has another form that truncates (conformance SPEC.md,
// "Integer division"). A dialect that does not implement it writes a / b.
type IntegerDivisionDialect interface {
	// IntegerDivision returns the form of CEL's / of two ints: an infix
	// operator that binds as tightly as *, such as DIV, // or div, or, when
	// function is true, the name of a function of the two operands, such as
	// BigQuery's DIV.
	IntegerDivision() (name string, function bool)
}

// ModuloOperatorDialect is an optional interface for a dialect whose MOD()
// is not CEL's %: OpenSearch's MOD(-10, 7) is 4, where its % is -3, and
// SQLite's MOD() is a REAL, wrong above 2^53, where its % takes two INTEGERs
// (conformance SPEC.md, "Integer division"). A dialect that does not
// implement it writes MOD(a, b).
type ModuloOperatorDialect interface {
	// ModuloOperator returns the infix operator for CEL's %, which binds as
	// tightly as *. For OpenSearch: %.
	ModuloOperator() string
}

// TimestampIntervalValueWriter is an optional interface for a dialect whose
// WriteTimestampArithmetic does not take an interval value, such as a
// conditional of durations, CASE c WHEN TRUE THEN INTERVAL 1 HOUR ... END.
// BigQuery's TIMESTAMP_ADD takes only INTERVAL n unit, and the timestamp is
// moved by the TIMESTAMP + INTERVAL operator; MySQL has no interval value,
// and CASE ... THEN INTERVAL 1 HOUR is a syntax error (conformance SPEC.md,
// "Durations", A timestamp moved by a computed duration).
type TimestampIntervalValueWriter interface {
	// WriteTimestampIntervalValue writes the timestamp writeTS writes moved
	// by op, "+" or "-", by the interval value writeInterval writes, or
	// returns an error wrapping ErrUnsupportedFeature where the dialect has
	// no interval value.
	WriteTimestampIntervalValue(w *strings.Builder, op string, writeTS, writeInterval func() error) error
}

// IntOperandKind names a kind of int-typed CEL expression whose SQL a dialect
// may write with a type that / does not truncate.
type IntOperandKind int

const (
	// IntOperandAccessor is a timestamp accessor, such as getFullYear():
	// PostgreSQL's EXTRACT is a numeric (PostgreSQL 14 and later).
	IntOperandAccessor IntOperandKind = iota
	// IntOperandModulo is CEL's % of two ints written with a MOD() whose
	// result is not an integer type. No built-in dialect has one: SQLite,
	// whose MOD() is a REAL, writes % (dialect.ModuloOperatorDialect).
	IntOperandModulo
	// IntOperandDurationAccessor is an accessor of a duration, such as
	// getSeconds(), whose total is TRUNC(EXTRACT(EPOCH FROM d)): a numeric
	// on PostgreSQL, which / does not truncate.
	// It is cast in an operand of % too.
	IntOperandDurationAccessor
)

// IntegerDivisionOperandCaster is an optional interface for a dialect that
// writes some int-typed CEL expressions with a type that / does not truncate:
// EXTRACT(YEAR FROM x) / 100 is 20.24 for 2024 on PostgreSQL. In an operand of CEL's / of two ints, at any
// depth of its arithmetic, such an expression is cast to the dialect's
// integer type (conformance SPEC.md, "Integer division").
type IntegerDivisionOperandCaster interface {
	// CastsIntegerDivisionOperand reports whether an expression of kind is
	// cast in an operand of /.
	CastsIntegerDivisionOperand(kind IntOperandKind) bool
}

// NestedListLengthWriter is an optional interface for a dialect whose
// ListLengthWriter counts every scalar of a list of lists: PostgreSQL's
// CARDINALITY of ARRAY[ARRAY[1, 2], ARRAY[3, 4]] is 4. The converter uses it
// for size() of a computed list of lists, such as a concatenation.
type NestedListLengthWriter interface {
	// WriteNestedListLength writes the number of elements of the outer list
	// writeExpr writes, NULL for a NULL list and 0 for an empty one. For
	// PostgreSQL: COALESCE(ARRAY_LENGTH(x, 1), CARDINALITY(x)).
	WriteNestedListLength(w *strings.Builder, writeExpr func() error) error
}

// JSONListAsNativeListWriter is an optional interface for a dialect that
// joins native lists, on which a list held in JSON that is an operand of a
// concatenation is first made a native list of its elements as text:
// PostgreSQL has no jsonb || text[]. A dialect that does not implement it
// writes the JSON list as it is (MySQL, which joins JSON arrays).
type JSONListAsNativeListWriter interface {
	// WriteJSONListAsNativeList writes the JSON array writeJSON writes as a
	// native list of text; isJSONB says whether it is jsonb, where the
	// dialect has two JSON types.
	WriteJSONListAsNativeList(w *strings.Builder, isJSONB bool, writeJSON func() error) error
}

// TypedJSONListWriter is an optional interface for a
// JSONListAsNativeListWriter that also reads a JSON list whose declared
// element type is a number as a native array of that type, for membership
// and for a concatenation (conformance SPEC.md, "JSON lists", JSON lists of
// numbers). Without it such a concatenation fails, and membership compares
// the number with the text of each element.
type TypedJSONListWriter interface {
	// WriteJSONListAsTypedList writes the JSON array writeJSON writes as a
	// native array of elemType, "int" or "double", as WriteTypeName names
	// them. For PostgreSQL:
	// CAST(ARRAY(SELECT jsonb_array_elements_text(x)) AS BIGINT[]).
	WriteJSONListAsTypedList(w *strings.Builder, isJSONB bool, elemType string, writeJSON func() error) error
}

// ListConcatNullGuarder is an optional interface for a dialect whose
// concatenation of lists is not NULL where an operand is: PostgreSQL's ||
// takes a NULL array as an empty one, ARRAY['a'] || NULL::text[] being {a},
// where CEL fails on a null list. A concatenation is then written
// CASE WHEN T(a) AND T(b) THEN a || b END, T the NULL test of a list
// (conformance SPEC.md, "NULL lists in a concatenation").
type ListConcatNullGuarder interface {
	// GuardsListConcatenation reports whether a concatenation of lists is
	// guarded by the NULL tests of its operands.
	GuardsListConcatenation() bool
}

// BuiltListConcatOperandGuarder is an optional interface for a dialect whose
// map() or filter() of a NULL list is not NULL and whose concatenation is
// not guarded as a whole: the subquery gives no rows, and an empty list (or
// on MySQL a NULL aggregate, made empty by EmptyAggregateListDialect). Such
// an operand of a concatenation, or a branch of a conditional that is one, is
// guarded in place, CASE WHEN T(r) THEN ... END, r the list it ranges over
// (conformance SPEC.md, "NULL lists in a concatenation").
type BuiltListConcatOperandGuarder interface {
	// GuardsBuiltListConcatOperand reports whether such an operand is
	// guarded in place.
	GuardsBuiltListConcatOperand() bool
}

// NestedListsDialect is an optional interface for a dialect that may have no
// list whose elements are lists: BigQuery has no array of arrays (GoogleSQL
// data types). Where SupportsNestedLists returns false, an expression whose
// value is a list of lists fails with ErrUnsupportedFeature (conformance
// SPEC.md, "Lists of lists").
type NestedListsDialect interface {
	// SupportsNestedLists reports whether the dialect has lists of lists.
	SupportsNestedLists() bool
}

// EmptyAggregateListDialect is an optional interface for a dialect whose
// map() or filter() aggregates its elements into a list that is NULL, not
// empty, where no element is kept: MySQL's JSON_ARRAYAGG over no rows is
// NULL, and JSON_MERGE_PRESERVE of it with another list is NULL too. The
// converter uses it for such a list that is an operand of a concatenation.
type EmptyAggregateListDialect interface {
	// WriteNonNullAggregateList writes the list writeList writes, made empty
	// where it is NULL. For MySQL: COALESCE(x, JSON_ARRAY()).
	WriteNonNullAggregateList(w *strings.Builder, writeList func() error) error
}
