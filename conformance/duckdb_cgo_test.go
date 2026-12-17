//go:build cgo

package conformance_test

import (
	"context"
	"testing"

	// The official DuckDB driver. It links DuckDB itself, so it needs cgo; it
	// is imported by this test file only and is not a dependency of the
	// library.
	_ "github.com/duckdb/duckdb-go/v2"
)

func openDuckDB(ctx context.Context, t *testing.T) *engine {
	t.Helper()
	return connect(ctx, t, "duckdb", "duckdb", "")
}
