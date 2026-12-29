package cel2sql_test

import (
	"strings"
	"testing"

	"cel.dev/cel-go/cel"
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

// A concatenation inside a guarded concatenation is covered by the outer
// guard and takes none of its own, so the guard of a chain is written once
// (SPEC.md, "NULL lists in a concatenation"). An empty literal operand is
// left out, on every dialect.
func TestNullListConcatenationEdges(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(tags + tags + ["x"]) == 1`: {
			postgres.New(): {sql: `CARDINALITY(CASE WHEN tags IS NOT NULL AND tags IS NOT NULL THEN tags || tags || ARRAY['x'] END) = 1`},
			duckdb.New():   {sql: `array_length(tags || tags || ['x']) = 1`},
		},
		`"a" in ["a"] + ["b"]`: {
			postgres.New(): {sql: `'a' = ANY(ARRAY['a'] || ARRAY['b'])`},
		},
		`"a" in [] + []`: {
			postgres.New(): {sql: `FALSE`},
			sqlite.New():   {sql: `FALSE`},
		},
		`size([] + tags.filter(x, x != "a")) == 0`: {
			postgres.New(): {sql: `CASE WHEN tags IS NOT NULL THEN COALESCE(ARRAY_LENGTH(ARRAY(SELECT x FROM UNNEST(tags) AS x WHERE x IS DISTINCT FROM 'a'), 1), 0) END = 0`},
		},
		// A conditional whose branches have no test is tested by its
		// condition, in parentheses where it is an operator.
		`"a" in (age > 1 ? ["a"] : ["b"]) + ["c"]`: {
			postgres.New(): {sql: `'a' = ANY(CASE WHEN (age > 1) IS NOT NULL THEN (CASE age > 1 WHEN TRUE THEN ARRAY['a'] WHEN FALSE THEN ARRAY['b'] END) || ARRAY['c'] END)`},
		},
	})
}

// An index into a list held in JSON below a nested key is one path
// (SPEC.md, "JSON lists").
func TestJSONListIndexNestedPath(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`doc.a.b[1] == "x"`: {
			postgres.New(): {sql: `doc->'a'->'b'->>1 = 'x'`},
			mysql.New():    {sql: `doc->>'$.a.b[1]' = 'x'`},
			sqlite.New():   {sql: `json_extract(doc, '$.a.b[1]') = 'x'`},
			duckdb.New():   {sql: `(doc->'a'->'b'->>1) = 'x'`},
			bigquery.New(): {sql: `JSON_VALUE(doc, '$.a.b[1]') = 'x'`},
			spark.New():    {sql: `get_json_object(doc, '$.a.b[1]') = 'x'`},
		},
	})
}

// A negation on either side of a comparison is in parentheses (SPEC.md,
// "Negation as an operand").
func TestNegationOperandsOfComparisons(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`!active == !active`: {
			mysql.New():      {sql: `(NOT active) = (NOT active)`},
			opensearch.New(): {sql: `(active = false) = (active = false)`},
		},
	})
}

// A Spark filter() whose predicate cannot fail keeps its form; one that can
// binds its parameters twice (SPEC.md, "Comprehensions on Spark").
func TestSparkFilterGuardOnlyWherePredicateCanFail(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(tags.filter(x, x != "a")) == 0`: {
			spark.New(): {sql: `array_size(filter(tags, x -> NOT (x <=> 'a'))) = 0`},
		},
		`size(tags.filter(x, x != name + "!")) == 0`: {
			spark.New(): {params: `array_size(CASE WHEN forall(tags, x -> (CASE WHEN concat(name, ?) IS NOT NULL THEN NOT (x <=> concat(name, ?)) END) IS NOT NULL) THEN filter(tags, x -> CASE WHEN concat(name, ?) IS NOT NULL THEN NOT (x <=> concat(name, ?)) END) END) = ?`,
				sql: `array_size(CASE WHEN forall(tags, x -> (CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END) IS NOT NULL) THEN filter(tags, x -> CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END) END) = 0`},
		},
	})
	ast, issues := fixesEnv(t).Compile(`size(tags.filter(x, x != name + "!")) == 0`)
	require.NoError(t, issues.Err())
	res, err := cel2sql.ConvertParameterized(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, fixesOpts...)...)
	require.NoError(t, err)
	require.Equal(t, []any{"!", "!", "!", "!", int64(0)}, res.Parameters)
}

// JSON uints: a uint literal above 2^63 - 1 is NUMERIC on BigQuery; Spark
// refuses a division of a JSON uint, and SQLite and OpenSearch any JSON uint
// (SPEC.md, "JSON uints").
func TestJSONUintEdges(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("u", cel.MapType(cel.StringType, cel.UintType)))
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithJSONVariables("u")}
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`u.a + 1u == 18446744073709551615u`: {
			bigquery.New(): {sql: `CAST(JSON_VALUE(u, '$.a') AS NUMERIC) + 1 = NUMERIC '18446744073709551615'`},
			postgres.New(): {sql: `CAST(u->>'a' AS NUMERIC) + 1 = 18446744073709551615`},
		},
		`u.a / u.b == 1u`: {
			postgres.New(): {sql: `DIV(CAST(u->>'a' AS NUMERIC), NULLIF(CAST(u->>'b' AS NUMERIC), 0)) = 1`},
			duckdb.New():   {sql: `CAST(u->>'a' AS UBIGINT) // NULLIF(CAST(u->>'b' AS UBIGINT), 0) = 1`},
		},
	})
	for expr, dialects := range map[string][]dialect.Dialect{
		`u.a / 2u == 1u`: {spark.New(), sqlite.New(), opensearch.New()},
		`u.a == 1u`:      {sqlite.New(), opensearch.New()},
	} {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err())
		for _, d := range dialects {
			_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)...)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, "%s on %s", expr, d.Name())
		}
	}
}

// Every duration accessor is a total, truncated toward zero (SPEC.md,
// "Duration accessors").
func TestDurationAccessorTotals(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`duration("90m").getHours() == 1`: {
			postgres.New(): {sql: `TRUNC(EXTRACT(EPOCH FROM INTERVAL '90 MINUTE') / 3600) = 1`},
			spark.New():    {sql: `unix_micros(timestamp_micros(0) + INTERVAL 90 MINUTE) div 3600000000 = 1`},
		},
		// A total in arithmetic: Spark's form is more than one term.
		`duration("90m").getMinutes() * 2 == 180`: {
			spark.New():  {sql: `(unix_micros(timestamp_micros(0) + INTERVAL 90 MINUTE) div 60000000) * 2 = 180`},
			duckdb.New(): {sql: `TRUNC(EXTRACT(EPOCH FROM INTERVAL 90 MINUTE) / 60) * 2 = 180`},
		},
	})
}

// The new guards stay inside the depth limit: a long chain of
// concatenations fails with ErrMaxDepthExceeded, as any deep expression does.
func TestNullListGuardsKeepTheDepthLimit(t *testing.T) {
	expr := "size(tags" + strings.Repeat(` + ["x"]`, 60) + ") == 1"
	ast, issues := fixesEnv(t).Compile(expr)
	require.NoError(t, issues.Err())
	_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(postgres.New()), cel2sql.WithMaxDepth(20)}, fixesOpts...)...)
	require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded)
	// Within the limit the guard is written once, so the output grows
	// linearly with the chain.
	got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(postgres.New())}, fixesOpts...)...)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(got, "IS NOT NULL"))
}
