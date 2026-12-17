package testcases

import "github.com/spandigital/cel2sql/v4/dialect"

// ArrayTests returns test cases for array operations.
func ArrayTests() []ConvertTestCase {
	return []ConvertTestCase{
		{
			Name:     "list_index_literal",
			CELExpr:  `[1, 2, 3][0] == 1`,
			Category: CategoryArray,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "(ARRAY[1, 2, 3])[1] = 1",
				dialect.DuckDB:     "[1, 2, 3][1] = 1",
				dialect.BigQuery:   "[1, 2, 3][OFFSET(0)] = 1",
				dialect.Spark:      "array(1, 2, 3)[0] = 1",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "list_var_index",
			CELExpr:  `string_list[0] == "a"`,
			Category: CategoryArray,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "string_list[1] = 'a'",
				dialect.DuckDB:     "string_list[1] = 'a'",
				dialect.BigQuery:   "string_list[OFFSET(0)] = 'a'",
				dialect.Spark:      "string_list[0] = 'a'",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "size_list",
			CELExpr:  `size(string_list)`,
			Category: CategoryArray,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "COALESCE(ARRAY_LENGTH(string_list, 1), 0)",
				dialect.DuckDB:     "COALESCE(array_length(string_list), 0)",
				dialect.BigQuery:   "ARRAY_LENGTH(string_list)",
				dialect.Spark:      "COALESCE(size(string_list), 0)",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "size_list_comparison",
			CELExpr:  `size(string_list) > 0`,
			Category: CategoryArray,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "COALESCE(ARRAY_LENGTH(string_list, 1), 0) > 0",
				dialect.DuckDB:     "COALESCE(array_length(string_list), 0) > 0",
				dialect.BigQuery:   "ARRAY_LENGTH(string_list) > 0",
				dialect.Spark:      "COALESCE(size(string_list), 0) > 0",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "array_index_overflow",
			CELExpr:  `string_list[9223372036854775807]`,
			Category: CategoryArray,
			WantErr: map[dialect.Name]bool{
				dialect.PostgreSQL: true,
				dialect.DuckDB:     true,
				dialect.BigQuery:   true,
				dialect.Spark:      true,
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "array_index_negative",
			CELExpr:  `string_list[-1]`,
			Category: CategoryArray,
			WantErr: map[dialect.Name]bool{
				dialect.PostgreSQL: true,
				dialect.DuckDB:     true,
				dialect.BigQuery:   true,
				dialect.Spark:      true,
				dialect.OpenSearch: true,
			},
		},
	}
}
