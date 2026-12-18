package testcases

import "github.com/spandigital/cel2sql/v4/dialect"

// BasicTests returns the shared cases that the conformance suite does not
// cover. The suite (conformance/, run by conformance/conformance_test.go) owns
// every other case this catalogue used to hold. field_select is kept because
// its environment differs from the suite's: page is a plain map here, where
// the suite names every map variable to WithJSONVariables.
func BasicTests() []ConvertTestCase {
	return []ConvertTestCase{
		{
			Name:     "field_select",
			CELExpr:  `page.title == "test"`,
			Category: CategoryFieldAccess,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "page.title = 'test'",
				dialect.MySQL:      "page.title = 'test'",
				dialect.SQLite:     "page.title = 'test'",
				dialect.DuckDB:     "page.title = 'test'",
				dialect.BigQuery:   "page.title = 'test'",
				dialect.Spark:      "page.title = 'test'",
				dialect.OpenSearch: "page.title = 'test'",
			},
		},
	}
}
