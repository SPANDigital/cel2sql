package testutil_test

import (
	"testing"

	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/testutil"
)

func TestOpenSearchSharedCases(t *testing.T) {
	testutil.RunAllConvertTests(t, dialect.OpenSearch, testutil.OpenSearchEnvFactory())
}
