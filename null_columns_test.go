package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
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
)

// The rules of conformance SPEC.md, "NULL columns", "NULL list columns" and
// "Comparisons with true and false", in the forms that the suite's cases do
// not reach.

// Two columns compared are null-safe as a column and a literal are; an
// operand that is not a column, or null, keeps the plain operators.
func TestNullSafeComparisonOfColumns(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name != pattern`: {
			postgres.New(): {sql: "name IS DISTINCT FROM pattern"},
			mysql.New():    {sql: "NOT (name <=> pattern)"},
			sqlite.New():   {sql: "name IS NOT pattern"},
			spark.New():    {sql: "NOT (name <=> pattern)"},
		},
		`!(name == pattern)`: {
			postgres.New(): {sql: "NOT (name IS NOT DISTINCT FROM pattern)"},
			sqlite.New():   {sql: "NOT (name IS pattern)"},
		},
		// At the top == of two columns is null-safe too: CEL's
		// null == null is true (suite v0.27.0).
		`name == pattern`: {postgres.New(): {sql: "name IS NOT DISTINCT FROM pattern"}},
		// A column compared with a literal keeps = at the top.
		`name == "a"`: {postgres.New(): {sql: "name = 'a'"}},
		// A parameter is bound as the literal it replaces.
		`age != 20`: {
			postgres.New(): {sql: "age IS DISTINCT FROM 20", params: "age IS DISTINCT FROM $1"},
			bigquery.New(): {sql: "age IS DISTINCT FROM 20", params: "age IS DISTINCT FROM @p1"},
		},
		// Any other expression is NULL only where CEL fails.
		`size(name) != 3`: {postgres.New(): {sql: "LENGTH(name) != 3"}},
		// A dyn JSON value has its own JSON null test.
		`doc.brand != "Acme"`: {
			postgres.New(): {sql: "CASE WHEN jsonb_typeof(doc->'brand') = 'null' THEN TRUE ELSE doc->>'brand' != 'Acme' END"},
		},
	})
}

// On OpenSearch two columns compared by == or != have no form, wherever the
// comparison is: NOT name = pattern selects a document with neither field.
// An operand that is not a column, or a literal, keeps its form.
func TestSearchQueryRefusesTwoColumns(t *testing.T) {
	env := fixesEnv(t)
	for _, expr := range []string{
		`name != pattern`,
		`name == pattern`,
		`!(name == pattern)`,
		`age > 1 && name == pattern`,
		`(name == pattern ? 1 : 0) == 1`,
	} {
		t.Run(expr, func(t *testing.T) {
			ast, issues := env.Compile(expr)
			require.NoError(t, issues.Err())
			_, err := cel2sql.Convert(ast, append(fixesOpts, cel2sql.WithDialect(opensearch.New()))...)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
			_, err = cel2sql.ConvertParameterized(ast, append(fixesOpts, cel2sql.WithDialect(opensearch.New()))...)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		})
	}
	runFixes(t, env, fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`name != "x"`:    {opensearch.New(): {sql: "NOT name = 'x'"}},
		`age + 1 != age`: {opensearch.New(): {sql: "age + 1 != age"}},
	})
}

// A field of a row-typed variable is a column; one held in JSON is not. With
// no schema, a field whose checked type is a scalar is a column.
func TestNullSafeComparisonOfRowFields(t *testing.T) {
	schemas := map[string]schema.Schema{"product": schema.NewSchema([]schema.FieldSchema{
		{Name: "name", Type: "text"},
		{Name: "metadata", Type: "jsonb", IsJSON: true, IsJSONB: true},
	})}
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(pg.NewTypeProvider(schemas)),
		cel.Variable("product", cel.ObjectType("product")),
	)
	require.NoError(t, err)
	pgd, my := postgres.New(), mysql.New()
	cases := map[string]map[dialect.Dialect]fixWant{
		`product.name != "x"`: {
			pgd: {sql: "product.name IS DISTINCT FROM 'x'"},
			my:  {sql: "NOT (product.name <=> 'x')"},
		},
		`!(product.name in ["a", "b"])`: {
			pgd: {sql: "NOT (CASE WHEN product.name IS NULL THEN FALSE ELSE product.name = ANY(ARRAY['a', 'b']) END)"},
			// JSON_OVERLAPS(JSON_ARRAY(NULL), ...) is false already.
			my: {sql: "NOT (JSON_OVERLAPS(JSON_ARRAY(product.name), JSON_ARRAY('a', 'b')))"},
		},
	}
	runFixes(t, env, []cel2sql.ConvertOption{cel2sql.WithSchemas(schemas)}, cases)
	runFixes(t, env, nil, map[string]map[dialect.Dialect]fixWant{
		`product.name != "x"`: {pgd: {sql: "product.name IS DISTINCT FROM 'x'"}},
	})
}

// A list column is guarded where its form is not NULL for a NULL list: never
// on BigQuery, which stores no NULL array, and for membership only on SQLite
// and DuckDB.
func TestNullListColumnGuards(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`!("a" in tags)`: {
			postgres.New(): {sql: "NOT ('a' = ANY(tags))"},
			duckdb.New():   {sql: "NOT (CASE WHEN tags IS NOT NULL THEN 'a' = ANY(tags) END)"},
			bigquery.New(): {sql: "NOT ('a' IN UNNEST(tags))"},
			spark.New():    {sql: "NOT (array_contains(tags, 'a'))"},
		},
		// At the top neither membership nor exists() is guarded.
		`"a" in tags && tags.exists(t, t == "b")`: {
			duckdb.New(): {sql: "'a' = ANY(tags) AND EXISTS (SELECT 1 FROM UNNEST(tags) AS _t(t) WHERE t = 'b')"},
		},
		// all() is guarded at the top too, but not on BigQuery.
		`tags.all(t, t != "a")`: {
			postgres.New(): {sql: "CASE WHEN tags IS NOT NULL THEN NOT EXISTS (SELECT 1 FROM UNNEST(tags) AS t WHERE NOT (t IS DISTINCT FROM 'a')) END"},
			bigquery.New(): {sql: "NOT EXISTS (SELECT 1 FROM UNNEST(tags) AS t WHERE NOT (t IS DISTINCT FROM 'a'))"},
		},
		`!tags.exists_one(t, t == "a")`: {
			postgres.New(): {sql: "NOT (CASE WHEN tags IS NOT NULL THEN (SELECT COUNT(*) FROM UNNEST(tags) AS t WHERE t = 'a') = 1 END)"},
			bigquery.New(): {sql: "NOT (SELECT COUNT(*) FROM UNNEST(tags) AS t WHERE t = 'a') = 1"},
		},
		// size() of a list column is NULL for a NULL column.
		`size(tags) == 0`: {
			mysql.New():  {sql: "JSON_LENGTH(tags) = 0"},
			sqlite.New(): {sql: "json_array_length(tags) = 0"},
		},
	})
}

// A boolean expression that is not a column, compared with true or false, is
// (e) != TRUE wherever it is and (e) = TRUE below the top; at the top == keeps
// IS. A boolean column keeps IS everywhere.
func TestComparisonWithBooleanLiterals(t *testing.T) {
	runFixes(t, fixesEnv(t), fixesOpts, map[string]map[dialect.Dialect]fixWant{
		`(age > 30) == true`:     {postgres.New(): {sql: "age > 30 IS TRUE"}},
		`(age > 30) != false`:    {postgres.New(): {sql: "(age > 30) != FALSE"}},
		`!((age > 30) == true)`:  {postgres.New(): {sql: "NOT ((age > 30) = TRUE)"}},
		`(age > 30) != true`:     {opensearch.New(): {sql: "(age > 30) != true"}},
		`!((age > 30) != false)`: {opensearch.New(): {sql: "(age > 30) = false"}},
	})
}

// A dialect without dialect.NullSafeComparisonWriter keeps the plain
// operators.
func TestNullSafeComparisonNeedsTheDialectWriter(t *testing.T) {
	ast, issues := fixesEnv(t).Compile(`name != "a"`)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, cel2sql.WithDialect(plainDialect{postgres.New()}))
	require.NoError(t, err)
	assert.Equal(t, "name != 'a'", got)
}

// plainDialect is PostgreSQL without its optional interfaces.
type plainDialect struct{ dialect.Dialect }
