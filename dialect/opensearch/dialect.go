// Package opensearch implements the OpenSearch SQL dialect for cel2sql.
//
// OpenSearch SQL is the query language of the OpenSearch SQL plugin
// (POST _plugins/_sql). Its grammar is MySQL-flavoured, but it is a search
// engine, not a relational database: there are no array values, no JSON
// functions, no array-building subqueries and no user-managed indexes.
// Object fields are addressed by dot path (a.b.c).
//
// The plugin translates a WHERE condition to a search query, and the forms it
// is given decide whether its current engine can run it and which documents
// it selects. The dialect implements dialect.SearchQueryDialect, so the
// converter writes the forms the conformance suite settled on OpenSearch
// 3.5.0 (its SPEC.md, "OpenSearch"): negation pushed down to the leaves,
// x = true rather than x IS TRUE, exists() written without a subquery (a
// comparison on a multi-valued field, or on nested(list.field, list) for a
// list of objects), and LOCATE rather than LIKE, which ignores case.
package opensearch

import (
	"fmt"
	"strings"

	"github.com/spandigital/cel2sql/v4/dialect"
)

// Dialect implements dialect.Dialect for OpenSearch SQL.
type Dialect struct{}

// New creates a new OpenSearch SQL dialect.
func New() *Dialect { return &Dialect{} }

func init() {
	dialect.Register(dialect.OpenSearch, func() dialect.Dialect { return New() })
}

// Compile-time interface check.
var _ dialect.Dialect = (*Dialect)(nil)
var _ dialect.DurationValuesDialect = (*Dialect)(nil)
var _ dialect.TimestampFromSecondsWriter = (*Dialect)(nil)

// OpenSearch writes its own regex match against a pattern expression.
var _ dialect.RegexMatchExprWriter = (*Dialect)(nil)

// The plugin runs a WHERE condition as a search query.
var _ dialect.SearchQueryDialect = (*Dialect)(nil)

// LIKE ignores case on OpenSearch, so startsWith and endsWith use LOCATE.
var _ dialect.StringAffixWriter = (*Dialect)(nil)

// SUBSTRING takes INTEGER positions, and a CASE has one result type.
var (
	_ dialect.SubstringBoundWriter    = (*Dialect)(nil)
	_ dialect.UniformCaseTypesDialect = (*Dialect)(nil)
)

// Name returns the dialect name.
func (d *Dialect) Name() dialect.Name { return dialect.OpenSearch }

// --- Literals ---

// WriteStringLiteral writes an OpenSearch SQL string literal, escaping quotes and backslashes.
func (d *Dialect) WriteStringLiteral(w *strings.Builder, value string) {
	w.WriteString("'")
	w.WriteString(escapeStringLiteral(value))
	w.WriteString("'")
}

// escapeStringLiteral escapes a value for use inside a single-quoted OpenSearch SQL
// string literal.
//
// OpenSearch SQL treats a backslash inside a quoted string as an escape character when it is
// followed by a quote or another backslash.
// A value ending in a backslash would otherwise swallow the quote that follows
// it and let the rest of the value run on as SQL, so backslashes are doubled
// before the quote itself is escaped.
func escapeStringLiteral(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, "'", "''")
	return escaped
}

// WriteBytesLiteral returns an error: OpenSearch SQL has no binary literal syntax.
func (d *Dialect) WriteBytesLiteral(_ *strings.Builder, _ []byte) error {
	return fmt.Errorf("%w: bytes literal", dialect.ErrUnsupportedFeature)
}

// WriteParamPlaceholder writes an OpenSearch SQL positional parameter (?),
// bound through the request's "parameters" array or a JDBC PreparedStatement.
func (d *Dialect) WriteParamPlaceholder(w *strings.Builder, _ int) {
	w.WriteString("?")
}

// --- Operators ---

// WriteStringConcat writes string concatenation using the two-argument CONCAT().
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

// regexAnyPrefix and regexAnySuffix surround a pattern so that REGEXP, which
// is Java's Pattern.matches and matches the whole string, matches any part of
// it, as CEL's matches() does. [\s\S] is any character, a line break
// included, which . is not; the group keeps an alternation inside it, and ^
// and $ keep their meaning because [\s\S]* can match nothing.
const (
	regexAnyPrefix = `[\s\S]*(?:`
	regexAnySuffix = `)[\s\S]*`
)

// WriteRegexMatch writes (target REGEXP '[\s\S]*(?:pattern)[\s\S]*') = 1.
// The plugin's REGEXP returns an integer, not a boolean, so a bare REGEXP in
// WHERE fails with "wrong result type instead of boolean"; the comparison
// makes it a predicate. REGEXP matches the whole string, so the pattern is
// wrapped to match any part of it (see regexAnyPrefix). The pattern keeps any
// inline (?i) flag, which the Java regex engine honours, so caseInsensitive is
// ignored.
func (d *Dialect) WriteRegexMatch(w *strings.Builder, writeTarget func() error, pattern string, _ bool) error {
	w.WriteString("(")
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(" REGEXP ")
	d.WriteStringLiteral(w, regexAnyPrefix+pattern+regexAnySuffix)
	w.WriteString(") = 1")
	return nil
}

// WriteRegexMatchExpr writes (target REGEXP CONCAT('[\s\S]*(?:', pattern,
// ')[\s\S]*')) = 1 for a pattern that is not a literal, wrapped as
// WriteRegexMatch wraps a literal one. It implements
// dialect.RegexMatchExprWriter; ~ is not a regex operator in OpenSearch SQL.
func (d *Dialect) WriteRegexMatchExpr(w *strings.Builder, writeTarget, writePattern func() error) error {
	w.WriteString("(")
	if err := writeTarget(); err != nil {
		return err
	}
	w.WriteString(" REGEXP CONCAT(")
	d.WriteStringLiteral(w, regexAnyPrefix)
	w.WriteString(", ")
	if err := writePattern(); err != nil {
		return err
	}
	w.WriteString(", ")
	d.WriteStringLiteral(w, regexAnySuffix)
	w.WriteString(")) = 1")
	return nil
}

// WriteBooleanFieldPredicate writes field = true. The SQL plugin silently
// ignores a bare boolean column used as a predicate (every document matches)
// and rejects NOT column, so the comparison is always spelled out.
func (d *Dialect) WriteBooleanFieldPredicate(w *strings.Builder, writeField func() error) error {
	if err := writeField(); err != nil {
		return err
	}
	w.WriteString(" = true")
	return nil
}

// WriteLikeEscape writes nothing: the OpenSearch SQL grammar has no ESCAPE
// clause. LIKE patterns are translated to wildcard queries, which treat a
// backslash-prefixed % or _ literally.
func (d *Dialect) WriteLikeEscape(_ *strings.Builder) {}

// WriteArrayMembership writes elem IN (v1, v2, …).
//
// OpenSearch has no array values, so the only list a membership test can be
// written against is a literal one, which WriteArrayLiteralOpen/Close render
// as a parenthesised value list. Anything else that reaches here (a list
// variable, a nested field, a concatenation of two literals) has no OpenSearch
// SQL equivalent, so the array operand is checked after it is written and the
// expression is rejected when it is not a single parenthesised group.
func (d *Dialect) WriteArrayMembership(w *strings.Builder, writeElem func() error, writeArray func() error) error {
	if err := writeElem(); err != nil {
		return err
	}
	w.WriteString(" IN ")
	start := w.Len()
	if err := writeArray(); err != nil {
		return err
	}
	if !isSingleParenGroup(w.String()[start:]) {
		return fmt.Errorf("%w: membership test against a non-literal list", dialect.ErrUnsupportedFeature)
	}
	return nil
}

// isSingleParenGroup reports whether s is exactly one parenthesised group,
// ignoring parentheses inside single-quoted string literals.
func isSingleParenGroup(s string) bool {
	if len(s) < 2 || s[0] != '(' || s[len(s)-1] != ')' {
		return false
	}
	depth := 0
	inString := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if c == '\'' {
				// A doubled quote is an escaped quote inside the literal.
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inString = false
			}
			continue
		}
		switch c {
		case '\'':
			inString = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 && i != len(s)-1 {
				// The opening group closed before the end: "(1) || (2, 3)".
				return false
			}
		}
	}
	return depth == 0 && !inString
}

// --- Type Casting ---

// WriteCastToNumeric writes nothing. The converter only requests this cast when
// comparing a value extracted from a JSON document; OpenSearch object
// sub-fields are typed by the index mapping, so no coercion is needed.
func (d *Dialect) WriteCastToNumeric(_ *strings.Builder) {}

// WriteTypeName writes an OpenSearch SQL type name for CAST expressions.
func (d *Dialect) WriteTypeName(w *strings.Builder, celTypeName string) {
	switch celTypeName {
	case "bool":
		w.WriteString("BOOLEAN")
	case "double":
		w.WriteString("DOUBLE")
	case "int", "uint":
		w.WriteString("LONG")
	case "string":
		w.WriteString("STRING")
	default:
		w.WriteString(strings.ToUpper(celTypeName))
	}
}

// WriteBoolToInt writes CAST(expr AS <int type>) for OpenSearch.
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

// WriteBoolToString writes CAST(expr AS <string type>) for OpenSearch, which gives 'true' or 'false'.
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

// WriteStringLength returns an error. The plugin's LENGTH counts bytes, not
// characters (LENGTH('zoë') is 4), and it has no CHAR_LENGTH or
// CHARACTER_LENGTH ("unsupported method: CHAR_LENGTH"), so size() of a string,
// and lastIndexOf, which needs the length, cannot be written.
func (d *Dialect) WriteStringLength(_ *strings.Builder, _ func() error) error {
	return fmt.Errorf("%w: string length (LENGTH counts bytes)", dialect.ErrUnsupportedFeature)
}

// WriteEpochExtract writes CAST(UNIX_TIMESTAMP(expr) AS LONG); the plugin's
// unix_timestamp returns a double.
func (d *Dialect) WriteEpochExtract(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(UNIX_TIMESTAMP(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(") AS LONG)")
	return nil
}

// WriteTimestampFromSeconds writes timestamp(n) of an int n, the instant n
// seconds after the Unix epoch, as FROM_UNIXTIME(n) (conformance SPEC.md, "Timestamps
// from numbers"). It implements dialect.TimestampFromSecondsWriter.
func (d *Dialect) WriteTimestampFromSeconds(w *strings.Builder, writeSeconds func() error) error {
	w.WriteString("FROM_UNIXTIME(")
	if err := writeSeconds(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampCast writes CAST(expr AS TIMESTAMP).
func (d *Dialect) WriteTimestampCast(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS TIMESTAMP)")
	return nil
}

// --- Arrays ---

// WriteArrayLiteralOpen opens a parenthesised value list, the only list form
// OpenSearch SQL has (as the right-hand side of IN).
func (d *Dialect) WriteArrayLiteralOpen(w *strings.Builder) {
	w.WriteString("(")
}

// WriteArrayLiteralClose closes the value list.
func (d *Dialect) WriteArrayLiteralClose(w *strings.Builder) {
	w.WriteString(")")
}

// WriteArrayLength returns an error: OpenSearch SQL has no array length function.
func (d *Dialect) WriteArrayLength(_ *strings.Builder, _ int, _ func() error) error {
	return fmt.Errorf("%w: array length", dialect.ErrUnsupportedFeature)
}

// WriteListIndex returns an error: OpenSearch SQL has no array indexing.
func (d *Dialect) WriteListIndex(_ *strings.Builder, _ func() error, _ func() error) error {
	return fmt.Errorf("%w: list indexing", dialect.ErrUnsupportedFeature)
}

// WriteListIndexConst returns an error: OpenSearch SQL has no array indexing.
func (d *Dialect) WriteListIndexConst(_ *strings.Builder, _ func() error, _ int64) error {
	return fmt.Errorf("%w: list indexing", dialect.ErrUnsupportedFeature)
}

// WriteEmptyTypedArray writes (NULL): x IN (NULL) is never true, which matches
// membership in an empty list.
func (d *Dialect) WriteEmptyTypedArray(w *strings.Builder, _ string) {
	w.WriteString("(NULL)")
}

// --- JSON ---

// WriteJSONFieldAccess writes base.field: object and flat_object sub-fields
// are addressed by dot path in OpenSearch SQL, whether or not the access is
// the final step of the path.
func (d *Dialect) WriteJSONFieldAccess(w *strings.Builder, writeBase func() error, fieldName string, _ bool) error {
	if err := validateFieldName(fieldName); err != nil {
		return err
	}
	if err := writeBase(); err != nil {
		return err
	}
	w.WriteString(".")
	w.WriteString(fieldName)
	return nil
}

// WriteJSONExistence returns an error. OpenSearch does not index a JSON null,
// so a key whose value is null cannot be told from a missing key, where CEL's
// has() is true of it.
func (d *Dialect) WriteJSONExistence(_ *strings.Builder, _ bool, fieldName string, _ func() error) error {
	if err := validateFieldName(fieldName); err != nil {
		return err
	}
	return fmt.Errorf("%w: has() on a JSON field (a JSON null is not indexed)", dialect.ErrUnsupportedFeature)
}

// WriteJSONArrayElements returns an error: the plugin has no FROM over the
// elements of a JSON array that its current engine runs. The converter
// translates exists() without one (dialect.SearchQueryDialect).
func (d *Dialect) WriteJSONArrayElements(_ *strings.Builder, _ bool, _ bool, _ func() error) error {
	return fmt.Errorf("%w: iterating a JSON array in a subquery", dialect.ErrUnsupportedFeature)
}

// WriteJSONArrayLength returns an error: OpenSearch SQL has no array length function.
func (d *Dialect) WriteJSONArrayLength(_ *strings.Builder, _ func() error) error {
	return fmt.Errorf("%w: array length", dialect.ErrUnsupportedFeature)
}

// WriteJSONExtractPath returns an error, as WriteJSONExistence does: has() on
// a path in a JSON value cannot tell a null from a missing key.
func (d *Dialect) WriteJSONExtractPath(_ *strings.Builder, pathSegments []string, _ func() error) error {
	for _, segment := range pathSegments {
		if err := validateFieldName(segment); err != nil {
			return err
		}
	}
	return fmt.Errorf("%w: has() on a JSON path (a JSON null is not indexed)", dialect.ErrUnsupportedFeature)
}

// WriteJSONArrayMembership returns an error. A multi-valued OpenSearch field
// is not an array to the SQL plugin: expressions over it only see the first
// value, so `elem IN field` cannot be expressed faithfully.
func (d *Dialect) WriteJSONArrayMembership(_ *strings.Builder, _ string, _ func() error, _ func() error) error {
	return fmt.Errorf("%w: membership test on a multi-value field", dialect.ErrUnsupportedFeature)
}

// WriteNestedJSONArrayMembership returns an error for the same reason as
// WriteJSONArrayMembership.
func (d *Dialect) WriteNestedJSONArrayMembership(_ *strings.Builder, _ func() error, _ func() error) error {
	return fmt.Errorf("%w: membership test on a multi-value field", dialect.ErrUnsupportedFeature)
}

// --- Timestamps ---

// WriteDuration writes INTERVAL n UNIT. OpenSearch has no MILLISECOND unit, so
// millisecond durations are written in microseconds.
func (d *Dialect) WriteDuration(w *strings.Builder, value int64, unit string) {
	if unit == "MILLISECOND" {
		value *= 1000
		unit = "MICROSECOND"
	}
	fmt.Fprintf(w, "INTERVAL %d %s", value, unit)
}

// WriteInterval writes INTERVAL expr UNIT.
func (d *Dialect) WriteInterval(w *strings.Builder, writeValue func() error, unit string) error {
	w.WriteString("INTERVAL ")
	if err := writeValue(); err != nil {
		return err
	}
	w.WriteString(" ")
	w.WriteString(unit)
	return nil
}

// WriteExtract writes a date-part extraction.
//
// DOW: OpenSearch's DAYOFWEEK is MySQL's (1=Sunday … 7=Saturday) and CEL's
// getDayOfWeek is 0=Sunday … 6=Saturday, so DAYOFWEEK(x) - 1.
// DOY and MILLISECONDS have no EXTRACT part and use functions instead.
// Time zone conversion is rejected: the grammar has no AT TIME ZONE.
func (d *Dialect) WriteExtract(w *strings.Builder, part string, writeExpr func() error, writeTZ func() error) error {
	if writeTZ != nil {
		return fmt.Errorf("%w: time zone conversion in date extraction", dialect.ErrUnsupportedFeature)
	}

	switch part {
	case "DOW":
		w.WriteString("DAYOFWEEK(")
		if err := writeExpr(); err != nil {
			return err
		}
		w.WriteString(") - 1")
		return nil
	case "DOY":
		w.WriteString("DAYOFYEAR(")
		if err := writeExpr(); err != nil {
			return err
		}
		w.WriteString(")")
		return nil
	case "MILLISECONDS":
		w.WriteString("FLOOR(MICROSECOND(")
		if err := writeExpr(); err != nil {
			return err
		}
		w.WriteString(") / 1000)")
		return nil
	}

	w.WriteString("EXTRACT(")
	w.WriteString(part)
	w.WriteString(" FROM ")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(")")
	return nil
}

// WriteTimestampArithmetic writes DATE_ADD(ts, interval) or DATE_SUB(ts, interval).
func (d *Dialect) WriteTimestampArithmetic(w *strings.Builder, op string, writeTS, writeDur func() error) error {
	switch op {
	case "+":
		w.WriteString("DATE_ADD(")
	case "-":
		w.WriteString("DATE_SUB(")
	default:
		return fmt.Errorf("%w: timestamp arithmetic operator %q", dialect.ErrUnsupportedFeature, op)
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

// WriteStartsWith writes LOCATE(prefix, s) = 1. LIKE ignores case on
// OpenSearch, on a keyword field too; LOCATE compares exactly and takes its
// argument as it is, so %, _ and \ need no escaping beyond the string
// literal's. The empty string is found at 1, as CEL's startsWith("") is true. It
// implements dialect.StringAffixWriter.
func (d *Dialect) WriteStartsWith(w *strings.Builder, writeString, writePrefix func() error) error {
	w.WriteString("LOCATE(")
	if err := writePrefix(); err != nil {
		return err
	}
	w.WriteString(", ")
	if err := writeString(); err != nil {
		return err
	}
	w.WriteString(") = 1")
	return nil
}

// WriteEndsWith writes LOCATE(REVERSE(suffix), REVERSE(s)) = 1, for the
// reason WriteStartsWith gives. It implements dialect.StringAffixWriter.
func (d *Dialect) WriteEndsWith(w *strings.Builder, writeString, writeSuffix func() error) error {
	w.WriteString("LOCATE(REVERSE(")
	if err := writeSuffix(); err != nil {
		return err
	}
	w.WriteString("), REVERSE(")
	if err := writeString(); err != nil {
		return err
	}
	w.WriteString(")) = 1")
	return nil
}

// WriteSubstringBound writes CAST(expr AS INT). The plugin's SUBSTRING takes
// INTEGER positions, and a CEL int is a LONG ("substring function expected
// {[STRING,INTEGER],[STRING,INTEGER,INTEGER]}, but got [STRING,LONG]"). It
// implements dialect.SubstringBoundWriter.
func (d *Dialect) WriteSubstringBound(w *strings.Builder, writeExpr func() error) error {
	w.WriteString("CAST(")
	if err := writeExpr(); err != nil {
		return err
	}
	w.WriteString(" AS INT)")
	return nil
}

// UniformCaseTypes returns true: every branch of a CASE must have one type
// ("All result types of CASE clause must be the same, but found [LONG,
// INTEGER]"). It implements dialect.UniformCaseTypesDialect.
func (d *Dialect) UniformCaseTypes() bool { return true }

// WriteContains writes LOCATE(needle, haystack) > 0.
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

// WriteSplit returns an error: OpenSearch SQL has no array values to split into.
func (d *Dialect) WriteSplit(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: string split", dialect.ErrUnsupportedFeature)
}

// WriteSplitWithLimit returns an error: OpenSearch SQL has no array values to split into.
func (d *Dialect) WriteSplitWithLimit(_ *strings.Builder, _, _ func() error, _ int64) error {
	return fmt.Errorf("%w: string split", dialect.ErrUnsupportedFeature)
}

// WriteJoin returns an error: OpenSearch SQL has no array values to join.
func (d *Dialect) WriteJoin(_ *strings.Builder, _, _ func() error) error {
	return fmt.Errorf("%w: array join", dialect.ErrUnsupportedFeature)
}

// --- Comprehensions ---

// SearchQuerySemantics returns true: the plugin translates a WHERE condition
// to a search query, so the converter pushes negation down, writes x = true
// for IS TRUE, and translates exists() without a subquery. It implements
// dialect.SearchQueryDialect.
func (d *Dialect) SearchQuerySemantics() bool { return true }

// WriteIterVarRef writes the alias unchanged. The converter does not reach
// it: it translates exists() without an iteration variable.
func (d *Dialect) WriteIterVarRef(w *strings.Builder, alias string) error {
	w.WriteString(alias)
	return nil
}

// WriteComprehensionExists returns an error. EXISTS (SELECT * FROM
// parent.field AS x WHERE ...) runs on the plugin's legacy engine only, which
// rejects it over a multi-valued field ("Unsupported subquery") and when the
// qualifier is the index ("Unsupported place to use nested field under
// parent"). The converter translates the shapes of exists() that have a form
// on the current engine without calling it (dialect.SearchQueryDialect).
func (d *Dialect) WriteComprehensionExists(_ *strings.Builder, _ func() error) error {
	return fmt.Errorf("%w: exists() as a subquery", dialect.ErrUnsupportedFeature)
}

// WriteComprehensionNotExists returns an error: all() has no form on the
// plugin's current engine.
func (d *Dialect) WriteComprehensionNotExists(_ *strings.Builder, _ func() error) error {
	return fmt.Errorf("%w: all() comprehension", dialect.ErrUnsupportedFeature)
}

// WriteUnnest returns an error: the plugin has no FROM over a list.
func (d *Dialect) WriteUnnest(_ *strings.Builder, _ func() error) error {
	return fmt.Errorf("%w: iterating a list in a subquery", dialect.ErrUnsupportedFeature)
}

// WriteArraySubqueryOpen is unreachable: SupportsSubqueryExpressions is false,
// so the converter rejects filter/map comprehensions before writing one.
func (d *Dialect) WriteArraySubqueryOpen(w *strings.Builder) {
	w.WriteString("(SELECT ")
}

// WriteArraySubqueryExprClose is unreachable; see WriteArraySubqueryOpen.
func (d *Dialect) WriteArraySubqueryExprClose(_ *strings.Builder) {}

// --- Struct ---

// WriteStructOpen writes the opening of a struct literal. OpenSearch SQL has no
// struct constructor; this is only reached by unreachable map/filter output.
func (d *Dialect) WriteStructOpen(w *strings.Builder) {
	w.WriteString("(")
}

// WriteStructClose writes the closing of a struct literal.
func (d *Dialect) WriteStructClose(w *strings.Builder) {
	w.WriteString(")")
}

// --- Validation ---

// MaxIdentifierLength returns 0: OpenSearch documents no identifier length limit.
func (d *Dialect) MaxIdentifierLength() int { return 0 }

// ValidateFieldName validates a field name against OpenSearch SQL identifier rules.
func (d *Dialect) ValidateFieldName(name string) error {
	return validateFieldName(name)
}

// ValidateJSONKey validates a key of a JSON value as a field name:
// OpenSearch writes a key bare, as a segment of a dotted path that its
// grammar reads as identifiers, so a reserved word fails there as it does for
// a field (conformance SPEC.md, "Reserved words", JSON keys). It implements
// dialect.JSONKeyValidator.
func (d *Dialect) ValidateJSONKey(name string) error {
	return validateFieldName(name)
}

// ValidateLoopVariableName validates the name of a CEL loop variable as
// ValidateFieldName does (format and reserved words), without the
// 50,000-character limit on a field of a mapping, which a loop variable is
// not (dialect.LoopVariableNameValidator).
func (d *Dialect) ValidateLoopVariableName(name string) error {
	return validateLoopVariableName(name)
}

// ReservedKeywords returns the set of reserved OpenSearch SQL keywords.
func (d *Dialect) ReservedKeywords() map[string]bool {
	return reservedSQLKeywords
}

// --- Regex ---

// ConvertRegex validates an RE2 pattern for use with REGEXP.
func (d *Dialect) ConvertRegex(re2Pattern string) (string, bool, error) {
	return convertRE2ToOpenSearch(re2Pattern)
}

// SupportsRegex returns true: OpenSearch SQL has a REGEXP operator.
func (d *Dialect) SupportsRegex() bool { return true }

// --- Capabilities ---

// SupportsNativeArrays returns false: OpenSearch has multi-valued fields, not arrays.
func (d *Dialect) SupportsNativeArrays() bool { return false }

// SupportsJSONB returns false.
func (d *Dialect) SupportsJSONB() bool { return false }

// SupportsIndexAnalysis returns false: OpenSearch indexes every mapped field
// itself and has no user-managed SQL indexes.
func (d *Dialect) SupportsIndexAnalysis() bool { return false }

// SupportsSubqueryExpressions returns false: the plugin only allows a subquery
// inside an EXISTS or IN predicate, never as a value.
func (d *Dialect) SupportsSubqueryExpressions() bool { return false }

// WriteTimeIntervalArithmetic writes CAST(DATE_ADD(x, interval) AS TIME), or
// DATE_SUB: DATE_ADD of a TIME is a TIMESTAMP on the current day, which
// equals no TIME. It implements dialect.TimeIntervalArithmeticWriter.
func (d *Dialect) WriteTimeIntervalArithmetic(w *strings.Builder, op string, writeTime, writeInterval func() error) error {
	w.WriteString("CAST(")
	if err := d.WriteTimestampArithmetic(w, op, writeTime, writeInterval); err != nil {
		return err
	}
	w.WriteString(" AS TIME)")
	return nil
}

// WriteJSONUintType fails: the SQL plugin does not read an unsigned_long field (conformance SPEC.md, "JSON uints"). It
// implements dialect.JSONUintDialect.
func (d *Dialect) WriteJSONUintType(_ *strings.Builder) error {
	return fmt.Errorf("%w: a JSON uint, as the SQL plugin does not read an unsigned_long field", dialect.ErrUnsupportedFeature)
}

// UintDivision fails, as a JSON uint does. It implements
// dialect.JSONUintDialect.
func (d *Dialect) UintDivision() (string, bool, error) {
	return "", false, fmt.Errorf("%w: a JSON uint, as the SQL plugin does not read an unsigned_long field", dialect.ErrUnsupportedFeature)
}

// DurationsAreValues returns false: a comparison of two durations and the
// difference of two timestamps are not converted. OpenSearch compares an interval of microseconds wrongly and has no -
// between two timestamps. (conformance SPEC.md,
// "Durations outside timestamp arithmetic"). It implements
// dialect.DurationValuesDialect.
func (d *Dialect) DurationsAreValues() bool { return false }

// ModuloOperator returns %, which takes the sign of the dividend as CEL's %
// does; OpenSearch's MOD(-10, 7) is 4 (conformance SPEC.md, "Integer
// division"). It implements dialect.ModuloOperatorDialect.
func (d *Dialect) ModuloOperator() string { return "%" }
