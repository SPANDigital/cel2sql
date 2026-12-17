package testutil_test

import (
	"testing"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/testutil"
)

func TestDuckDBSharedCases(t *testing.T) {
	testutil.RunAllConvertTests(t, dialect.DuckDB, testutil.DuckDBEnvFactory())
}

func TestDuckDBParameterizedSharedCases(t *testing.T) {
	testutil.RunAllParameterizedTests(t, dialect.DuckDB, testutil.DuckDBEnvFactory())
}
