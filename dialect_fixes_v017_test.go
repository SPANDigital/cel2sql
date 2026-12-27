package cel2sql_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/bigquery"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// The rules of conformance SPEC.md v0.17.0 ("Splitting a string", "Timestamp
// literals", "has() on BigQuery and Spark", "Joining a list"), in the forms
// that the suite's cases do not reach.

// requireConvertError checks that both conversions of expr fail with want.
func requireConvertError(t *testing.T, expr string, d dialect.Dialect, want error) {
	t.Helper()
	ast, issues := fixesEnv(t).Compile(expr)
	require.NoError(t, issues.Err(), expr)
	opts := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, fixesOpts...)
	_, err := cel2sql.Convert(ast, opts...)
	require.ErrorIs(t, err, want, "Convert(%s) on %s", expr, d.Name())
	_, err = cel2sql.ConvertParameterized(ast, opts...)
	require.ErrorIs(t, err, want, "ConvertParameterized(%s) on %s", expr, d.Name())
}

// Spark quotes every metacharacter of a literal delimiter, with a limit too;
// a limit of 0 or 1 writes no delimiter and takes one that is not a literal.
func TestSparkSplitDelimiterIsQuoted(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.split("a\\^$.|?*+()[]{}b").size() == 2`: {
			spark.New(): {sql: `size(split(name, 'a\\\\\\^\\$\\.\\|\\?\\*\\+\\(\\)\\[\\]\\{\\}b')) = 2`},
		},
		`name.split(".", 2).size() == 2`: {
			spark.New():    {sql: `size(split(name, '\\.', 2)) = 2`, params: `size(split(name, ?, 2)) = ?`},
			postgres.New(): {sql: `CARDINALITY(CASE WHEN CARDINALITY(regexp_split_to_array(name, '***=' || '.')) > 2 THEN (regexp_split_to_array(name, '***=' || '.'))[1:1] || ARRAY_TO_STRING((regexp_split_to_array(name, '***=' || '.'))[2:], '.') ELSE regexp_split_to_array(name, '***=' || '.') END) = 2`},
		},
		`name.split(" ").size() == 2`: {spark.New(): {sql: `size(split(name, ' ')) = 2`}},
		`name.split(pattern, 1).size() == 1`: {
			spark.New(): {sql: `size(CASE WHEN name IS NOT NULL THEN array(name) END) = 1`},
		},
	})
	// The bound value is the quoted pattern.
	ast, issues := fixesEnv(t).Compile(`name.split(".", 2).size() == 2`)
	require.NoError(t, issues.Err())
	res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(spark.New()))
	require.NoError(t, err)
	assert.Equal(t, []any{`\.`, int64(2)}, res.Parameters)

	requireConvertError(t, `name.split(pattern, 2).size() == 2`, spark.New(), cel2sql.ErrUnsupportedDialectFeature)
	requireConvertError(t, `name.split(pattern + ".").size() == 2`, spark.New(), cel2sql.ErrUnsupportedDialectFeature)
}

// The form of a timestamp literal follows its fraction on MySQL and SQLite,
// whatever the time zone; one that is not a literal keeps the old form.
func TestTimestampLiteralFraction(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at == timestamp("2024-03-08T15:25:07.123456+02:00")`: {
			mysql.New(): {
				sql:    `created_at = CAST('2024-03-08T15:25:07.123456+02:00' AS DATETIME(6))`,
				params: `created_at = CAST(? AS DATETIME(6))`,
			},
		},
		`created_at == timestamp("2024-03-08T15:25:07.10Z")`: {
			sqlite.New(): {
				sql:    `created_at = strftime('%Y-%m-%d %H:%M:%f', '2024-03-08T15:25:07.10Z')`,
				params: `created_at = strftime('%Y-%m-%d %H:%M:%f', ?)`,
			},
			mysql.New(): {sql: `created_at = CAST('2024-03-08T15:25:07.10Z' AS DATETIME(6))`},
		},
		`created_at == timestamp("2024-03-08T15:25:07.000000Z")`: {
			sqlite.New(): {sql: `created_at = datetime('2024-03-08T15:25:07.000000Z')`},
			mysql.New():  {sql: `created_at = CAST('2024-03-08T15:25:07.000000Z' AS DATETIME)`},
		},
		`created_at == timestamp(pattern)`: {
			sqlite.New(): {sql: `created_at = datetime(pattern)`},
			mysql.New():  {sql: `created_at = CAST(pattern AS DATETIME)`},
		},
		// On SQLite arithmetic on a literal with a fraction keeps it, where
		// datetime() would drop it; arithmetic on anything else keeps
		// datetime() (SPEC.md, "Intervals").
		`timestamp("2024-03-08T15:25:07.500Z") + duration("1s") == timestamp("2024-03-08T15:25:08.500Z")`: {
			sqlite.New(): {
				sql:    `strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', '2024-03-08T15:25:07.500Z'), '+1 seconds') = strftime('%Y-%m-%d %H:%M:%f', '2024-03-08T15:25:08.500Z')`,
				params: `strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', ?), '+1 seconds') = strftime('%Y-%m-%d %H:%M:%f', ?)`,
			},
		},
		`created_at < timestamp("2024-01-01T00:19:59.600Z") - duration("1h") - duration("-1h")`: {
			sqlite.New(): {sql: `created_at < strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', '2024-01-01T00:19:59.600Z'), '-1 hours'), '+1 hours')`},
		},
		`created_at < timestamp("2023-12-31T00:20:00.600Z") + interval(1, DAY)`: {
			sqlite.New(): {sql: `created_at < strftime('%Y-%m-%d %H:%M:%f', strftime('%Y-%m-%d %H:%M:%f', '2023-12-31T00:20:00.600Z'), '+'||1||' days')`},
		},
		`created_at + duration("1s") < timestamp("2024-01-01T00:20:00.600Z")`: {
			sqlite.New(): {sql: `datetime(created_at, '+1 seconds') < strftime('%Y-%m-%d %H:%M:%f', '2024-01-01T00:20:00.600Z')`},
		},
		`timestamp("2024-01-01T00:20:00Z") + duration("1s") > created_at`: {
			sqlite.New(): {sql: `datetime(datetime('2024-01-01T00:20:00Z'), '+1 seconds') > created_at`},
		},
	})
	requireConvertError(t, `created_at == timestamp("2024-03-08T15:25:07.123456Z")`, sqlite.New(), cel2sql.ErrUnsupportedDialectFeature)
}

// has() on a path of three keys, and on a key that needs quoting.
func TestJSONHasOnBigQueryAndSpark(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`has(doc.a.b.c)`: {
			bigquery.New(): {sql: `JSON_QUERY(doc, '$.a.b.c') IS NOT NULL`},
			spark.New():    {sql: `array_contains(json_object_keys(get_json_object(doc, '$.a.b')), 'c')`},
		},
		`!has(doc.a.b)`: {
			spark.New(): {sql: `NOT array_contains(json_object_keys(get_json_object(doc, '$.a')), 'b')`},
		},
	})
}

// join() fails on MySQL with or without a delimiter.
func TestMySQLJoinIsUnsupported(t *testing.T) {
	requireConvertError(t, `tags.join(",") == "a,b"`, mysql.New(), cel2sql.ErrUnsupportedDialectFeature)
	requireConvertError(t, `tags.join() == "ab"`, mysql.New(), cel2sql.ErrUnsupportedDialectFeature)
}

// A ) inside a bracket expression does not close a group: ([)*a]+)+b is
// ([...]+)+b, a quantified group holding a quantifier, and is refused on
// every dialect with regular expressions, with (?: too. So is a repeated
// group whose alternation is in a nested group, (a|(?:aa))+b.
func TestRegexNestedQuantifierBehindBracketExpression(t *testing.T) {
	for _, d := range []dialect.Dialect{postgres.New(), mysql.New(), duckdb.New(), bigquery.New(), spark.New(), opensearch.New()} {
		requireConvertError(t, `name.matches("([)*a]+)+b")`, d, cel2sql.ErrInvalidRegexPattern)
		requireConvertError(t, `name.matches("(?:[)*a]+)+b")`, d, cel2sql.ErrInvalidRegexPattern)
		requireConvertError(t, `name.matches("(a|[)a])*b")`, d, cel2sql.ErrInvalidRegexPattern)
		requireConvertError(t, `name.matches("(a|(?:aa))+b")`, d, cel2sql.ErrInvalidRegexPattern)
		requireConvertError(t, `name.matches("(?:a|(?:aa))*b")`, d, cel2sql.ErrInvalidRegexPattern)
	}
}

// requireConverts checks that both conversions of expr succeed.
func requireConverts(t *testing.T, expr string, d dialect.Dialect) {
	t.Helper()
	ast, issues := fixesEnv(t).Compile(expr)
	require.NoError(t, issues.Err(), expr)
	opts := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, fixesOpts...)
	_, err := cel2sql.Convert(ast, opts...)
	require.NoError(t, err, "Convert(%s) on %s", expr, d.Name())
	_, err = cel2sql.ConvertParameterized(ast, opts...)
	require.NoError(t, err, "ConvertParameterized(%s) on %s", expr, d.Name())
}

// An inline flag group is allowed only at the start of the pattern: after an
// atom RE2 attaches a following quantifier to the atom, so (a+)(?i)+b is
// (a+)+b. Extended mode (?x) is refused: Java and PostgreSQL ignore the space
// in {1, }, which RE2 reads as literal text. So is a flag group with white
// space in it, (?x ) or (? i), which Java reads, and quoted text \Q...\E:
// (a+)\Q\E+b is (a+)+b. A count with a leading zero or a
// space is read differently by the engines and is refused too. Any other brace
// that opens no count is literal text in RE2 (DuckDB, BigQuery) and, before a
// non-digit, in PostgreSQL, and fails to compile in Java (Spark, OpenSearch)
// and ICU (MySQL), so it is refused there.
func TestRegexFlagGroupsAndBraces(t *testing.T) {
	pg, my, duck, bq, sp, osd := postgres.New(), mysql.New(), duckdb.New(), bigquery.New(), spark.New(), opensearch.New()
	all := []dialect.Dialect{pg, my, duck, bq, sp, osd}
	for _, d := range all {
		for _, p := range []string{
			`abc(?i)`, `(a+)(?i)+b`, `(a|aa)(?i)+b`, `a(?U)b`,
			`(?x)abc`, `(?x)(a+){1, }b`, `(?ix)abc`, `(?x:a b)`,
			`(?x )(a+) +b`, `(?x :(a+) +b)`, `(?ix)a`, `(? i)a`, `(?i x)a`,
			`(a+)\Q\E+b`, `(a|aa)\Q\E+b`, `a\Qb\Ec`, `\Q[\E(a+)+]`,
			`(a|b){01,2}`, `a{01}`, `a{1, }`, `a{ 1}`,
		} {
			requireConvertError(t, `name.matches("`+strings.ReplaceAll(p, `\`, `\\`)+`")`, d, cel2sql.ErrInvalidRegexPattern)
		}
		for _, p := range []string{`(?i)abc`, `(?:ab)+`, `a{3}`, `a{0,10}`, `(a|b){3}`} {
			requireConverts(t, `name.matches("`+p+`")`, d)
		}
	}
	for _, p := range []string{`(a{x}b)+`, `(a+){x}`, `(a|b){red,blue}`, `(a|b){,3}x`, `a{`} {
		for _, d := range []dialect.Dialect{pg, duck, bq} {
			requireConverts(t, `name.matches("`+p+`")`, d)
		}
		for _, d := range []dialect.Dialect{my, sp, osd} {
			requireConvertError(t, `name.matches("`+p+`")`, d, cel2sql.ErrInvalidRegexPattern)
		}
	}
	for _, p := range []string{`(a|b){2,x}`, `a{2`, `a{1,2,3}`} {
		for _, d := range []dialect.Dialect{duck, bq} {
			requireConverts(t, `name.matches("`+p+`")`, d)
		}
		for _, d := range []dialect.Dialect{pg, my, sp, osd} {
			requireConvertError(t, `name.matches("`+p+`")`, d, cel2sql.ErrInvalidRegexPattern)
		}
	}
}
