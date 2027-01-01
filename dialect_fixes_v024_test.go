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
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// Checks for conformance suite v0.24.0.

// v024Env is v023Env with every variable named to WithVariables.
func v024Env(t *testing.T) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	env, opts := v023Env(t)
	names := make([]string, 0, len(env.Variables()))
	for _, v := range env.Variables() {
		names = append(names, v.Name())
	}
	return env, append(opts, cel2sql.WithVariables(names...))
}

func TestV024Forms(t *testing.T) {
	env, opts := v024Env(t)
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		// PostgreSQL names the column of a JSON source whose alias has the
		// name of a variable of the environment, used elsewhere or not, or
		// of an outer iteration variable (SPEC.md, "JSON lists").
		`doc.labels.exists(age, age == "x")`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS age(age) WHERE age = 'x')`},
			sqlite.New():   {sql: `EXISTS (SELECT 1 FROM json_each(json_extract(doc, '$.labels')) AS age WHERE age.value = 'x')`},
		},
		`["outer"].exists(x, labels.exists(x, x == "z"))`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM UNNEST(ARRAY['outer']) AS x WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS x(x) WHERE x = 'z'))`},
			duckdb.New():   {sql: `EXISTS (SELECT 1 FROM UNNEST(['outer']) AS _t(x) WHERE EXISTS (SELECT 1 FROM UNNEST(CAST(labels AS VARCHAR[])) AS _t(x) WHERE x = 'z'))`},
		},
		// An element of a JSON list whose type says nothing of its elements
		// gets the JSON-null test (SPEC.md, "Missing keys and JSON null").
		`labels[0] != "x"`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->0 END) = 'null' THEN TRUE ELSE CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END != 'x' END`},
			mysql.New():    {sql: `CASE WHEN JSON_TYPE(CASE WHEN JSON_TYPE(labels) = 'ARRAY' THEN labels->'$[0]' END) = 'NULL' THEN TRUE ELSE CASE WHEN JSON_TYPE(labels) = 'ARRAY' THEN labels->>'$[0]' END != 'x' END`},
			sqlite.New():   {sql: `CASE WHEN json_type(labels, '$[0]') = 'null' THEN TRUE ELSE json_extract(labels, '$[0]') != 'x' END`},
			duckdb.New():   {sql: `CASE WHEN json_type(labels->0) = 'NULL' THEN TRUE ELSE (labels->>0) != 'x' END`},
			bigquery.New(): {sql: `CASE WHEN JSON_TYPE(JSON_QUERY(labels, '$[0]')) = 'null' THEN TRUE ELSE JSON_VALUE(labels, '$[0]') != 'x' END`},
			spark.New():    {sql: `CASE WHEN is_variant_null(variant_get(parse_json(labels), '$[0]')) THEN TRUE ELSE get_json_object(labels, '$[0]') != 'x' END`},
		},
		`!(labels[0] == "x")`: {
			postgres.New(): {sql: `NOT (CASE WHEN jsonb_typeof(CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->0 END) = 'null' THEN FALSE ELSE CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END = 'x' END)`},
		},
		`doc.labels[1] != "x"`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(CASE WHEN jsonb_typeof(doc->'labels') = 'array' THEN doc->'labels'->1 END) = 'null' THEN TRUE ELSE CASE WHEN jsonb_typeof(doc->'labels') = 'array' THEN doc->'labels'->>1 END != 'x' END`},
			mysql.New():    {sql: `CASE WHEN JSON_TYPE(CASE WHEN JSON_TYPE(doc->'$.labels') = 'ARRAY' THEN doc->'$.labels[1]' END) = 'NULL' THEN TRUE ELSE CASE WHEN JSON_TYPE(doc->'$.labels') = 'ARRAY' THEN doc->>'$.labels[1]' END != 'x' END`},
			sqlite.New():   {sql: `CASE WHEN json_type(doc, '$.labels[1]') = 'null' THEN TRUE ELSE json_extract(doc, '$.labels[1]') != 'x' END`},
			duckdb.New():   {sql: `CASE WHEN json_type((doc->'labels'->1)) = 'NULL' THEN TRUE ELSE (doc->'labels'->>1) != 'x' END`},
		},
		`labels[0] != 5`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->0 END) = 'null' THEN TRUE ELSE (CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END)::numeric != 5 END`},
		},
		// At the top == keeps its form.
		`labels[0] == "x"`: {
			postgres.New(): {sql: `CASE WHEN jsonb_typeof(labels) = 'array' THEN labels->>0 END = 'x'`},
		},
		// all() over map() of a list that may be NULL is guarded by its NULL
		// test, exists() below the top too; not a list column on BigQuery.
		`labels.map(x, x).all(y, y == "x")`: {
			postgres.New(): {sql: `CASE WHEN labels IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM jsonb_array_elements_text(labels) AS x)) AS y WHERE NOT (y IS NOT DISTINCT FROM 'x')) END`},
			bigquery.New(): {sql: `CASE WHEN labels IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM UNNEST(JSON_VALUE_ARRAY(labels)) AS x)) AS y WHERE NOT (y IS NOT DISTINCT FROM 'x')) END`},
			spark.New():    {sql: `forall(transform(from_json(labels, 'ARRAY<STRING>'), x -> x), y -> y <=> 'x')`},
		},
		`!labels.filter(x, x != "a").exists(y, y == "x")`: {
			mysql.New(): {sql: `NOT (CASE WHEN labels IS NOT NULL THEN (SELECT COUNT(*) FROM (SELECT x.value AS value FROM JSON_TABLE(labels, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE NOT (x.value <=> 'a')) AS y WHERE y.value = 'x') > 0 END)`},
		},
		`tags.map(x, x).all(y, y == "x")`: {
			sqlite.New():   {sql: `CASE WHEN tags IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM json_each((SELECT json_group_array(x.value) FROM json_each(tags) AS x)) AS y WHERE NOT (y.value IS 'x')) END`},
			bigquery.New(): {sql: `NOT EXISTS (SELECT 1 FROM UNNEST(ARRAY(SELECT x FROM UNNEST(tags) AS x)) AS y WHERE NOT (y IS NOT DISTINCT FROM 'x'))`},
		},
		// The Spark filter() start is slice(L, 1, 0) where the type of an
		// element is not known.
		`size(labels.filter(x, x != doc.title + "!")) == 1`: {
			spark.New(): {sql: `array_size(aggregate(from_json(labels, 'ARRAY<STRING>'), slice(from_json(labels, 'ARRAY<STRING>'), 1, 0), (__result__, x) -> CASE CASE WHEN concat(get_json_object(doc, '$.title'), '!') IS NOT NULL THEN NOT (x <=> concat(get_json_object(doc, '$.title'), '!')) END WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)) = 1`},
		},
		// An element beside a dyn JSON value takes the form for two values
		// that can be null, which is NULL where the key is missing, so the
		// filter() is strict (SPEC.md, "Comprehensions on Spark", v0.26.0).
		`size(labels.filter(x, x != doc.title)) == 1`: {
			spark.New(): {sql: "array_size(aggregate(from_json(labels, 'ARRAY<STRING>'), slice(from_json(labels, 'ARRAY<STRING>'), 1, 0), (__result__, x) -> CASE CASE WHEN x IS NULL OR schema_of_variant(variant_get(parse_json(doc), '$.title')) = 'VOID' THEN NOT (x IS NULL AND schema_of_variant(variant_get(parse_json(doc), '$.title')) = 'VOID') ELSE x != get_json_object(doc, '$.title') END WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)) = 1"},
		},
		// The constant JSON-null form keeps a plain filter() (no case covers
		// it; SPEC.md, "Comprehensions on Spark").
		`size(labels.filter(x, doc.title != "a")) == 1`: {
			spark.New(): {sql: "array_size(aggregate(from_json(labels, 'ARRAY<STRING>'), slice(from_json(labels, 'ARRAY<STRING>'), 1, 0), (__result__, x) -> CASE CASE WHEN is_variant_null(variant_get(parse_json(doc), '$.title')) THEN TRUE ELSE get_json_object(doc, '$.title') != 'a' END WHEN TRUE THEN concat(__result__, array(x)) WHEN FALSE THEN __result__ END)) = 1"},
		},
	})
}

// Without WithVariables, a variable the expression does not name elsewhere
// is not known, and the alias names only the row.
func TestSourceColumnNamedOnlyForKnownVariables(t *testing.T) {
	env, opts := v023Env(t)
	ast, issues := env.Compile(`doc.labels.exists(age, age == "x")`)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, opts...)
	require.NoError(t, err)
	require.Equal(t, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(doc->'labels') AS age WHERE age = 'x')`, got)
}

// The Spark filter() accumulator is the first of __result__, __result_1__,
// ... that the iteration variable, the identifiers the SQL references (a
// column alias included) and enclosing lambdas leave free; a comprehension
// inside binds its own (SPEC.md, "Comprehensions on Spark").
func TestSparkFilterAccumulatorName(t *testing.T) {
	env, opts := v024Env(t)
	aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"name": "__result__"}))
	for _, tc := range []struct {
		expr string
		opts []cel2sql.ConvertOption
		want string
	}{
		{`size(tags.filter(x, x != doc.title + "!" && name != "a")) == 1`, opts, "(__result__, x) ->"},
		{`size(tags.filter(x, x != doc.title + "!" && name != "a")) == 1`, aliased, "(__result_1__, x) ->"},
		{`size(tags.filter(__result_1__, __result_1__ != doc.title + "!" && name != "a")) == 1`, aliased, "(__result_2__, __result_1__) ->"},
		{`size(tags.filter(x, x != doc.__result__ + "!")) == 1`, opts, "(__result_1__, x) ->"},
		// The inner exists() binds its own accumulator __result__, which
		// hides an identifier of that name but not the alias of name.
		{`size(tags.filter(x, x != doc.title + "!" && tags.exists(y, y == name))) == 1`, aliased, "(__result_1__, x) ->"},
		// Nor a field read inside it.
		{`size(tags.filter(x, x != doc.title + "!" && tags.exists(y, y == doc.__result__))) == 1`, opts, "(__result_1__, x) ->"},
		// Map values are read too.
		{`size(tags.filter(x, x != doc.title + "!" && {"k": name}["k"] != "")) == 1`, aliased, "(__result_1__, x) ->"},
		{`["a"].exists(__result_1__, size(tags.filter(x, x != doc.title + "!" && __result_1__ != "")) == 1)`, opts, "(__result__, x) ->"},
	} {
		ast, issues := env.Compile(tc.expr)
		require.NoError(t, issues.Err(), tc.expr)
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, tc.opts...)...)
		require.NoError(t, err, tc.expr)
		require.Contains(t, got, tc.want, tc.expr)
	}
	// With the legacy accumulator name, an inner comprehension binds
	// __result__ itself, which hides an identifier of that name but not the
	// alias __result__ of a free identifier, nor a field.
	legacy, err := env.Extend(cel.EnableHiddenAccumulatorName(false))
	require.NoError(t, err)
	for _, tc := range []struct {
		expr string
		opts []cel2sql.ConvertOption
	}{
		{`size(tags.filter(x, x != doc.title + "!" && tags.exists(y, y == name))) == 1`, aliased},
		{`size(tags.filter(x, x != doc.title + "!" && tags.exists(y, y == doc.__result__))) == 1`, opts},
		{`size(tags.filter(x, x != doc.title + "!" && tags.exists(y, {"k": name}["k"] == y))) == 1`, aliased},
	} {
		ast, issues := legacy.Compile(tc.expr)
		require.NoError(t, issues.Err(), tc.expr)
		require.Equal(t, "__result__", ast.NativeRep().Expr().AsCall().Args()[0].AsCall().Args()[0].AsComprehension().AccuVar(), tc.expr)
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, tc.opts...)...)
		require.NoError(t, err, tc.expr)
		require.Contains(t, got, "(__result_1__, x) ->", tc.expr)
	}
	// filter(filter(...)) keeps __result__ at both levels.
	ast, issues := legacy.Compile(`size(tags.filter(x, x != doc.title + "!").filter(y, y != doc.title + "!")) == 1`)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(spark.New())}, opts...)...)
	require.NoError(t, err)
	require.Equal(t, 1, strings.Count(got, "(__result__, x) ->"))
	require.Equal(t, 1, strings.Count(got, "(__result__, y) ->"))
	require.NotContains(t, got, "__result_1__")
}

// legacyStrictFilter is Spark with only dialect.HigherOrderStrictFilterWriter.
type legacyStrictFilter struct{ *spark.Dialect }

func (l legacyStrictFilter) WriteHigherOrderStrictFilterAccumulator() {}

// A dialect with only the 4.21.0 interface keeps __result__ and the cast
// start.
func TestSparkStrictFilterLegacyInterface(t *testing.T) {
	env, opts := v024Env(t)
	ast, issues := env.Compile(`size(labels.filter(x, x != doc.title + "!")) == 1`)
	require.NoError(t, issues.Err())
	d := legacyStrictFilter{spark.New()}
	var _ dialect.HigherOrderStrictFilterWriter = d
	_, isNew := any(d).(dialect.HigherOrderStrictFilterAccumulatorWriter)
	require.False(t, isNew)
	got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)...)
	require.NoError(t, err)
	require.Contains(t, got, "CAST(array() AS ARRAY<STRING>), (__result__, x) ->")
}
