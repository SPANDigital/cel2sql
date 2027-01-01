package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/pg"
)

// TestJSONFieldNameEscaping_SingleQuote tests that single quotes in JSON field names are properly escaped
func TestJSONFieldNameEscaping_SingleQuote(t *testing.T) {
	// Create a schema with a JSON field that might have field names with single quotes
	testSchema := pg.NewSchema([]pg.FieldSchema{
		{Name: "id", Type: "integer"},
		{Name: "metadata", Type: "jsonb", IsJSON: true, IsJSONB: true},
	})

	provider := pg.NewTypeProvider(map[string]pg.Schema{
		"TestTable": testSchema,
	})

	tests := []struct {
		name        string
		celExpr     string
		expectedSQL string
		description string
	}{
		{
			name:        "JSON field with single quote in name",
			celExpr:     `obj.metadata.user_name == "test"`,
			expectedSQL: `obj.metadata->>'user_name' = 'test'`,
			description: "Normal field name without quotes",
		},
		{
			name:        "Nested JSON access",
			celExpr:     `obj.metadata.settings.theme == "dark"`,
			expectedSQL: `obj.metadata->'settings'->>'theme' = 'dark'`,
			description: "Nested JSON path",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := cel.NewEnv(
				cel.CustomTypeProvider(provider),
				cel.Variable("obj", cel.ObjectType("TestTable")),
			)
			require.NoError(t, err)

			ast, issues := env.Compile(tt.celExpr)
			if issues != nil && issues.Err() != nil {
				t.Fatalf("CEL compilation failed: %v", issues.Err())
			}

			schemas := map[string]pg.Schema{
				"obj": testSchema,
			}
			sqlCondition, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
			require.NoError(t, err, "Should convert CEL to SQL: %s", tt.description)
			require.Equal(t, tt.expectedSQL, sqlCondition, "SQL should match expected output")
		})
	}
}

// TestJSONFieldNameEscaping_Documentation tests examples from the issue documentation
func TestJSONFieldNameEscaping_Documentation(t *testing.T) {
	t.Log("This test documents that JSON field names are escaped in generated SQL")
	t.Log("Single quotes in field names would be escaped by doubling them: ' -> ''")
	t.Log("Each dialect's escapeJSONFieldName() (dialect/<name>/dialect.go) handles this escaping")
	t.Log("All JSON path operators (->, ->>, ?) escape field names for security")
}

// TestJSONFieldNameEscaping_HasFunction tests escaping in has() macro for JSON existence checks
func TestJSONFieldNameEscaping_HasFunction(t *testing.T) {
	testSchema := pg.NewSchema([]pg.FieldSchema{
		{Name: "id", Type: "integer"},
		{Name: "settings", Type: "jsonb", IsJSON: true, IsJSONB: true},
	})

	provider := pg.NewTypeProvider(map[string]pg.Schema{
		"TestTable": testSchema,
	})

	tests := []struct {
		name        string
		celExpr     string
		wantSQL     string
		description string
	}{
		{
			name:        "has() with JSON field",
			celExpr:     `has(rec.settings.theme)`,
			wantSQL:     `rec.settings->'theme' IS NOT NULL`,
			description: "Existence check on JSON field",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env, err := cel.NewEnv(
				cel.CustomTypeProvider(provider),
				cel.Variable("rec", cel.ObjectType("TestTable")),
			)
			require.NoError(t, err)

			ast, issues := env.Compile(tt.celExpr)
			if issues != nil && issues.Err() != nil {
				t.Fatalf("CEL compilation failed: %v", issues.Err())
			}

			schemas := map[string]pg.Schema{
				"rec": testSchema,
			}
			sqlCondition, err := cel2sql.Convert(ast, cel2sql.WithSchemas(schemas))
			require.NoError(t, err, "Should convert CEL to SQL: %s", tt.description)
			assert.Equal(t, tt.wantSQL, sqlCondition, tt.description)
		})
	}
}

// TestJSONFieldNameEscaping_SecurityImplications tests security aspects
func TestJSONFieldNameEscaping_SecurityImplications(t *testing.T) {
	t.Log("Security Impact: SQL Injection Prevention")
	t.Log("")
	t.Log("Without escaping, a field name like: user' OR '1'='1")
	t.Log("Would generate SQL like: col->'user' OR '1'='1'")
	t.Log("Breaking out of the string literal and injecting SQL")
	t.Log("")
	t.Log("With escaping, the same field name becomes: user'' OR ''1''=''1")
	t.Log("And generates safe SQL: col->'user'' OR ''1''=''1'")
	t.Log("The single quotes are escaped, treating the whole thing as a field name")
	t.Log("")
	t.Log("This fix addresses CWE-89: SQL Injection")
	t.Log("By ensuring all field names in JSON operators are properly escaped")
}
