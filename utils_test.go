package cel2sql

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestValidateJSONKey: a key of a JSON value written inside a quoted path must
// be a plain name, and meets no reserved word and no column-name limit
// (conformance SPEC.md, "Reserved words", JSON keys).
func TestValidateJSONKey(t *testing.T) {
	tests := []struct {
		name        string
		fieldName   string
		wantErr     bool
		errContains string
	}{
		// Valid field names
		{
			name:      "simple lowercase",
			fieldName: "username",
			wantErr:   false,
		},
		{
			name:      "simple uppercase",
			fieldName: "USERNAME",
			wantErr:   false,
		},
		{
			name:      "mixed case",
			fieldName: "UserName",
			wantErr:   false,
		},
		{
			name:      "with underscore",
			fieldName: "user_name",
			wantErr:   false,
		},
		{
			name:      "starts with underscore",
			fieldName: "_private",
			wantErr:   false,
		},
		{
			name:      "with numbers",
			fieldName: "field123",
			wantErr:   false,
		},
		{
			name:      "underscore and numbers",
			fieldName: "field_123_test",
			wantErr:   false,
		},
		{
			name:      "max length (63 chars)",
			fieldName: strings.Repeat("a", 63),
			wantErr:   false,
		},

		// Invalid field names - SQL injection attempts
		{
			name:        "SQL injection with semicolon",
			fieldName:   "name; DROP TABLE users",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "SQL injection with comment",
			fieldName:   "field-- comment",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "SQL injection with quotes",
			fieldName:   "field' OR '1'='1",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "SQL injection with double dash",
			fieldName:   "field--",
			wantErr:     true,
			errContains: "invalid field name",
		},

		// Invalid field names - format violations
		{
			name:        "starts with number",
			fieldName:   "123field",
			wantErr:     true,
			errContains: "must start with a letter or underscore",
		},
		{
			name:        "contains space",
			fieldName:   "user name",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "contains hyphen",
			fieldName:   "user-name",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "contains dot",
			fieldName:   "user.name",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "contains special characters",
			fieldName:   "user@name",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "contains newline",
			fieldName:   "user\nname",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "contains tab",
			fieldName:   "user\tname",
			wantErr:     true,
			errContains: "invalid field name",
		},
		{
			name:        "empty string",
			fieldName:   "",
			wantErr:     true,
			errContains: "cannot be empty",
		},

		// Long keys: no limit on the length of a column applies
		{
			name:      "exceeds max length (64 chars)",
			fieldName: strings.Repeat("a", 64),
			wantErr:   false,
		},
		{
			name:      "way too long (200 chars)",
			fieldName: strings.Repeat("a", 200),
			wantErr:   false,
		},

		// Reserved words: no list applies to a key
		{
			name:      "reserved keyword: select",
			fieldName: "select",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: SELECT (uppercase)",
			fieldName: "SELECT",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: from",
			fieldName: "from",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: where",
			fieldName: "where",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: and",
			fieldName: "and",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: or",
			fieldName: "or",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: not",
			fieldName: "not",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: null",
			fieldName: "null",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: true",
			fieldName: "true",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: false",
			fieldName: "false",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: union",
			fieldName: "union",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: drop",
			fieldName: "drop",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: insert",
			fieldName: "insert",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: update",
			fieldName: "update",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: delete",
			fieldName: "delete",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: table",
			fieldName: "table",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: create",
			fieldName: "create",
			wantErr:   false,
		},
		{
			name:      "reserved keyword: alter",
			fieldName: "alter",
			wantErr:   false,
		},

		// Edge cases
		{
			name:      "single character",
			fieldName: "a",
			wantErr:   false,
		},
		{
			name:      "single underscore",
			fieldName: "_",
			wantErr:   false,
		},
		{
			name:      "all underscores",
			fieldName: "___",
			wantErr:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateJSONKey(tt.fieldName)

			if tt.wantErr {
				require.Error(t, err, "validateJSONKey() should return error for: %s", tt.fieldName)
				if tt.errContains != "" {
					require.Contains(t, err.Error(), tt.errContains, "error message should contain expected text")
				}
			} else {
				require.NoError(t, err, "validateJSONKey() should not return error for: %s", tt.fieldName)
			}
		})
	}
}

func TestValidateJSONKey_ReservedWordsAccepted(t *testing.T) {
	// The words of the generic list the root package used to check keys
	// against are accepted as keys, in any case.
	sampleKeywords := []string{
		"all", "and", "any", "array", "as", "case", "cast", "check",
		"create", "cross", "current_date", "default", "delete", "distinct",
		"drop", "else", "end", "except", "false", "for", "from", "group",
		"having", "in", "inner", "insert", "intersect", "into", "is", "join",
		"left", "like", "limit", "natural", "not", "null", "offset", "on",
		"or", "order", "outer", "primary", "references", "right", "select",
		"table", "then", "to", "true", "union", "unique", "update", "user",
		"using", "when", "where", "with", "qualify", "lateral",
	}

	for _, keyword := range sampleKeywords {
		t.Run("keyword_"+keyword, func(t *testing.T) {
			require.NoError(t, validateJSONKey(keyword))
			require.NoError(t, validateJSONKey(strings.ToUpper(keyword)))
			require.NoError(t, validateJSONKey(strings.ToUpper(keyword[:1])+keyword[1:]))
		})
	}
}

// Note: JSON field-name escaping is now implemented per-dialect (see
// dialect/<name>/dialect.go escapeJSONFieldName + their tests). The former
// top-level escapeJSONFieldName in utils.go was unused and has been removed.
