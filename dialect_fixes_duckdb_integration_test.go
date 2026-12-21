//go:build cgo

package cel2sql_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
)

// TestDialectFixesOnDuckDB runs the checks of dialect_fixes_integration_test.go
// on the DuckDB the Go driver bundles (2.0.x).
//
// Several of the defects they cover appeared only before DuckDB 2.0: the ~
// operator matched the whole string, UNNEST(list) AS x bound a struct, and
// -> and ->> bound more loosely than an operator to their left. The driver
// cannot load 1.x, so this test cannot show those; the SQL it runs was also
// checked by hand on DuckDB 1.4.5 and 1.5.6 (the versions SPEC.md of the
// conformance suite lists) with the duckdb Python package or CLI.
func TestDialectFixesOnDuckDB(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	conn := singleConn(ctx, t, "duckdb", "")
	_, err := conn.ExecContext(ctx, "SET TimeZone = 'UTC'")
	require.NoError(t, err)
	loadFixesRows(ctx, t, conn, fixesSchema{
		people:  `CREATE TABLE people (id BIGINT PRIMARY KEY, name VARCHAR, tags VARCHAR[], doc JSON, lists JSON, pattern VARCHAR, created_at TIMESTAMPTZ)`,
		product: `CREATE TABLE product (id BIGINT PRIMARY KEY, name VARCHAR, metadata JSON, tags JSON, items JSON)`,
		list: func(jsonArray string) string {
			return "CAST('" + jsonArray + "' AS JSON)::VARCHAR[]"
		},
	})
	runFixesChecks(ctx, t, conn, duckdb.New())
	runProductChecks(ctx, t, conn, duckdb.New())
}
