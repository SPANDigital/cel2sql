//go:build !cgo

package conformance_test

import (
	"context"
	"testing"
)

// Without cgo there is no DuckDB driver, so DuckDB rows checks are reported
// as not run. The text and parameter checks for DuckDB still run.
func openDuckDB(_ context.Context, _ *testing.T) *engine {
	return &engine{unavailable: "the DuckDB driver needs cgo, and this build has CGO_ENABLED=0"}
}
