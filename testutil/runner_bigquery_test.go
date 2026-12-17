package testutil_test

import (
	"testing"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/testutil"
)

func TestBigQuerySharedCases(t *testing.T) {
	testutil.RunAllConvertTests(t, dialect.BigQuery, testutil.BigQueryEnvFactory())
}

func TestBigQueryParameterizedSharedCases(t *testing.T) {
	testutil.RunAllParameterizedTests(t, dialect.BigQuery, testutil.BigQueryEnvFactory())
}
