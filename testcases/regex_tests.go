package testcases

import "github.com/spandigital/cel2sql/v4/dialect"

// RegexTests returns test cases for regex pattern matching.
func RegexTests() []ConvertTestCase {
	return []ConvertTestCase{
		{
			Name:     "simple_match",
			CELExpr:  `name.matches("a+")`,
			Category: CategoryRegex,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "name ~ 'a+'",
				dialect.MySQL:      "name REGEXP 'a+'",
				dialect.DuckDB:     "regexp_matches(name, 'a+')",
				dialect.BigQuery:   "REGEXP_CONTAINS(name, 'a+')",
				dialect.Spark:      "name RLIKE 'a+'",
				dialect.OpenSearch: "(name REGEXP 'a+') = 1",
			},
			SkipDialect: map[dialect.Name]string{
				dialect.SQLite: "SQLite does not support regex",
			},
		},
		{
			Name:     "function_style",
			CELExpr:  `matches(name, "^[0-9]+$")`,
			Category: CategoryRegex,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "name ~ '^[0-9]+$'",
				dialect.MySQL:      "name REGEXP '^[0-9]+$'",
				dialect.DuckDB:     "regexp_matches(name, '^[0-9]+$')",
				dialect.BigQuery:   "REGEXP_CONTAINS(name, '^[0-9]+$')",
				dialect.Spark:      "name RLIKE '^[0-9]+$'",
				dialect.OpenSearch: "(name REGEXP '^[0-9]+$') = 1",
			},
			SkipDialect: map[dialect.Name]string{
				dialect.SQLite: "SQLite does not support regex",
			},
		},
		{
			Name:     "word_boundary",
			CELExpr:  `name.matches("\\btest\\b")`,
			Category: CategoryRegex,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "name ~ '\\ytest\\y'",
				dialect.MySQL:      "name REGEXP '\\\\btest\\\\b'",
				dialect.DuckDB:     "regexp_matches(name, '\\btest\\b')",
				dialect.BigQuery:   "REGEXP_CONTAINS(name, '\\\\btest\\\\b')",
				dialect.Spark:      "name RLIKE '\\\\btest\\\\b'",
				dialect.OpenSearch: `(name REGEXP '\\btest\\b') = 1`,
			},
			SkipDialect: map[dialect.Name]string{
				dialect.SQLite: "SQLite does not support regex",
			},
		},
		{
			Name:     "digit_class",
			CELExpr:  `name.matches("\\d{3}-\\d{4}")`,
			Category: CategoryRegex,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "name ~ '[[:digit:]]{3}-[[:digit:]]{4}'",
				dialect.MySQL:      "name REGEXP '\\\\d{3}-\\\\d{4}'",
				dialect.DuckDB:     "regexp_matches(name, '\\d{3}-\\d{4}')",
				dialect.BigQuery:   "REGEXP_CONTAINS(name, '\\\\d{3}-\\\\d{4}')",
				dialect.Spark:      "name RLIKE '\\\\d{3}-\\\\d{4}'",
				dialect.OpenSearch: `(name REGEXP '\\d{3}-\\d{4}') = 1`,
			},
			SkipDialect: map[dialect.Name]string{
				dialect.SQLite: "SQLite does not support regex",
			},
		},
		{
			Name:     "word_class",
			CELExpr:  `name.matches("\\w+@\\w+\\.\\w+")`,
			Category: CategoryRegex,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "name ~ '[[:alnum:]_]+@[[:alnum:]_]+\\.[[:alnum:]_]+'",
				dialect.MySQL:      "name REGEXP '\\\\w+@\\\\w+\\\\.\\\\w+'",
				dialect.DuckDB:     "regexp_matches(name, '\\w+@\\w+\\.\\w+')",
				dialect.BigQuery:   "REGEXP_CONTAINS(name, '\\\\w+@\\\\w+\\\\.\\\\w+')",
				dialect.Spark:      "name RLIKE '\\\\w+@\\\\w+\\\\.\\\\w+'",
				dialect.OpenSearch: `(name REGEXP '\\w+@\\w+\\.\\w+') = 1`,
			},
			SkipDialect: map[dialect.Name]string{
				dialect.SQLite: "SQLite does not support regex",
			},
		},
		{
			Name:     "complex_pattern",
			CELExpr:  `name.matches(".*pattern.*")`,
			Category: CategoryRegex,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "name ~ '.*pattern.*'",
				dialect.MySQL:      "name REGEXP '.*pattern.*'",
				dialect.DuckDB:     "regexp_matches(name, '.*pattern.*')",
				dialect.BigQuery:   "REGEXP_CONTAINS(name, '.*pattern.*')",
				dialect.Spark:      "name RLIKE '.*pattern.*'",
				dialect.OpenSearch: "(name REGEXP '.*pattern.*') = 1",
			},
			SkipDialect: map[dialect.Name]string{
				dialect.SQLite: "SQLite does not support regex",
			},
		},
	}
}
