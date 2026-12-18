//go:build cgo

package cel2sql_test

import (
	"database/sql"
	"testing"

	// The DuckDB driver links DuckDB itself and needs cgo. It is imported by
	// test files only.
	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
)

// TestDoubleLiteralOnDuckDB runs the double literal conditions on the DuckDB
// the driver bundles, where an integer literal is a 32-bit integer and
// 1000000 * 1000000 would overflow.
func TestDoubleLiteralOnDuckDB(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	db, err := sql.Open("duckdb", "")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	for _, tc := range doubleLiteralCases {
		t.Run(tc.cel, func(t *testing.T) {
			where := convertDoubleLiteral(t, tc.cel, duckdb.New())
			var n int
			require.NoError(t, db.QueryRow("SELECT COUNT(*) WHERE "+where).Scan(&n))
			require.Equal(t, 1, n, "DuckDB: %s", where)
		})
	}
}
