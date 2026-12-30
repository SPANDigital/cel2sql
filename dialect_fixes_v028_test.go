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

// Checks for conformance suite v0.28.0.

// A CEL loop variable is written as an alias or a lambda parameter, never as
// a table column, so its name meets the dialect's limit on an alias:
// PostgreSQL 63 bytes, MySQL 256 characters, BigQuery 300, none on SQLite,
// DuckDB and Spark. A field or column name keeps MySQL's 64 (SPEC.md,
// "Identifier length").
func TestV028LoopVariableLength(t *testing.T) {
	env := fixesEnv(t)
	convert := func(expr string, d dialect.Dialect) (string, error) {
		t.Helper()
		ast, issues := env.Compile(expr)
		require.NoError(t, issues.Err(), expr)
		opts := append([]cel2sql.ConvertOption{cel2sql.WithDialect(d), cel2sql.WithMaxOutputLength(1 << 16)}, fixesOpts...)
		if _, err := cel2sql.ConvertParameterized(ast, opts...); err != nil {
			return "", err
		}
		return cel2sql.Convert(ast, opts...)
	}
	for _, tc := range []struct {
		d     dialect.Dialect
		limit int // 0: none
	}{
		{postgres.New(), 63}, {mysql.New(), 256}, {bigquery.New(), 300},
		{sqlite.New(), 0}, {duckdb.New(), 0}, {spark.New(), 0},
	} {
		lengths := []int{100, 400}
		if tc.limit > 0 {
			lengths = []int{tc.limit, tc.limit + 1}
		}
		for _, n := range lengths {
			v := strings.Repeat("x", n)
			got, err := convert(`tags.exists(`+v+`, `+v+` == "b")`, tc.d)
			if tc.limit > 0 && n > tc.limit {
				require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s %d", tc.d.Name(), n)
				continue
			}
			require.NoError(t, err, "%s %d", tc.d.Name(), n)
			require.Contains(t, got, v, tc.d.Name())
		}
	}

	// MySQL: the 100-character loop variable converts, past the 64 of a
	// column name; a field name past 64 still fails.
	long := strings.Repeat("y", 100)
	_, err := convert(`tags.exists(`+long+`, `+long+` == "b")`, mysql.New())
	require.NoError(t, err)
	fieldEnv, err := cel.NewEnv(cel.Variable(strings.Repeat("f", 65), cel.StringType))
	require.NoError(t, err)
	ast, issues := fieldEnv.Compile(strings.Repeat("f", 65) + ` == "a"`)
	require.NoError(t, issues.Err())
	_, err = cel2sql.Convert(ast, cel2sql.WithDialect(mysql.New()))
	require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName)

	// The index analysis checks loop variables the same way.
	ast, issues = env.Compile(`tags.exists(` + long + `, ` + long + ` == "b")`)
	require.NoError(t, issues.Err())
	_, _, err = cel2sql.AnalyzeQuery(ast, cel2sql.WithDialect(mysql.New()))
	require.NoError(t, err)
	_, _, err = cel2sql.AnalyzeQuery(ast, cel2sql.WithDialect(postgres.New()))
	require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName)

	var _ dialect.LoopVariableNameValidator = mysql.New()
	var _ dialect.LoopVariableNameValidator = bigquery.New()
	require.Error(t, mysql.New().ValidateLoopVariableName("select"))
	require.Error(t, mysql.New().ValidateLoopVariableName("a-b"))
	require.Error(t, mysql.New().ValidateLoopVariableName(strings.Repeat("z", 257)))
	require.NoError(t, mysql.New().ValidateLoopVariableName(strings.Repeat("z", 256)))
}
