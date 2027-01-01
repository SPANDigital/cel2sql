package cel2sql_test

import (
	"strings"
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
)

// sqlDialects are the dialects that write a JSON key inside a quoted string
// or path.
func sqlDialects() map[string]dialect.Dialect {
	return map[string]dialect.Dialect{
		"postgres": postgres.New(),
		"mysql":    mysql.New(),
		"sqlite":   sqlite.New(),
		"duckdb":   duckdb.New(),
		"bigquery": bigquery.New(),
		"spark":    spark.New(),
	}
}

// TestJSONKeysMeetNoReservedWords: a JSON key is data inside a quoted path,
// so no reserved word applies to it, read as a field, by index, in a nested
// path or under has(); OpenSearch, which writes a key bare, refuses a key on
// its list (conformance SPEC.md, "Reserved words", JSON keys).
func TestJSONKeysMeetNoReservedWords(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("page", cel.MapType(cel.StringType, cel.DynType)))
	require.NoError(t, err)
	exprs := []string{
		`page.update == "now"`,
		`page["select"] == "yes"`,
		`page.qualify == "low"`,
		`page.lateral.select == "no"`,
		`page.select.lateral == "no"`,
		`has(page.update)`,
		`has(page.select.lateral)`,
	}
	for _, expr := range exprs {
		ast, iss := env.Compile(expr)
		require.NoError(t, iss.Err(), expr)
		for name, d := range sqlDialects() {
			_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d), cel2sql.WithJSONVariables("page"))
			assert.NoError(t, err, "%s on %s", expr, name)
		}
		_, err := cel2sql.Convert(ast, cel2sql.WithDialect(opensearch.New()), cel2sql.WithJSONVariables("page"))
		if strings.Contains(expr, "select") {
			require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on opensearch", expr)
		}
	}

	// A key that is not a plain name is still refused everywhere.
	ast, iss := env.Compile(`page["a'b"] == "x"`)
	require.NoError(t, iss.Err())
	for name, d := range sqlDialects() {
		_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d), cel2sql.WithJSONVariables("page"))
		require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, name)
	}
}

// TestColumnNameLimits: a field name longer than its dialect's limit on a
// column name fails with ErrInvalidFieldName, and one at the limit converts
// (conformance SPEC.md, "Limits", Column names): PostgreSQL 63, MySQL 64,
// BigQuery 300, OpenSearch 50,000, none on SQLite, DuckDB and Spark.
func TestColumnNameLimits(t *testing.T) {
	limits := map[string]int{"postgres": 63, "mysql": 64, "bigquery": 300, "sqlite": 0, "duckdb": 0, "spark": 0}
	dialects := sqlDialects()
	for _, n := range []int{63, 64, 65, 300, 301, 5000} {
		col := "c" + strings.Repeat("x", n-1)
		env, err := cel.NewEnv(cel.Variable(col, cel.IntType))
		require.NoError(t, err)
		ast, iss := env.Compile(col + " == 2")
		require.NoError(t, iss.Err())
		for name, limit := range limits {
			_, err := cel2sql.Convert(ast, cel2sql.WithDialect(dialects[name]))
			if limit > 0 && n > limit {
				require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%d characters on %s", n, name)
			} else {
				require.NoError(t, err, "%d characters on %s", n, name)
			}
		}
	}

	osd := opensearch.New()
	require.NoError(t, osd.ValidateFieldName("c"+strings.Repeat("x", 49999)))
	require.Error(t, osd.ValidateFieldName("c"+strings.Repeat("x", 50000)))
	require.NoError(t, bigquery.New().ValidateFieldName(strings.Repeat("x", 300)))
	require.Error(t, bigquery.New().ValidateFieldName(strings.Repeat("x", 301)))
}

// TestColumnAliasMeetsColumnNameLimit: the limit applies to the SQL name of a
// column, after column aliases.
func TestColumnAliasMeetsColumnNameLimit(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("short", cel.IntType))
	require.NoError(t, err)
	ast, iss := env.Compile("short == 2")
	require.NoError(t, iss.Err())
	alias := map[string]string{"short": strings.Repeat("y", 301)}
	_, err = cel2sql.Convert(ast, cel2sql.WithDialect(bigquery.New()), cel2sql.WithColumnAliases(alias))
	require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName)
	sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(spark.New()), cel2sql.WithColumnAliases(alias))
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("y", 301)+" = 2", sql)
}

// TestColumnLimitIsOnTheAliasedName: a CEL name past the dialect's limit on a
// column name converts when its column alias is within it, and a short CEL
// name whose alias is past the limit fails (conformance SPEC.md, "Limits",
// Column names: the SQL name, after column aliases).
func TestColumnLimitIsOnTheAliasedName(t *testing.T) {
	for name, tc := range map[string]struct {
		d     dialect.Dialect
		limit int
	}{
		"bigquery":   {bigquery.New(), 300},
		"opensearch": {opensearch.New(), 50000},
	} {
		long := "v" + strings.Repeat("x", tc.limit)
		env, err := cel.NewEnv(cel.Variable(long, cel.IntType), cel.Variable("short", cel.IntType))
		require.NoError(t, err)

		ast, iss := env.Compile(long + " == 2")
		require.NoError(t, iss.Err())
		_, err = cel2sql.Convert(ast, cel2sql.WithDialect(tc.d))
		require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s unaliased", name)
		sql, err := cel2sql.Convert(ast, cel2sql.WithDialect(tc.d), cel2sql.WithColumnAliases(map[string]string{long: "col"}))
		require.NoError(t, err, name)
		assert.Equal(t, "col = 2", sql, name)

		ast, iss = env.Compile("short == 2")
		require.NoError(t, iss.Err())
		_, err = cel2sql.Convert(ast, cel2sql.WithDialect(tc.d), cel2sql.WithColumnAliases(map[string]string{"short": long}))
		require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s alias past the limit", name)
	}
}

// TestOpenSearchLoopVariableHasNoLengthLimit: OpenSearch's 50,000-character
// limit is on a field of a mapping; a loop variable keeps only the format and
// reserved-word checks.
func TestOpenSearchLoopVariableHasNoLengthLimit(t *testing.T) {
	env, err := cel.NewEnv()
	require.NoError(t, err)
	v := "x" + strings.Repeat("y", 50000)
	ast, iss := env.Compile("[1].exists(" + v + ", true)")
	require.NoError(t, iss.Err())
	_, err = cel2sql.Convert(ast, cel2sql.WithDialect(opensearch.New()))
	require.NoError(t, err)

	ast, iss = env.Compile("[1].exists(score, true)")
	require.NoError(t, iss.Err())
	_, err = cel2sql.Convert(ast, cel2sql.WithDialect(opensearch.New()))
	require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName)
}
