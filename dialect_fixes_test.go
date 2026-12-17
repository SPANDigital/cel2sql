package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/bigquery"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
	"github.com/spandigital/cel2sql/v4/pg"
	"github.com/spandigital/cel2sql/v4/schema"
	"github.com/spandigital/cel2sql/v4/testutil"
)

// fixesEnv declares the variables of the checks in this file and in
// dialect_fixes_integration_test.go: a string, a list of strings (a native
// array, or a JSON array on MySQL and SQLite), a JSON document named to
// WithJSONVariables, and a timestamp.
func fixesEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Strings(),
		cel.Variable("name", cel.StringType),
		cel.Variable("age", cel.IntType),
		cel.Variable("tags", cel.ListType(cel.StringType)),
		cel.Variable("doc", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("created_at", cel.TimestampType),
	)
	require.NoError(t, err)
	return env
}

var fixesOpts = []cel2sql.ConvertOption{cel2sql.WithJSONVariables("doc")}

// fixWant is the expected inline and parameterized SQL of one expression on
// one dialect. params is checked only when it is set.
type fixWant struct {
	sql, params string
}

func runFixes(t *testing.T, env *cel.Env, opts []cel2sql.ConvertOption, cases map[string]map[dialect.Dialect]fixWant) {
	t.Helper()
	for expr, byDialect := range cases {
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), expr)
		for d, want := range byDialect {
			t.Run(expr+"/"+string(d.Name()), func(t *testing.T) {
				all := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d)}, opts...)
				got, err := cel2sql.Convert(ast, all...)
				require.NoError(t, err)
				assert.Equal(t, want.sql, got)
				if want.params != "" {
					res, err := cel2sql.ConvertParameterized(ast, all...)
					require.NoError(t, err)
					assert.Equal(t, want.params, res.SQL)
				}
			})
		}
	}
}

// MySQL list membership is JSON_OVERLAPS(JSON_ARRAY(elem), list). The earlier
// JSON_CONTAINS(list, CAST(elem AS JSON)) parsed a string element as JSON text
// and failed with error 3141 for any string that is not itself JSON.
func TestMySQLListMembershipUsesJSONOverlaps(t *testing.T) {
	my := mysql.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name in ["a", "b"]`: {my: {
			sql:    "JSON_OVERLAPS(JSON_ARRAY(name), JSON_ARRAY('a', 'b'))",
			params: "JSON_OVERLAPS(JSON_ARRAY(name), JSON_ARRAY(?, ?))",
		}},
		`"a" in tags`: {my: {
			sql:    "JSON_OVERLAPS(JSON_ARRAY('a'), tags)",
			params: "JSON_OVERLAPS(JSON_ARRAY(?), tags)",
		}},
		`age in [1, 2]`: {my: {sql: "JSON_OVERLAPS(JSON_ARRAY(age), JSON_ARRAY(1, 2))"}},
	})

	// The element now comes first, so its parameter is bound first.
	ast, issues := fixesEnv(t).Compile(`"x" in tags.map(t, t + "_s")`)
	require.NoError(t, issues.Err())
	res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(my))
	require.NoError(t, err)
	assert.Equal(t, []any{"x", "_s"}, res.Parameters)
}

// PostgreSQL subscripts only a column reference, a parameter or a
// parenthesized expression, so a list literal or a function result is
// parenthesized before it is indexed. Other dialects are unchanged.
func TestPostgreSQLIndexedListIsParenthesized(t *testing.T) {
	pg, duck, bq, sp := postgres.New(), duckdb.New(), bigquery.New(), spark.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`[1, 2, 3][0] == 1`: {
			pg:   {sql: "(ARRAY[1, 2, 3])[1] = 1", params: "(ARRAY[$1, $2, $3])[1] = $4"},
			duck: {sql: "[1, 2, 3][1] = 1"},
			bq:   {sql: "[1, 2, 3][OFFSET(0)] = 1"},
			sp:   {sql: "array(1, 2, 3)[0] = 1"},
		},
		`[name, "z"][1] == "z"`: {pg: {sql: "(ARRAY[name, 'z'])[2] = 'z'"}},
		`name.split(",")[1] == "b"`: {
			pg:   {sql: "(STRING_TO_ARRAY(name, ','))[2] = 'b'"},
			duck: {sql: "STRING_SPLIT(name, ',')[2] = 'b'"},
		},
		// A variable is subscripted as it stands.
		`tags[0] == "a"`: {pg: {sql: "tags[1] = 'a'"}, duck: {sql: "tags[1] = 'a'"}},
	})
}

// DuckDB matches a regular expression with regexp_matches, which matches any
// part of the string on every version. Before DuckDB 2.0 the ~ operator must
// match the whole string, and ~* does not exist.
func TestDuckDBRegexUsesRegexpMatches(t *testing.T) {
	duck := duckdb.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.matches("a+")`:          {duck: {sql: "regexp_matches(name, 'a+')", params: "regexp_matches(name, 'a+')"}},
		`name.matches("^x\\\\' OR")`:  {duck: {sql: `regexp_matches(name, '^x\\'' OR')`}},
		`name.matches("(?i)ALI")`:     {duck: {sql: "regexp_matches(name, 'ALI', 'i')"}},
		`matches(name, "\\btest\\b")`: {duck: {sql: `regexp_matches(name, '\btest\b')`}},
	})
}

// A DuckDB comprehension over UNNEST names the column, UNNEST(list) AS _t(x):
// before DuckDB 2.0, AS x names a table and x is a struct. A JSON array source
// keeps AS x, and other dialects are unchanged.
func TestDuckDBUnnestAliasNamesTheColumn(t *testing.T) {
	duck, pg := duckdb.New(), postgres.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`tags.exists(t, t == "x")`: {
			duck: {sql: "EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(t) WHERE t = 'x')", params: "EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(t) WHERE t = $1)"},
			pg:   {sql: "EXISTS (SELECT 1 FROM UNNEST(tags) AS t WHERE t = 'x')"},
		},
		`tags.all(t, t != "x")`:        {duck: {sql: "NOT EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(t) WHERE NOT (t != 'x'))"}},
		`tags.exists_one(t, t == "x")`: {duck: {sql: "(SELECT COUNT(*) FROM UNNEST(tags) AS _t(t) WHERE t = 'x') = 1"}},
		`tags.filter(t, t != "x")`:     {duck: {sql: "ARRAY(SELECT t FROM UNNEST(tags) AS _t(t) WHERE t != 'x')"}},
		`tags.map(t, t + "_s")`:        {duck: {sql: "ARRAY(SELECT t || '_s' FROM UNNEST(tags) AS _t(t))"}},
		`tags.exists(a, tags.exists(b, b == a + "!"))`: {duck: {
			sql: "EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(a) WHERE EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(b) WHERE b = a || '!'))",
		}},
	})
}

// DuckDB rejects INTERVAL -30 MINUTE; a negative count is parenthesized.
func TestDuckDBNegativeDurationIsParenthesized(t *testing.T) {
	duck, my := duckdb.New(), mysql.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`created_at - duration("-30m") < timestamp("2024-01-01T00:00:00Z")`: {
			duck: {sql: "created_at - INTERVAL (-30) MINUTE < CAST('2024-01-01T00:00:00Z' AS TIMESTAMPTZ)"},
			my:   {sql: "created_at - INTERVAL -30 MINUTE < CAST('2024-01-01T00:00:00Z' AS DATETIME)"},
		},
		`created_at + duration("90s") < timestamp("2024-01-01T00:00:00Z")`: {
			duck: {sql: "created_at + INTERVAL 90 SECOND < CAST('2024-01-01T00:00:00Z' AS TIMESTAMPTZ)"},
		},
	})
}

// The count of interval(n, UNIT) is parenthesized on DuckDB unless it is an
// unsigned literal: INTERVAL $1 MONTH and INTERVAL -1 MONTH are syntax errors.
func TestDuckDBIntervalCountIsParenthesized(t *testing.T) {
	res, err := testutil.NewTimestampEnv()
	require.NoError(t, err)
	duck := duckdb.New()
	runFixes(t, res.Env, res.Opts, map[string]map[dialect.Dialect]fixWant{
		`birthday + interval(1, MONTH) > date("2000-01-01")`: {duck: {
			sql:    "birthday + INTERVAL 1 MONTH > DATE('2000-01-01')",
			params: "birthday + INTERVAL ($1) MONTH > DATE($2)",
		}},
		`birthday + interval(-1, MONTH) > date("2000-01-01")`: {duck: {sql: "birthday + INTERVAL (-1) MONTH > DATE('2000-01-01')"}},
	})
}

// Nested JSON access: MySQL writes one path, since -> and ->> may follow only
// a column; DuckDB parenthesizes a chain of more than one step, which 2.0
// otherwise reads as a->('k'->>('j' = 'v')). One step is unchanged.
func TestNestedJSONAccessOnMySQLAndDuckDB(t *testing.T) {
	my, duck, pg := mysql.New(), duckdb.New(), postgres.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`doc.specs.color == "red"`: {
			my:   {sql: "doc->>'$.specs.color' = 'red'", params: "doc->>'$.specs.color' = ?"},
			duck: {sql: "(doc->'specs'->>'color') = 'red'", params: "(doc->'specs'->>'color') = $1"},
			pg:   {sql: "doc->'specs'->>'color' = 'red'"},
		},
		`doc.a.b.c == "d"`: {
			my:   {sql: "doc->>'$.a.b.c' = 'd'"},
			duck: {sql: "(doc->'a'->'b'->>'c') = 'd'"},
		},
		`"red" == doc.specs.color`: {duck: {sql: "'red' = (doc->'specs'->>'color')"}},
		`doc.brand == "Acme"`: {
			my:   {sql: "doc->>'$.brand' = 'Acme'"},
			duck: {sql: "doc->>'brand' = 'Acme'"},
		},
	})
}

// On DuckDB json_each's value is JSON, so a membership test compares the
// element as text. The schema-typed product environment is the one the
// conformance suite uses for JSON.
func TestDuckDBJSONArrayMembershipComparesText(t *testing.T) {
	env, opts := productEnv(t)
	duck, sq := duckdb.New(), sqlite.New()
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`"electronics" in product.tags`: {
			duck: {
				sql:    "EXISTS (SELECT 1 FROM json_each(product.tags) WHERE json_extract_string(value, '$') = 'electronics')",
				params: "EXISTS (SELECT 1 FROM json_each(product.tags) WHERE json_extract_string(value, '$') = $1)",
			},
			sq: {sql: "EXISTS (SELECT 1 FROM json_each(product.tags) WHERE value = 'electronics')"},
		},
		`product.metadata.specs.color == "red"`: {
			duck:           {sql: "(product.metadata->'specs'->>'color') = 'red'"},
			mysql.New():    {sql: "product.metadata->>'$.specs.color' = 'red'"},
			postgres.New(): {sql: "product.metadata->'specs'->>'color' = 'red'"},
		},
	})
}

// productEnv is the conformance suite's product environment: a variable typed
// as a row of the product table, whose metadata is a JSON object and whose
// tags are a JSON array of text.
func productEnv(t *testing.T) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	schemas := map[string]schema.Schema{"product": schema.NewSchema([]schema.FieldSchema{
		{Name: "name", Type: "text"},
		{Name: "metadata", Type: "jsonb", IsJSON: true, IsJSONB: true},
		{Name: "tags", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true, ElementType: "text"},
	})}
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(pg.NewTypeProvider(schemas)),
		cel.Variable("product", cel.ObjectType("product")),
	)
	require.NoError(t, err)
	return env, []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}
}
