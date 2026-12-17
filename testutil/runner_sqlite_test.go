package testutil_test

import (
	"testing"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/testutil"
)

func TestSQLiteSharedCases(t *testing.T) {
	testutil.RunAllConvertTests(t, dialect.SQLite, testutil.SQLiteEnvFactory())
}

func TestSQLiteParameterizedSharedCases(t *testing.T) {
	testutil.RunAllParameterizedTests(t, dialect.SQLite, testutil.SQLiteEnvFactory())
}
