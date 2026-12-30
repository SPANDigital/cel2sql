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
// regex pattern held in a column, and a timestamp, with interval(n, DAY) of
// the SQL date types to add to it.
func fixesEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Strings(),
		cel.Variable("name", cel.StringType),
		cel.Variable("age", cel.IntType),
		cel.Variable("active", cel.BoolType),
		cel.Variable("tags", cel.ListType(cel.StringType)),
		cel.Variable("doc", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("lists", cel.MapType(cel.StringType, cel.ListType(cel.StringType))),
		cel.Variable("pattern", cel.StringType),
		cel.Variable("created_at", cel.TimestampType),
		// interval(n, DAY), and a timestamp plus or minus one.
		cel.Variable("DAY", cel.ObjectType("date_part")),
		cel.Function("interval", cel.Overload("interval_int_datepart",
			[]*cel.Type{cel.IntType, cel.ObjectType("date_part")}, cel.ObjectType("INTERVAL"))),
		cel.Function("_+_", cel.Overload("timestamp_add_interval",
			[]*cel.Type{cel.TimestampType, cel.ObjectType("INTERVAL")}, cel.TimestampType)),
		cel.Function("_-_", cel.Overload("timestamp_sub_interval",
			[]*cel.Type{cel.TimestampType, cel.ObjectType("INTERVAL")}, cel.TimestampType)),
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
// parenthesized before it is indexed. Other dialects are unchanged
// (conformance case arrays/list_index_literal).
func TestPostgreSQLIndexedListIsParenthesized(t *testing.T) {
	pg, duck := postgres.New(), duckdb.New()
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`[1, 2, 3][0] == 1`: {
			pg: {sql: "(ARRAY[1, 2, 3])[1] = 1", params: "(ARRAY[$1, $2, $3])[1] = $4"},
		},
		`[name, "z"][1] == "z"`: {pg: {sql: "(ARRAY[name, 'z'])[2] = 'z'"}},
		`name.split(",")[1] == "b"`: {
			pg:   {sql: "(regexp_split_to_array(name, '***=' || ','))[2] = 'b'"},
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
		`tags.all(t, t != "x")`:        {duck: {sql: "CASE WHEN tags IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(t) WHERE NOT (t IS DISTINCT FROM 'x')) END"}},
		`tags.exists_one(t, t == "x")`: {duck: {sql: "(SELECT COUNT(*) FROM UNNEST(tags) AS _t(t) WHERE t = 'x') = 1"}},
		`tags.filter(t, t != "x")`:     {duck: {sql: "ARRAY(SELECT t FROM UNNEST(tags) AS _t(t) WHERE t IS DISTINCT FROM 'x')"}},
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
// conformance suite uses for JSON. The inline forms on every dialect are
// conformance cases json/json_array_membership and json/json_nested_access.
func TestDuckDBJSONArrayMembershipComparesText(t *testing.T) {
	env, opts := productEnv(t)
	duck := duckdb.New()
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		`"electronics" in product.tags`: {
			duck: {
				sql:    "EXISTS (SELECT 1 FROM json_each(product.tags) WHERE json_extract_string(value, '$') = 'electronics')",
				params: "EXISTS (SELECT 1 FROM json_each(product.tags) WHERE json_extract_string(value, '$') = $1)",
			},
		},
	})
}

// productEnv is the conformance suite's product environment: a variable typed
// as a row of the product table, whose metadata is a JSON object, whose tags
// are a JSON array of text and whose items a JSON array of objects.
func productEnv(t *testing.T) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	schemas := map[string]schema.Schema{"product": schema.NewSchema([]schema.FieldSchema{
		{Name: "name", Type: "text"},
		{Name: "metadata", Type: "jsonb", IsJSON: true, IsJSONB: true},
		{Name: "tags", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true, ElementType: "text"},
		{Name: "items", Type: "jsonb", IsJSON: true, IsJSONB: true, Repeated: true},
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
		`doc.brand == "Acme"`: {duck: {sql: "doc->>'brand' = 'Acme'", params: "doc->>'brand' = $1"}},
		// Below the top of the condition a comparison of a dyn JSON value is
		// the ELSE of a JSON null test, where something stands to its left
		// (conformance SPEC.md, "Missing keys and JSON null").
		`!(doc.brand == "Acme")`: {duck: {
			sql: "NOT (CASE WHEN json_type(doc->'brand') = 'NULL' THEN FALSE ELSE (doc->>'brand') = 'Acme' END)",
		}},
		`doc.brand == "Acme" ? name == "a" : name == "b"`: {duck: {
			sql: "CASE CASE WHEN json_type(doc->'brand') = 'NULL' THEN FALSE ELSE (doc->>'brand') = 'Acme' END WHEN TRUE THEN name IS NOT DISTINCT FROM 'a' WHEN FALSE THEN name IS NOT DISTINCT FROM 'b' END",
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
		`name == "a" && size(lists.labels) == 2`:  {duck: {sql: "name = 'a' AND json_array_length(lists->'labels') = 2"}},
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
			postgres.New(): {sql: "jsonb_array_length(lists->'labels') = 2"},
			mysql.New():    {sql: "JSON_LENGTH(lists->'$.labels') = 2"},
			duckdb.New():   {sql: "json_array_length(lists->'labels') = 2"},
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
			pg: {sql: "'z' = ANY(CASE WHEN tags IS NOT NULL THEN tags || ARRAY['z'] END)"},
		},
		`size(tags + ["a"] + ["b"]) == 4`: {my: {
			sql: "JSON_LENGTH(JSON_MERGE_PRESERVE(JSON_MERGE_PRESERVE(tags, JSON_ARRAY('a')), JSON_ARRAY('b'))) = 4",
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
			mysql.New(): {sql: "REGEXP_LIKE(name, '^alice$', 'i')", params: "REGEXP_LIKE(name, '^alice$', 'i')"},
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
			opensearch.New(): {sql: `(name REGEXP CONCAT('[\\s\\S]*(?:', pattern, ')[\\s\\S]*')) = 1`},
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

// numbersEnv declares counts, a map<string,int> held in one JSON column, and
// items, a map whose values are lists of JSON objects.
func numbersEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Strings(),
		cel.Variable("counts", cel.MapType(cel.StringType, cel.IntType)),
		cel.Variable("items", cel.MapType(cel.StringType, cel.ListType(cel.MapType(cel.StringType, cel.DynType)))),
		cel.Variable("age", cel.IntType),
	)
	require.NoError(t, err)
	return env
}

var numbersOpts = []cel2sql.ConvertOption{cel2sql.WithJSONVariables("counts", "items")}

// A JSON number is converted wherever it is compared or is an operand of
// arithmetic, on either side (conformance suite v0.5.0, "JSON numbers"). As
// an operand of *, / or unary minus the conversion is parenthesized once
// more, since on MySQL, SQLite and Spark it is (x) + 0, and (x) + 0 * 2 would
// be x.
func TestJSONNumberIsConvertedInEveryPosition(t *testing.T) {
	runFixes(t, numbersEnv(t), numbersOpts, map[string]map[dialect.Dialect]fixWant{
		`counts.one * 2 == 2`: {
			postgres.New(): {sql: "((counts->>'one')::numeric) * 2 = 2"},
			mysql.New():    {sql: "((counts->>'$.one') + 0) * 2 = 2"},
			bigquery.New(): {sql: "(CAST(JSON_VALUE(counts, '$.one') AS FLOAT64)) * 2 = 2"},
		},
		`-counts.one < 0`: {
			postgres.New(): {sql: "-((counts->>'one')::numeric) < 0"},
			sqlite.New():   {sql: "-((json_extract(counts, '$.one')) + 0) < 0"},
		},
		`age - counts.one > 1`: {
			postgres.New(): {sql: "age - (counts->>'one')::numeric > 1", params: "age - (counts->>'one')::numeric > $1"},
			duckdb.New():   {sql: "age - (counts->>'one')::DOUBLE > 1"},
		},
		`counts["one"] == age`: {
			postgres.New(): {sql: "(counts->>'one')::numeric = age"},
			spark.New():    {sql: "(get_json_object(counts, '$.one')) + 0 = age"},
		},
	})
}

// A comprehension over a list of JSON objects held in a JSON value expands it
// as JSON: jsonb_array_elements on PostgreSQL, a cast to JSON[] on DuckDB, so
// that the element's fields are read with the JSON operators.
func TestComprehensionOverJSONListOfObjects(t *testing.T) {
	runFixes(t, numbersEnv(t), numbersOpts, map[string]map[dialect.Dialect]fixWant{
		`items.list.exists(i, i.name == "a")`: {
			postgres.New(): {sql: "EXISTS (SELECT 1 FROM jsonb_array_elements(items->'list') AS i WHERE i->>'name' = 'a')"},
			duckdb.New():   {sql: "EXISTS (SELECT 1 FROM UNNEST(CAST(items->'list' AS JSON[])) AS _t(i) WHERE i->>'name' = 'a')"},
			bigquery.New(): {sql: "EXISTS (SELECT 1 FROM UNNEST(JSON_QUERY_ARRAY(JSON_QUERY(items, '$.list'))) AS i WHERE JSON_VALUE(i, '$.name') = 'a')"},
			mysql.New():    {sql: "(SELECT COUNT(*) FROM JSON_TABLE(items->>'$.list', '$[*]' COLUMNS(value JSON PATH '$')) AS i WHERE i.value->>'$.name' = 'a') > 0"},
			sqlite.New():   {sql: "EXISTS (SELECT 1 FROM json_each(json_extract(items, '$.list')) AS i WHERE json_extract(i.value, '$.name') = 'a')"},
		},
	})
}

// On MySQL, a comprehension over a list held in JSON whose elements are read
// as JSON, such as objects whose fields it reads, takes them through a JSON
// column of JSON_TABLE; a list of strings or of dyn elements used as scalars
// keeps a TEXT column. A TEXT column is NULL for an object, so before, a
// comprehension over a dyn list of objects selected nothing (conformance
// suite v0.7.0, json/json_dyn_list_objects_*). The same holds for the list
// that a map or filter reads.
func TestMySQLJSONListOfObjectsUsesAJSONColumn(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`doc.variants.exists(v, v.color == "red")`: {
			mysql.New(): {
				sql:    "(SELECT COUNT(*) FROM JSON_TABLE(doc->>'$.variants', '$[*]' COLUMNS(value JSON PATH '$')) AS v WHERE v.value->>'$.color' = 'red') > 0",
				params: "(SELECT COUNT(*) FROM JSON_TABLE(doc->>'$.variants', '$[*]' COLUMNS(value JSON PATH '$')) AS v WHERE v.value->>'$.color' = ?) > 0",
			},
		},
		`doc.variants.filter(v, has(v.sku.code)).size() > 0`: {
			mysql.New(): {sql: "CASE WHEN doc->'$.variants' IS NOT NULL THEN COALESCE(JSON_LENGTH((SELECT JSON_ARRAYAGG(v.value) FROM JSON_TABLE(doc->>'$.variants', '$[*]' COLUMNS(value JSON PATH '$')) AS v " +
				"WHERE JSON_CONTAINS_PATH(v.value, 'one', '$.sku.code'))), 0) END > 0"},
		},
		`doc.labels.exists(l, l == "x")`: {
			mysql.New(): {sql: "(SELECT COUNT(*) FROM JSON_TABLE(doc->>'$.labels', '$[*]' COLUMNS(value TEXT PATH '$')) AS l WHERE l.value = 'x') > 0"},
		},
		`lists.labels.exists(l, l == "x")`: {
			mysql.New(): {sql: "(SELECT COUNT(*) FROM JSON_TABLE(lists->>'$.labels', '$[*]' COLUMNS(value TEXT PATH '$')) AS l WHERE l.value = 'x') > 0"},
		},
	})
}

// indexOf and lastIndexOf use the dialect's position function: INSTR on
// SQLite, which has no POSITION(x IN y), and STRPOS on BigQuery. lastIndexOf
// needs REVERSE, which SQLite does not have. (Conformance suite v0.5.0,
// strings/index_of and strings/reverse.)
func TestStringPositionAndReverseFollowTheDialect(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.indexOf("b", 1) == 2`: {
			sqlite.New():   {sql: "CASE WHEN INSTR(SUBSTRING(name, 2), 'b') > 0 THEN INSTR(SUBSTRING(name, 2), 'b') + 1 - 1 ELSE -1 END = 2"},
			bigquery.New(): {sql: "CASE WHEN STRPOS(SUBSTRING(name, 2), 'b') > 0 THEN STRPOS(SUBSTRING(name, 2), 'b') + 1 - 1 ELSE -1 END = 2"},
			postgres.New(): {sql: "CASE WHEN POSITION('b' IN SUBSTRING(name, 2)) > 0 THEN POSITION('b' IN SUBSTRING(name, 2)) + 1 - 1 ELSE -1 END = 2"},
		},
		`name.lastIndexOf("b") == 2`: {
			bigquery.New(): {sql: "CASE WHEN STRPOS(REVERSE(name), REVERSE('b')) > 0 THEN LENGTH(name) - STRPOS(REVERSE(name), REVERSE('b')) - LENGTH('b') + 1 ELSE -1 END = 2"},
			postgres.New(): {sql: "CASE WHEN POSITION(REVERSE('b') IN REVERSE(name)) > 0 THEN LENGTH(name) - POSITION(REVERSE('b') IN REVERSE(name)) - LENGTH('b') + 1 ELSE -1 END = 2"},
		},
	})
	for _, expr := range []string{`name.lastIndexOf("b") == 2`, `name.reverse() == "bob"`} {
		ast, issues := fixesEnv(t).Compile(expr)
		require.NoError(t, issues.Err())
		_, err := cel2sql.Convert(ast, cel2sql.WithDialect(sqlite.New()))
		require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, expr)
	}
}

// On MySQL a LIKE pattern built at run time is joined to '%' with CONCAT, as
// || is logical OR there; for endsWith as for startsWith. (Conformance suite
// v0.5.0, comprehensions/exists_starts_with_element.)
func TestMySQLLikePatternUsesConcat(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.endsWith(pattern)`: {
			mysql.New():    {sql: `name LIKE CONCAT('%', REPLACE(REPLACE(REPLACE(pattern, '\\', '\\\\'), '%', '\\%'), '_', '\\_')) ESCAPE '\\'`},
			postgres.New(): {sql: `name LIKE '%' || REPLACE(REPLACE(REPLACE(pattern, '\', '\\'), '%', '\%'), '_', '\_') ESCAPE E'\\'`},
		},
	})
}

// On MySQL the list a map or filter builds is a derived table when another
// comprehension iterates it: a subquery inside JSON_TABLE's argument does not
// see the row's columns. (Conformance suite v0.5.0,
// comprehensions/map_then_exists.) The map with a filter is written the same
// way, and the derived table counts toward the nesting limit.
func TestMySQLListComprehensionSourceIsADerivedTable(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`tags.map(t, t != "x", t + "!").exists(y, y == "x!!")`: {
			mysql.New(): {sql: "(SELECT COUNT(*) FROM (SELECT CONCAT(t.value, '!') AS value FROM JSON_TABLE(tags, '$[*]' COLUMNS(value TEXT PATH '$')) AS t WHERE NOT (t.value <=> 'x')) AS y WHERE y.value = 'x!!') > 0"},
		},
	})
	// Three levels: exists, map, exists. A fourth is over the limit, as it is
	// where the map is an array subquery (PostgreSQL).
	ast, issues := fixesEnv(t).Compile(`tags.exists(a, tags.map(c, c + a).exists(d, d == "x"))`)
	require.NoError(t, issues.Err())
	_, err := cel2sql.Convert(ast, cel2sql.WithDialect(mysql.New()))
	require.NoError(t, err)
	ast, issues = fixesEnv(t).Compile(`tags.exists(b, tags.exists(a, tags.map(c, c + a).exists(d, d == b)))`)
	require.NoError(t, issues.Err())
	for _, d := range []dialect.Dialect{mysql.New(), postgres.New()} {
		_, err = cel2sql.Convert(ast, cel2sql.WithDialect(d))
		require.ErrorIs(t, err, cel2sql.ErrMaxComprehensionDepthExceeded, d.Name())
	}
}

// On PostgreSQL a JSON access on the right of || or of ~ is parenthesized:
// both have the precedence of ->> and group left to right. (Conformance suite
// v0.5.0, json/json_string_concat_left.)
func TestPostgreSQLJSONAccessRightOfConcatOrRegexIsParenthesized(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`"Acme".matches(doc.brand)`: {
			postgres.New(): {sql: "'Acme' ~ (doc->>'brand')"},
		},
		`name + doc.brand == "xAcme"`: {
			postgres.New(): {sql: "name || (doc->>'brand') = 'xAcme'"},
			sqlite.New():   {sql: "name || json_extract(doc, '$.brand') = 'xAcme'"},
		},
	})
}

// size() of a split() takes no COALESCE(..., 0), which made the length of a
// NULL string's split 0, where CEL fails on null.split(); on PostgreSQL it is
// CARDINALITY, as ARRAY_LENGTH(a, 1) is NULL for an empty array. The size() of
// a list column has no COALESCE either (SPEC.md, "NULL list columns"). (Conformance suite v0.14.1, SPEC.md,
// "Splitting a string"; the suite has no split with a limit.)
func TestSplitSizeTakesNoCoalesce(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.split(" ", 2).size() == 2`: {
			postgres.New(): {sql: "CARDINALITY(CASE WHEN CARDINALITY(regexp_split_to_array(name, '***=' || ' ')) > 2 THEN (regexp_split_to_array(name, '***=' || ' '))[1:1] || ARRAY_TO_STRING((regexp_split_to_array(name, '***=' || ' '))[2:], ' ') ELSE regexp_split_to_array(name, '***=' || ' ') END) = 2"},
			duckdb.New():   {sql: "array_length(CASE WHEN array_length(STRING_SPLIT(name, ' ')) > 2 THEN STRING_SPLIT(name, ' ')[1:1] || [array_to_string(STRING_SPLIT(name, ' ')[2:], ' ')] ELSE STRING_SPLIT(name, ' ') END) = 2"},
			bigquery.New(): {sql: "ARRAY_LENGTH(CASE WHEN ARRAY_LENGTH(SPLIT(name, ' ')) > 2 THEN ARRAY_CONCAT(ARRAY_SLICE(SPLIT(name, ' '), 0, 0), [ARRAY_TO_STRING(ARRAY_SLICE(SPLIT(name, ' '), 1, -1), ' ')]) ELSE SPLIT(name, ' ') END) = 2"},
			spark.New():    {sql: "array_size(split(name, ' ', 2)) = 2"},
		},
		`name.split(" ", 0).size() == 0`: {
			postgres.New(): {sql: "CARDINALITY(CASE WHEN name IS NOT NULL THEN ARRAY[]::text[] END) = 0"},
		},
		`size(tags) == 2`: {
			postgres.New(): {sql: "CARDINALITY(tags) = 2"},
			duckdb.New():   {sql: "array_length(tags) = 2"},
			bigquery.New(): {sql: "ARRAY_LENGTH(tags) = 2"},
			spark.New():    {sql: "array_size(tags) = 2"},
		},
	})
}

// A split with a limit is written as a CASE expression (n = 0 and 1 on every
// dialect with a split, n >= 2 except on Spark), which an index puts in
// parentheses, for a dynamic index as for a constant one. Spark takes the
// limit itself, as a number that is never bound. (Conformance suite v0.15.0,
// strings/split_limit_rest, which asserts a constant index only.)
func TestSplitWithLimitIndexed(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name.split(" ", 2)[age] == "x"`: {
			postgres.New(): {
				sql:    "(CASE WHEN CARDINALITY(regexp_split_to_array(name, '***=' || ' ')) > 2 THEN (regexp_split_to_array(name, '***=' || ' '))[1:1] || ARRAY_TO_STRING((regexp_split_to_array(name, '***=' || ' '))[2:], ' ') ELSE regexp_split_to_array(name, '***=' || ' ') END)[age + 1] = 'x'",
				params: "(CASE WHEN CARDINALITY(regexp_split_to_array(name, '***=' || $1)) > 2 THEN (regexp_split_to_array(name, '***=' || $2))[1:1] || ARRAY_TO_STRING((regexp_split_to_array(name, '***=' || $3))[2:], $4) ELSE regexp_split_to_array(name, '***=' || $5) END)[age + 1] = $6",
			},
			duckdb.New(): {
				sql: "(CASE WHEN array_length(STRING_SPLIT(name, ' ')) > 2 THEN STRING_SPLIT(name, ' ')[1:1] || [array_to_string(STRING_SPLIT(name, ' ')[2:], ' ')] ELSE STRING_SPLIT(name, ' ') END)[age + 1] = 'x'",
			},
			bigquery.New(): {
				sql: "(CASE WHEN ARRAY_LENGTH(SPLIT(name, ' ')) > 2 THEN ARRAY_CONCAT(ARRAY_SLICE(SPLIT(name, ' '), 0, 0), [ARRAY_TO_STRING(ARRAY_SLICE(SPLIT(name, ' '), 1, -1), ' ')]) ELSE SPLIT(name, ' ') END)[SAFE_OFFSET(age)] = 'x'",
			},
			spark.New(): {sql: "get(split(name, ' ', 2), age) = 'x'", params: "get(split(name, ?, 2), age) = ?"},
		},
		`name.split(" ", 1)[0] == "x"`: {
			postgres.New(): {sql: "(CASE WHEN name IS NOT NULL THEN ARRAY[name] END)[1] = 'x'"},
			duckdb.New():   {sql: "(CASE WHEN name IS NOT NULL THEN [name] END)[1] = 'x'"},
			bigquery.New(): {sql: "(CASE WHEN name IS NOT NULL THEN [name] END)[SAFE_OFFSET(0)] = 'x'"},
			spark.New():    {sql: "get((CASE WHEN name IS NOT NULL THEN array(name) END), 0) = 'x'"},
		},
	})
}

// A dialect with no split rejects a split with a limit of 0 or 1 as it rejects
// any other split, though neither form splits. (Conformance suite v0.15.0,
// strings/split_limit_zero and strings/split_limit_one, which do not assert
// OpenSearch.)
func TestSplitWithLimitZeroOrOneIsUnsupportedWithoutSplit(t *testing.T) {
	env := fixesEnv(t)
	for _, expr := range []string{`name.split(" ", 0) == []`, `name.split(" ", 1) == ["x"]`} {
		for _, d := range []dialect.Dialect{mysql.New(), sqlite.New(), opensearch.New()} {
			t.Run(expr+"/"+string(d.Name()), func(t *testing.T) {
				ast, issues := env.Compile(expr)
				require.NoError(t, issues.Err())
				_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
				require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
			})
		}
	}
}

// An interval added to or subtracted from a time or a CEL timestamp follows
// the rules for a date and a datetime: on SQLite it is a modifier of time()
// or datetime(), negated for a subtraction, and on OpenSearch, where a
// timestamp has no + with an INTERVAL, it is DATE_ADD or DATE_SUB. A quantity
// that is not an unsigned literal is in parentheses on SQLite and multiplies a
// one-unit interval on Spark. (Conformance suite v0.15.0, SPEC.md "Intervals";
// its cases cover a date and a datetime only.)
func TestIntervalArithmeticOnTimeAndTimestamp(t *testing.T) {
	res, err := testutil.NewTimestampEnv()
	require.NoError(t, err)
	runFixes(t, res.Env, res.Opts, map[string]map[dialect.Dialect]fixWant{
		`created_at + interval(-2, DAY) > created_at`: {
			sqlite.New():     {sql: "julianday(created_at, (-2)||' days') > julianday(created_at)", params: "julianday(created_at, (?)||' days') > julianday(created_at)"},
			opensearch.New(): {sql: "DATE_ADD(created_at, INTERVAL -2 DAY) > created_at", params: "DATE_ADD(created_at, INTERVAL ? DAY) > created_at"},
			spark.New():      {sql: "created_at + INTERVAL -2 DAY > created_at", params: "created_at + (?) * INTERVAL 1 DAY > created_at"},
			postgres.New():   {sql: "created_at + INTERVAL '-2 DAY' > created_at", params: "created_at + ($1) * INTERVAL '1 DAY' > created_at"},
		},
		`created_at - interval(age - 19, DAY) > created_at`: {
			sqlite.New():     {sql: "julianday(created_at, -(age - 19)||' days') > julianday(created_at)"},
			opensearch.New(): {sql: "DATE_SUB(created_at, INTERVAL age - 19 DAY) > created_at"},
			spark.New():      {sql: "created_at - (age - 19) * INTERVAL 1 DAY > created_at"},
		},
		`fixed_time + interval(2, HOUR) == fixed_time`: {
			sqlite.New(): {sql: "time(fixed_time, '+'||2||' hours') = fixed_time", params: "time(fixed_time, (?)||' hours') = fixed_time"},
		},
		`fixed_time - interval(2, HOUR) == fixed_time`: {
			sqlite.New(): {sql: "time(fixed_time, '-'||2||' hours') = fixed_time", params: "time(fixed_time, -(?)||' hours') = fixed_time"},
		},
		`scheduled_at - interval(1, MONTH) == scheduled_at`: {
			sqlite.New(): {sql: "datetime(scheduled_at, '-'||1||' months') = scheduled_at", params: "datetime(scheduled_at, -(?)||' months') = scheduled_at"},
		},
	})
}
