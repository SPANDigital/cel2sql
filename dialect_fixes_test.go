package cel2sql_test

import (
	"strings"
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
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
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
// WithJSONVariables, a JSON document whose values are lists of strings, a
// regex pattern held in a column, and a timestamp.
func fixesEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Strings(),
		cel.Variable("name", cel.StringType),
		cel.Variable("age", cel.IntType),
		cel.Variable("tags", cel.ListType(cel.StringType)),
		cel.Variable("doc", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("lists", cel.MapType(cel.StringType, cel.ListType(cel.StringType))),
		cel.Variable("pattern", cel.StringType),
		cel.Variable("created_at", cel.TimestampType),
	)
	require.NoError(t, err)
	return env
}

var fixesOpts = []cel2sql.ConvertOption{cel2sql.WithJSONVariables("doc", "lists")}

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

// DuckDB before 2.0 parses -> and ->> with lower precedence than whatever
// stands to their left in the same expression, so a JSON access that is an
// operand is parenthesized, except where nothing can precede it: the left
// operand of a comparison that is a whole condition or the whole of a
// parenthesized group. Other dialects are unchanged. (Conformance suite
// v0.4.0, SPEC.md "JSON access on DuckDB".)
func TestDuckDBJSONAccessOperandIsParenthesized(t *testing.T) {
	duck, pg := duckdb.New(), postgres.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		// Bare: nothing can precede the access.
		`doc.brand == "Acme"`:    {duck: {sql: "doc->>'brand' = 'Acme'", params: "doc->>'brand' = $1"}},
		`!(doc.brand == "Acme")`: {duck: {sql: "NOT (doc->>'brand' = 'Acme')"}},
		`doc.brand == "Acme" ? name == "a" : name == "b"`: {duck: {
			sql: "CASE WHEN doc->>'brand' = 'Acme' THEN name = 'a' ELSE name = 'b' END",
		}},
		// Parenthesized: something stands, or may stand, to its left.
		`name == "a" && doc.brand == "Acme"`: {
			duck: {sql: "name = 'a' AND (doc->>'brand') = 'Acme'", params: "name = $1 AND (doc->>'brand') = $2"},
			pg:   {sql: "name = 'a' AND doc->>'brand' = 'Acme'"},
		},
		`doc.brand == "Acme" || doc.brand == "Globex"`: {
			duck: {sql: "(doc->>'brand') = 'Acme' OR (doc->>'brand') = 'Globex'"},
			pg:   {sql: "doc->>'brand' = 'Acme' OR doc->>'brand' = 'Globex'"},
		},
		`"Acme" == doc.brand`: {
			duck: {sql: "'Acme' = (doc->>'brand')", params: "$1 = (doc->>'brand')"},
			pg:   {sql: "'Acme' = doc->>'brand'"},
		},
		`doc["brand"] == "Acme" || name == "a"`: {duck: {sql: "(doc->>'brand') = 'Acme' OR name = 'a'"}},
		`name == "a" || doc.brand.startsWith("Gl")`: {duck: {
			sql: "name = 'a' OR (doc->>'brand') LIKE 'Gl%' ESCAPE '\\'",
		}},
		`doc.brand.startsWith("Gl")`: {duck: {sql: "doc->>'brand' LIKE 'Gl%' ESCAPE '\\'"}},
		`name == "a" && doc.brand in ["Acme", "Globex"]`: {duck: {
			sql: "name = 'a' AND (doc->>'brand') = ANY(['Acme', 'Globex'])",
		}},
		// A chain of two steps is already parenthesized, and a function
		// argument begins its own expression.
		`name == "a" && doc.specs.color == "red"`: {duck: {sql: "name = 'a' AND (doc->'specs'->>'color') = 'red'"}},
		`name == "a" && size(lists.labels) == 2`:  {duck: {sql: "name = 'a' AND COALESCE(json_array_length(lists->'labels'), 0) = 2"}},
	})
}

// A list held in a JSON value, such as doc.labels for a map<string,
// list<string>> in one JSON column, is a JSON array. Membership reads it as
// JSON and expands its elements, as for a JSON array column; it was read as
// text, which fails on PostgreSQL and DuckDB, and is not an array on BigQuery
// or Spark. (Conformance suite v0.4.0, json/json_list_membership.)
func TestJSONListMembershipReadsTheListAsJSON(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`"x" in lists.labels`: {
			postgres.New(): {
				sql:    "'x' = ANY(ARRAY(SELECT jsonb_array_elements_text(lists->'labels')))",
				params: "$1 = ANY(ARRAY(SELECT jsonb_array_elements_text(lists->'labels')))",
			},
			mysql.New():  {sql: "JSON_OVERLAPS(JSON_ARRAY('x'), lists->'$.labels')"},
			sqlite.New(): {sql: "EXISTS (SELECT 1 FROM json_each(json_extract(lists, '$.labels')) WHERE value = 'x')"},
			duckdb.New(): {
				sql:    "EXISTS (SELECT 1 FROM json_each(lists->'labels') WHERE json_extract_string(value, '$') = 'x')",
				params: "EXISTS (SELECT 1 FROM json_each(lists->'labels') WHERE json_extract_string(value, '$') = $1)",
			},
			bigquery.New(): {sql: "'x' IN UNNEST(JSON_VALUE_ARRAY(JSON_QUERY(lists, '$.labels')))"},
			spark.New():    {sql: "array_contains(from_json(get_json_object(lists, '$.labels'), 'ARRAY<STRING>'), 'x')"},
		},
		`size(lists.labels) == 2`: {
			postgres.New(): {sql: "COALESCE(jsonb_array_length(lists->'labels'), 0) = 2"},
			mysql.New():    {sql: "COALESCE(JSON_LENGTH(lists->'$.labels'), 0) = 2"},
			duckdb.New():   {sql: "COALESCE(json_array_length(lists->'labels'), 0) = 2"},
		},
		`name in lists.labels`: {duckdb.New(): {
			sql: "EXISTS (SELECT 1 FROM json_each(lists->'labels') WHERE json_extract_string(value, '$') = name)",
		}},
	})
}

// MySQL joins two lists with JSON_MERGE_PRESERVE: a list is a JSON array
// there, and || is logical OR. Other dialects keep ||. (Conformance suite
// v0.4.0, operators/list_concat_*.)
func TestMySQLListConcatenationUsesJSONMergePreserve(t *testing.T) {
	my, pg := mysql.New(), postgres.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`"z" in tags + ["z"]`: {
			my: {
				sql:    "JSON_OVERLAPS(JSON_ARRAY('z'), JSON_MERGE_PRESERVE(tags, JSON_ARRAY('z')))",
				params: "JSON_OVERLAPS(JSON_ARRAY(?), JSON_MERGE_PRESERVE(tags, JSON_ARRAY(?)))",
			},
			pg: {sql: "'z' = ANY(tags || ARRAY['z'])"},
		},
		`size(tags + ["a"] + ["b"]) == 4`: {my: {
			sql: "COALESCE(JSON_LENGTH((JSON_MERGE_PRESERVE(JSON_MERGE_PRESERVE(tags, JSON_ARRAY('a')), JSON_ARRAY('b')))), 0) = 4",
		}},
		`"b" in tags + (["a"] + ["b"])`: {my: {
			sql: "JSON_OVERLAPS(JSON_ARRAY('b'), JSON_MERGE_PRESERVE(tags, JSON_MERGE_PRESERVE(JSON_ARRAY('a'), JSON_ARRAY('b'))))",
		}},
	})
}

// A (?i) pattern ignores case: on MySQL with REGEXP_LIKE(x, p, 'i'), since
// REGEXP follows the column's collation; on BigQuery by keeping the flag in
// the RE2 pattern, as Spark does. (Conformance suite v0.4.0,
// regex/case_insensitive_flag.)
func TestRegexCaseInsensitiveFlagIsKept(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.matches("(?i)^alice$")`: {
			mysql.New():    {sql: "REGEXP_LIKE(name, '^alice$', 'i')", params: "REGEXP_LIKE(name, '^alice$', 'i')"},
			bigquery.New(): {sql: "REGEXP_CONTAINS(name, '(?i)^alice$')"},
			spark.New():    {sql: "name RLIKE '(?i)^alice$'"},
			postgres.New(): {sql: "name ~* '^alice$'"},
			duckdb.New():   {sql: "regexp_matches(name, '^alice$', 'i')"},
		},
		`name.matches("^alice$")`: {
			mysql.New():    {sql: "name REGEXP '^alice$'"},
			bigquery.New(): {sql: "REGEXP_CONTAINS(name, '^alice$')"},
		},
	})

	// A caller that passes caseInsensitive itself gets it honoured.
	var b strings.Builder
	require.NoError(t, bigquery.New().WriteRegexMatch(&b, func() error { b.WriteString("x"); return nil }, "a", true))
	assert.Equal(t, "REGEXP_CONTAINS(x, '(?i)a')", b.String())
}

// A pattern that is not a literal is matched with the operator or function
// each dialect uses for a literal one; it was ~ on every dialect.
// (Conformance suite v0.4.0, regex/pattern_from_column.)
func TestRegexPatternFromColumnUsesTheDialectsMatch(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.matches(pattern)`: {
			postgres.New():   {sql: "name ~ pattern", params: "name ~ pattern"},
			mysql.New():      {sql: "name REGEXP pattern"},
			duckdb.New():     {sql: "regexp_matches(name, pattern)"},
			bigquery.New():   {sql: "REGEXP_CONTAINS(name, pattern)"},
			spark.New():      {sql: "name RLIKE pattern"},
			opensearch.New(): {sql: "(name REGEXP pattern) = 1"},
		},
		`name.matches("^" + pattern)`: {
			postgres.New(): {sql: "name ~ ('^' || pattern)"},
			mysql.New():    {sql: "name REGEXP (CONCAT('^', pattern))"},
			duckdb.New():   {sql: "regexp_matches(name, ('^' || pattern))"},
		},
	})
	ast, issues := fixesEnv(t).Compile(`name.matches(pattern)`)
	require.NoError(t, issues.Err())
	_, err := cel2sql.Convert(ast, cel2sql.WithDialect(sqlite.New()))
	require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
}

// MySQL has no function that splits a string into an array, so split() is an
// unsupported-dialect-feature error there, as on SQLite. It was
// JSON_ARRAY(str), which ignores the delimiter. (Conformance suite v0.4.0,
// strings/split_size.)
func TestMySQLSplitIsUnsupported(t *testing.T) {
	env := fixesEnv(t)
	for _, expr := range []string{
		`name.split(" ").size() == 3`,
		`"a,b,c".split(",").size() == 3`,
		`name.split(",", 2).size() == 2`,
	} {
		t.Run(expr, func(t *testing.T) {
			ast, issues := env.Compile(expr)
			require.NoError(t, issues.Err())
			_, err := cel2sql.Convert(ast, cel2sql.WithDialect(mysql.New()))
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
			_, err = cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(mysql.New()))
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		})
	}
}
