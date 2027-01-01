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
	"github.com/spandigital/cel2sql/v4/pg"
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
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(doc->'a'->'b') = 'array' THEN doc->'a'->'b'->>1 END = 'x'`},
			mysql.New():    {sql: `CASE WHEN JSON_TYPE(doc->'$.a.b') = 'ARRAY' THEN doc->>'$.a.b[1]' END = 'x'`},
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
// is a single-pass aggregate(), which binds its parameters once (SPEC.md,
// "Comprehensions on Spark").
func TestSparkFilterGuardOnlyWherePredicateCanFail(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`size(tags.filter(x, x != "a")) == 0`: {
			spark.New(): {sql: `array_size(filter(tags, x -> NOT (x <=> 'a'))) = 0`},
		},
		`size(tags.filter(x, x != name + "!")) == 0`: {
			spark.New(): {params: `array_size(aggregate(tags, CAST(array() AS ARRAY<STRING>), (__result__, x) -> CASE CASE WHEN concat(name, ?) IS NOT NULL THEN NOT (x <=> concat(name, ?)) END WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)) = ?`,
				sql: `array_size(aggregate(tags, CAST(array() AS ARRAY<STRING>), (__result__, x) -> CASE CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)) = 0`},
		},
	})
	ast, issues := fixesEnv(t).Compile(`size(tags.filter(x, x != name + "!")) == 0`)
	require.NoError(t, issues.Err())
	res, err := cel2sql.ConvertParameterized(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, fixesOpts...)...)
	require.NoError(t, err)
	require.Equal(t, []any{"!", "!", int64(0)}, res.Parameters)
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
			duckdb.New(): {sql: `(epoch_us(INTERVAL 90 MINUTE) // 60000000) * 2 = 180`},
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

// Review of PR #278.
func TestPR278ReviewFollowUps(t *testing.T) {
	// A duration total is a numeric on PostgreSQL, so in an operand of
	// integer / or % it is cast: 30s / 4 is 7, not 7.5. DuckDB's
	// epoch_us(d) // n is a BIGINT, and is parenthesized as an operand.
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`duration("30s").getSeconds() / 4 == 7`: {
			postgres.New(): {sql: `CAST(TRUNC(EXTRACT(EPOCH FROM INTERVAL '30 SECOND')) AS BIGINT) / 4 = 7`},
			duckdb.New():   {sql: `(epoch_us(INTERVAL 30 SECOND) // 1000000) // 4 = 7`},
		},
		`duration("30s").getSeconds() % 4 == 2`: {
			duckdb.New(): {sql: `MOD(epoch_us(INTERVAL 30 SECOND) // 1000000, 4) = 2`},
		},
		// A timestamp accessor in a % outside a / keeps its form.
		`created_at.getFullYear() % 100 == 24`: {
			postgres.New(): {sql: `MOD(EXTRACT(YEAR FROM created_at), 100) = 24`},
		},
		// Empty operands are dropped before the map()/filter() operand is
		// classified, so MySQL's COALESCE and DuckDB's guard stay.
		`size((tags.filter(x, x != "u") + []) + ["z"]) == 1`: {
			mysql.New():  {sql: `JSON_LENGTH(JSON_MERGE_PRESERVE(CASE WHEN tags IS NOT NULL THEN COALESCE((SELECT JSON_ARRAYAGG(x.value) FROM JSON_TABLE(tags, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE NOT (x.value <=> 'u')), JSON_ARRAY()) END, JSON_ARRAY('z'))) = 1`},
			duckdb.New(): {sql: `array_length(CASE WHEN tags IS NOT NULL THEN ARRAY(SELECT x FROM UNNEST(tags) AS _t(x) WHERE x IS DISTINCT FROM 'u') END || ['z']) = 1`},
		},
		// Only the filter whose own predicate has a failure test is guarded.
		`size(tags.filter(x, x != name + "!").filter(y, true)) == 0`: {
			spark.New(): {sql: `array_size(filter(aggregate(tags, CAST(array() AS ARRAY<STRING>), (__result__, x) -> CASE CASE WHEN concat(name, '!') IS NOT NULL THEN NOT (x <=> concat(name, '!')) END WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END), y -> TRUE)) = 0`},
		},
	})

	// A concatenation written twice, by WriteNestedListLength, is guarded
	// both times.
	env, err := cel.NewEnv(cel.Variable("matrix", cel.ListType(cel.ListType(cel.StringType))))
	require.NoError(t, err)
	runFixes(t, env, nil, map[string]map[dialect.Dialect]fixWant{
		`size(matrix + [["x", "y"]]) == 2`: {
			postgres.New(): {sql: `COALESCE(ARRAY_LENGTH(CASE WHEN matrix IS NOT NULL THEN matrix || ARRAY[ARRAY['x', 'y']] END, 1), CARDINALITY(CASE WHEN matrix IS NOT NULL THEN matrix || ARRAY[ARRAY['x', 'y']] END)) = 2`},
		},
	})

	// size() of a native list field, with an empty operand or not, is NULL
	// for a NULL list.
	schemas := map[string]pg.Schema{"product": pg.NewSchema([]pg.FieldSchema{
		{Name: "sizes", Type: "text", Repeated: true, ElementType: "text"},
	})}
	penv, err := cel.NewEnv(cel.CustomTypeProvider(pg.NewTypeProvider(schemas)), cel.Variable("product", cel.ObjectType("product")))
	require.NoError(t, err)
	popts := []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}
	runFixes(t, penv, popts, map[string]map[dialect.Dialect]fixWant{
		`size(product.sizes + []) == 0`: {
			postgres.New(): {sql: `CARDINALITY(product.sizes) = 0`},
			mysql.New():    {sql: `JSON_LENGTH(product.sizes) = 0`},
			duckdb.New():   {sql: `array_length(product.sizes) = 0`},
		},
	})
}

// Review of the .NET port: a JSON list index is read as a field is, so a
// number in it is converted, and it is parenthesized on the right of ||.
func TestJSONListIndexReadAsAField(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("nums", cel.MapType(cel.StringType, cel.ListType(cel.IntType))),
		cel.Variable("doc", cel.MapType(cel.StringType, cel.ListType(cel.StringType))),
		cel.Variable("tags", cel.ListType(cel.StringType)),
	)
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithJSONVariables("nums", "doc")}
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`nums.list[0] == 1`: {
			postgres.New(): {sql: `(CASE WHEN jsonb_typeof(nums->'list') = 'array' THEN nums->'list'->>0 END)::numeric = 1`},
			mysql.New():    {sql: `(CASE WHEN JSON_TYPE(nums->'$.list') = 'ARRAY' THEN nums->>'$.list[0]' END) + 0 = 1`},
			duckdb.New():   {sql: `(nums->'list'->>0)::DOUBLE = 1`},
			sqlite.New():   {sql: `(json_extract(nums, '$.list[0]')) + 0 = 1`},
			bigquery.New(): {sql: `CAST(JSON_VALUE(nums, '$.list[0]') AS FLOAT64) = 1`},
			spark.New():    {sql: `(get_json_object(nums, '$.list[0]')) + 0 = 1`},
		},
		`"prefix" + doc.labels[0] == "px"`: {
			postgres.New(): {sql: `'prefix' || (CASE WHEN jsonb_typeof(doc->'labels') = 'array' THEN doc->'labels'->>0 END) = 'px'`},
			duckdb.New():   {sql: `'prefix' || (doc->'labels'->>0) = 'px'`},
		},
		// The empty operand is gone before membership is classified, so the
		// NULL-list guard stays.
		`!("a" in tags + [])`: {
			sqlite.New(): {sql: `NOT (CASE WHEN tags IS NOT NULL THEN 'a' IN (SELECT value FROM json_each(tags)) END)`},
			duckdb.New(): {sql: `NOT (CASE WHEN tags IS NOT NULL THEN 'a' = ANY(tags) END)`},
		},
	})
}

// A list held in JSON joined with a native list is made a native list first:
// PostgreSQL has no jsonb || text[] (Rust review of PR #278). The NULL guard
// stays; MySQL keeps the JSON array.
func TestJSONListConcatenatedWithNativeList(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`"z" in lists.labels + ["z"]`: {
			postgres.New(): {sql: `'z' = ANY(CASE WHEN lists->'labels' IS NOT NULL THEN ARRAY(SELECT jsonb_array_elements_text(lists->'labels')) || ARRAY['z'] END)`},
			mysql.New():    {sql: `JSON_OVERLAPS(JSON_ARRAY('z'), JSON_MERGE_PRESERVE(lists->'$.labels', JSON_ARRAY('z')))`},
			bigquery.New(): {sql: `'z' IN UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(lists, '$.labels')) || ['z'])`},
			spark.New():    {sql: `array_contains(from_json(get_json_object(lists, '$.labels'), 'ARRAY<STRING>') || array('z'), 'z')`},
		},
	})
	schemas := map[string]pg.Schema{"product": pg.NewSchema([]pg.FieldSchema{
		{Name: "notes", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true, ElementType: "text"},
	})}
	env, err := cel.NewEnv(cel.CustomTypeProvider(pg.NewTypeProvider(schemas)), cel.Variable("product", cel.ObjectType("product")))
	require.NoError(t, err)
	runFixes(t, env, []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}, map[string]map[dialect.Dialect]fixWant{
		`size(product.notes + ["x"]) == 1`: {
			postgres.New(): {sql: `CARDINALITY(CASE WHEN product.notes IS NOT NULL THEN ARRAY(SELECT jsonb_array_elements_text(product.notes)) || ARRAY['x'] END) = 1`},
			duckdb.New():   {sql: `array_length(CAST(product.notes AS VARCHAR[]) || ['x']) = 1`},
			mysql.New():    {sql: `JSON_LENGTH(JSON_MERGE_PRESERVE(product.notes, JSON_ARRAY('x'))) = 1`},
		},
	})
}

// Membership in a concatenation away from the top is guarded by its NULL
// test where membership in a NULL list is false (DuckDB, BigQuery); at the
// top it is not (Python and Java review of suite v0.22.0).
func TestConcatenationMembershipBelowTheTop(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`!("y" in tags + ["z"])`: {
			duckdb.New():   {sql: `NOT (CASE WHEN tags IS NOT NULL THEN 'y' = ANY(tags || ['z']) END)`},
			bigquery.New(): {sql: `NOT ('y' IN UNNEST(tags || ['z']))`},
			postgres.New(): {sql: `NOT ('y' = ANY(CASE WHEN tags IS NOT NULL THEN tags || ARRAY['z'] END))`},
		},
		`!("y" in lists.labels + ["z"])`: {
			duckdb.New():   {sql: `NOT (CASE WHEN (lists->'labels') IS NOT NULL THEN 'y' = ANY((CAST(lists->'labels' AS VARCHAR[])) || ['z']) END)`},
			bigquery.New(): {sql: `NOT (CASE WHEN JSON_QUERY(lists, '$.labels') IS NOT NULL THEN 'y' IN UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(lists, '$.labels')) || ['z']) END)`},
		},
		`"y" in tags + ["z"]`: {
			duckdb.New(): {sql: `'y' = ANY(tags || ['z'])`},
		},
	})
	schemas := map[string]pg.Schema{"product": pg.NewSchema([]pg.FieldSchema{
		{Name: "sizes", Type: "text", Repeated: true, ElementType: "text"},
	})}
	env, err := cel.NewEnv(cel.CustomTypeProvider(pg.NewTypeProvider(schemas)), cel.Variable("product", cel.ObjectType("product")))
	require.NoError(t, err)
	runFixes(t, env, []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}, map[string]map[dialect.Dialect]fixWant{
		`!("y" in product.sizes + ["z"])`: {
			duckdb.New(): {sql: `NOT (CASE WHEN product.sizes IS NOT NULL THEN 'y' = ANY(product.sizes || ['z']) END)`},
		},
	})
}

// A JSON list of numbers is a typed native array in a concatenation; one
// whose element type is not declared is still refused where lists are native
// (SPEC.md, "JSON lists", JSON lists of numbers).
func TestJSONNumberListConcatenationIsTyped(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("nums", cel.MapType(cel.StringType, cel.ListType(cel.IntType))),
		cel.Variable("anys", cel.MapType(cel.StringType, cel.ListType(cel.DynType))),
	)
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithJSONVariables("nums", "anys")}
	ast, issues := env.Compile(`1 in anys.list + [2]`)
	require.NoError(t, issues.Err())
	for _, d := range []dialect.Dialect{postgres.New(), duckdb.New(), bigquery.New(), spark.New()} {
		_, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)...)
		require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, d.Name())
		_, err = cel2sql.ConvertParameterized(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)...)
		require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, d.Name())
	}
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`1 in nums.list + [2]`: {
			mysql.New():    {sql: `JSON_OVERLAPS(JSON_ARRAY(1), JSON_MERGE_PRESERVE(nums->'$.list', JSON_ARRAY(2)))`},
			postgres.New(): {sql: `1 = ANY(CASE WHEN nums->'list' IS NOT NULL THEN CAST(ARRAY(SELECT jsonb_array_elements_text(nums->'list')) AS BIGINT[]) || ARRAY[2] END)`},
			duckdb.New():   {sql: `1 = ANY((CAST(nums->'list' AS BIGINT[])) || [2])`},
			spark.New():    {sql: `array_contains(from_json(get_json_object(nums, '$.list'), 'ARRAY<BIGINT>') || array(2), 1)`},
		},
	})
}
