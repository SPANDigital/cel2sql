package testcases

import "github.com/spandigital/cel2sql/v4/dialect"

// ComprehensionTests returns test cases for CEL comprehension operations.
func ComprehensionTests() []ConvertTestCase {
	return []ConvertTestCase{
		{
			Name:     "all",
			CELExpr:  `string_list.all(x, x != "bad")`,
			Category: CategoryComprehension,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "NOT EXISTS (SELECT 1 FROM UNNEST(string_list) AS x WHERE NOT (x != 'bad'))",
				dialect.MySQL:      "(SELECT COUNT(*) FROM JSON_TABLE(string_list, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE NOT (x.value != 'bad')) = 0",
				dialect.SQLite:     "NOT EXISTS (SELECT 1 FROM json_each(string_list) AS x WHERE NOT (x.value != 'bad'))",
				dialect.DuckDB:     "NOT EXISTS (SELECT 1 FROM UNNEST(string_list) AS _t(x) WHERE NOT (x != 'bad'))",
				dialect.BigQuery:   "NOT EXISTS (SELECT 1 FROM UNNEST(string_list) AS x WHERE NOT (x != 'bad'))",
				dialect.Spark:      "NOT EXISTS (SELECT 1 FROM EXPLODE(string_list) AS x WHERE NOT (x != 'bad'))",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "exists",
			CELExpr:  `string_list.exists(x, x == "good")`,
			Category: CategoryComprehension,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "EXISTS (SELECT 1 FROM UNNEST(string_list) AS x WHERE x = 'good')",
				dialect.MySQL:      "(SELECT COUNT(*) FROM JSON_TABLE(string_list, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE x.value = 'good') > 0",
				dialect.SQLite:     "EXISTS (SELECT 1 FROM json_each(string_list) AS x WHERE x.value = 'good')",
				dialect.DuckDB:     "EXISTS (SELECT 1 FROM UNNEST(string_list) AS _t(x) WHERE x = 'good')",
				dialect.BigQuery:   "EXISTS (SELECT 1 FROM UNNEST(string_list) AS x WHERE x = 'good')",
				dialect.Spark:      "EXISTS (SELECT 1 FROM EXPLODE(string_list) AS x WHERE x = 'good')",
				dialect.OpenSearch: "EXISTS (SELECT * FROM string_list AS x WHERE x = 'good')",
			},
		},
		{
			Name:     "exists_one",
			CELExpr:  `string_list.exists_one(x, x == "unique")`,
			Category: CategoryComprehension,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "(SELECT COUNT(*) FROM UNNEST(string_list) AS x WHERE x = 'unique') = 1",
				dialect.MySQL:      "(SELECT COUNT(*) FROM JSON_TABLE(string_list, '$[*]' COLUMNS(value TEXT PATH '$')) AS x WHERE x.value = 'unique') = 1",
				dialect.SQLite:     "(SELECT COUNT(*) FROM json_each(string_list) AS x WHERE x.value = 'unique') = 1",
				dialect.DuckDB:     "(SELECT COUNT(*) FROM UNNEST(string_list) AS _t(x) WHERE x = 'unique') = 1",
				dialect.BigQuery:   "(SELECT COUNT(*) FROM UNNEST(string_list) AS x WHERE x = 'unique') = 1",
				dialect.Spark:      "(SELECT COUNT(*) FROM EXPLODE(string_list) AS x WHERE x = 'unique') = 1",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "filter",
			CELExpr:  `string_list.filter(x, x != "bad")`,
			Category: CategoryComprehension,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "ARRAY(SELECT x FROM UNNEST(string_list) AS x WHERE x != 'bad')",
				dialect.SQLite:     "(SELECT json_group_array(x.value) FROM json_each(string_list) AS x WHERE x.value != 'bad')",
				dialect.DuckDB:     "ARRAY(SELECT x FROM UNNEST(string_list) AS _t(x) WHERE x != 'bad')",
				dialect.BigQuery:   "ARRAY(SELECT x FROM UNNEST(string_list) AS x WHERE x != 'bad')",
				dialect.Spark:      "(SELECT collect_list(x) FROM EXPLODE(string_list) AS x WHERE x != 'bad')",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
		{
			Name:     "map_transform",
			CELExpr:  `string_list.map(x, x + "_suffix")`,
			Category: CategoryComprehension,
			WantSQL: map[dialect.Name]string{
				dialect.PostgreSQL: "ARRAY(SELECT x || '_suffix' FROM UNNEST(string_list) AS x)",
				dialect.SQLite:     "(SELECT json_group_array(x.value || '_suffix') FROM json_each(string_list) AS x)",
				dialect.DuckDB:     "ARRAY(SELECT x || '_suffix' FROM UNNEST(string_list) AS _t(x))",
				dialect.BigQuery:   "ARRAY(SELECT x || '_suffix' FROM UNNEST(string_list) AS x)",
				dialect.Spark:      "(SELECT collect_list(concat(x, '_suffix')) FROM EXPLODE(string_list) AS x)",
			},
			WantErr: map[dialect.Name]bool{
				dialect.OpenSearch: true,
			},
		},
	}
}
