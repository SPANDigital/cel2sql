//go:build cgo

package cel2sql_test

import (
	"context"
	"testing"

	// The DuckDB driver links DuckDB itself and needs cgo. It is imported by
	// test files only.
	_ "github.com/duckdb/duckdb-go/v2"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
)

// TestBoolCastLengthAndTimeZoneOnDuckDB runs the boolean conversions, the
// lengths and every timestamp accessor, with and without a time zone, on the
// DuckDB the driver bundles.
func TestBoolCastLengthAndTimeZoneOnDuckDB(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	ctx := context.Background()
	conn := singleConn(ctx, t, "duckdb", "")
	_, err := conn.ExecContext(ctx, "SET TimeZone = 'UTC'")
	require.NoError(t, err)
	loadCastLengthZoneRows(ctx, t, conn,
		`CREATE TABLE people (id BIGINT PRIMARY KEY, name VARCHAR, adult BOOLEAN, age BIGINT, data BLOB, created_at TIMESTAMPTZ)`,
		`'\xC3\xAB'::BLOB`)
	runCastLengthChecks(ctx, t, conn, duckdb.New())
	runBytesLengthChecks(ctx, t, conn, duckdb.New())
	runAccessorValues(ctx, t, conn, duckdb.New(), true)
}
