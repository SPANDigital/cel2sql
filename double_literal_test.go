package cel2sql_test

import (
	"database/sql"
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"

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

// doubleLiteralCases are conditions on double literals only, each true in
// CEL, with the SQL every dialect writes for them. A double literal has a
// decimal point or an exponent, so that no engine reads it as an integer: a
// whole number keeps ".0", and a magnitude below 1e-4 or from 1e15 up is
// written with an exponent (1e-5, 1e15), as the conformance suite's SPEC.md,
// "Double literals", fixes it. TestFormatDoubleLiteral pins each edge.
var doubleLiteralCases = []struct {
	cel string
	sql string
}{
	{`7.0 / 2.0 == 3.5`, `7.0 / 2.0 = 3.5`},
	{`-3.0 / 2.0 == -1.5`, `-3.0 / 2.0 = -1.5`},
	{`0.0 - 1.0 < -0.0`, `0.0 - 1.0 < -0.0`},
	{`1000000.0 * 1000000.0 == 1000000000000.0`, `1000000.0 * 1000000.0 = 1000000000000.0`},
	{`3000000.0 / 2000000.0 == 1.5`, `3000000.0 / 2000000.0 = 1.5`},
	{`0.00001 * 100000.0 == 1.0`, `1e-5 * 100000.0 = 1.0`},
	{`50000.50 / 2.0 == 25000.25`, `50000.5 / 2.0 = 25000.25`},
}

func doubleLiteralDialects() map[string]dialect.Dialect {
	return map[string]dialect.Dialect{
		"postgresql": postgres.New(),
		"mysql":      mysql.New(),
		"sqlite":     sqlite.New(),
		"duckdb":     duckdb.New(),
		"bigquery":   bigquery.New(),
		"spark":      spark.New(),
		"opensearch": opensearch.New(),
	}
}

func convertDoubleLiteral(t *testing.T, expr string, d dialect.Dialect) string {
	t.Helper()
	env, err := cel.NewEnv()
	require.NoError(t, err)
	ast, iss := env.Compile(expr)
	require.NoError(t, iss.Err())
	got, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
	require.NoError(t, err)
	return got
}

func TestDoubleLiteralKeepsPointOrExponent(t *testing.T) {
	for name, d := range doubleLiteralDialects() {
		for _, tc := range doubleLiteralCases {
			t.Run(name+"/"+tc.cel, func(t *testing.T) {
				require.Equal(t, tc.sql, convertDoubleLiteral(t, tc.cel, d))
			})
		}
	}
}

// TestDoubleLiteralParameterIsFloat checks that a whole-number double is bound
// as a float64, which SQLite divides as a fraction, and not as an integer.
func TestDoubleLiteralParameterIsFloat(t *testing.T) {
	env, err := cel.NewEnv()
	require.NoError(t, err)
	ast, iss := env.Compile(`7.0 / 2.0 == 3.5`)
	require.NoError(t, iss.Err())
	res, err := cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(sqlite.New()))
	require.NoError(t, err)
	require.Equal(t, []any{7.0, 2.0, 3.5}, res.Parameters)
	for _, p := range res.Parameters {
		require.IsType(t, float64(0), p)
	}
}

// TestDoubleLiteralOnSQLite runs the conditions on SQLite, where an integer
// literal would make / integer division.
func TestDoubleLiteralOnSQLite(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, tc := range doubleLiteralCases {
		t.Run(tc.cel, func(t *testing.T) {
			where := convertDoubleLiteral(t, tc.cel, sqlite.New())
			var n int
			require.NoError(t, db.QueryRow("SELECT COUNT(*) WHERE "+where).Scan(&n))
			require.Equal(t, 1, n, "SQLite: %s", where)
		})
	}
}
