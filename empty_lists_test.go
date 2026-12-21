package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/bigquery"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// The conformance suite covers x in [], its negation and exists() over an
// empty list (SPEC.md, "Empty lists"), and a boolean literal as an operand of
// AND on OpenSearch ("Constant conditions"). These cover the rest of the same
// rules: all() and exists_one() over an empty list, an empty-list membership
// that is an operand of a comparison, and true as a condition on OpenSearch.
func TestEmptyListsAndConstantConditions(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("name", cel.StringType),
		cel.Variable("age", cel.IntType),
		cel.Variable("adult", cel.BoolType),
	)
	require.NoError(t, err)

	sqlDialects := map[string]dialect.Dialect{
		"postgresql": postgres.New(),
		"mysql":      mysql.New(),
		"sqlite":     sqlite.New(),
		"duckdb":     duckdb.New(),
		"bigquery":   bigquery.New(),
		"spark":      spark.New(),
	}
	tests := []struct {
		cel        string
		sql        string // every dialect but OpenSearch
		opensearch string
	}{
		{`[].all(x, x == name)`, "TRUE", "1 = 1"},
		{`[].exists_one(x, x == name)`, "FALSE", "1 = 0"},
		{`!([].all(x, x == name))`, "NOT TRUE", "1 = 0"},
		{`[].exists(x, x == name) && age > 40`, "FALSE AND age > 40", "1 = 0 AND age > 40"},
		{`age > 40 || !(name in [])`, "age > 40 OR NOT FALSE", "age > 40 OR 1 = 1"},
		{`(name in []) == adult`, "FALSE = adult", "FALSE = adult"},
		{`true`, "TRUE", "1 = 1"},
		{`!false`, "NOT FALSE", "1 = 1"},
		{`age > 40 || true`, "age > 40 OR TRUE", "age > 40 OR 1 = 1"},
		{`!(age > 40 && false)`, "NOT (age > 40 AND FALSE)", "age <= 40 OR 1 = 1"},
		{`adult == true`, "adult IS TRUE", "adult = true"},
		{`(age > 40 ? true : false)`, "CASE age > 40 WHEN TRUE THEN TRUE WHEN FALSE THEN FALSE END", "CASE age > 40 WHEN TRUE THEN TRUE WHEN FALSE THEN FALSE END"},
	}
	for _, tc := range tests {
		t.Run(tc.cel, func(t *testing.T) {
			ast, iss := env.Compile(tc.cel)
			require.NoError(t, iss.Err())
			for name, d := range sqlDialects {
				got, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
				require.NoError(t, err, name)
				assert.Equal(t, tc.sql, got, name)
			}
			got, err := cel2sql.Convert(ast, cel2sql.WithDialect(opensearch.New()))
			require.NoError(t, err, "opensearch")
			assert.Equal(t, tc.opensearch, got, "opensearch")
		})
	}
}

// A JSON value is NULL where the document lacks the key, so on MySQL its
// membership in a list is v MEMBER OF(list), which is NULL there, and not
// JSON_OVERLAPS(JSON_ARRAY(v), list), which is false (SPEC.md, "A JSON value
// in a list"). The suite covers a one-step path; these cover a longer path, an
// index of a JSON variable, and a column, which keeps JSON_OVERLAPS.
func TestMySQLJSONValueMembership(t *testing.T) {
	env, err := cel.NewEnv(
		cel.Variable("doc", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("name", cel.StringType),
	)
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithDialect(mysql.New()), cel2sql.WithJSONVariables("doc")}

	tests := []struct {
		cel, sql string
	}{
		{`doc.specs.color in ["red", "blue"]`, `doc->>'$.specs.color' MEMBER OF(JSON_ARRAY('red', 'blue'))`},
		// Under NOT, a dyn value is tested for JSON null first (SPEC.md,
		// "Missing keys and JSON null").
		{`!(doc["brand"] in ["Acme"])`, `NOT (CASE WHEN JSON_TYPE(doc->'$.brand') = 'NULL' THEN FALSE ELSE doc->>'$.brand' MEMBER OF(JSON_ARRAY('Acme')) END)`},
		{`name in ["a", "b"]`, `JSON_OVERLAPS(JSON_ARRAY(name), JSON_ARRAY('a', 'b'))`},
	}
	for _, tc := range tests {
		t.Run(tc.cel, func(t *testing.T) {
			ast, iss := env.Compile(tc.cel)
			require.NoError(t, iss.Err())
			got, err := cel2sql.Convert(ast, opts...)
			require.NoError(t, err)
			assert.Equal(t, tc.sql, got)
		})
	}
}
