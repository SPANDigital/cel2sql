package testutil_test

import (
	"testing"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/testutil"
)

func TestPostgreSQLSharedCases(t *testing.T) {
	testutil.RunAllConvertTests(t, dialect.PostgreSQL, testutil.PostgreSQLEnvFactory())
}

func TestPostgreSQLParameterizedSharedCases(t *testing.T) {
	testutil.RunAllParameterizedTests(t, dialect.PostgreSQL, testutil.PostgreSQLEnvFactory())
}
