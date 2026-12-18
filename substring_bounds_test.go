package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// stringBoundsEnv declares name, a string, n, an int (a BIGINT column), and
// doc, a JSON document declared through WithJSONVariables.
func stringBoundsEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(ext.Strings(),
		cel.Variable("name", cel.StringType),
		cel.Variable("n", cel.IntType),
		cel.Variable("doc", cel.MapType(cel.StringType, cel.DynType)),
	)
	require.NoError(t, err)
	return env
}

func convertWith(t *testing.T, env *cel.Env, d dialect.Dialect, expr string) (string, *cel2sql.Result) {
	t.Helper()
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err())
	opts := []cel2sql.ConvertOption{cel2sql.WithDialect(d), cel2sql.WithJSONVariables("doc")}
	inline, err := cel2sql.Convert(ast, opts...)
	require.NoError(t, err)
	param, err := cel2sql.ConvertParameterized(ast, opts...)
	require.NoError(t, err)
	return inline, param
}

// PostgreSQL's SUBSTRING takes integer, and a CEL int is bigint, which does not
// convert implicitly ("function substring(text, bigint, bigint) does not
// exist"). Every position or length term that is not an integer literal is
// cast, in the inline and the parameterized form, where an int literal inside
// an expression is a bigint parameter. Other dialects are unchanged.
func TestSubstringBoundsAreIntegerOnPostgreSQL(t *testing.T) {
	env := stringBoundsEnv(t)
	cases := []struct {
		cel, inline, param, mysql string
	}{
		{
			cel:    `name.substring(n) == "x"`,
			inline: `SUBSTRING(name, CAST(n AS INTEGER) + 1) = 'x'`,
			param:  `SUBSTRING(name, CAST(n AS INTEGER) + 1) = $1`,
			mysql:  `SUBSTRING(name, n + 1) = 'x'`,
		},
		{
			cel:    `name.substring(n, 5) == "x"`,
			inline: `SUBSTRING(name, CAST(n AS INTEGER) + 1, 5 - CAST(n AS INTEGER)) = 'x'`,
			param:  `SUBSTRING(name, CAST(n AS INTEGER) + 1, 5 - CAST(n AS INTEGER)) = $1`,
			mysql:  `SUBSTRING(name, n + 1, 5 - (n)) = 'x'`,
		},
		{
			cel:    `name.substring(size(name) - 2) == "x"`,
			inline: `SUBSTRING(name, CAST(LENGTH(name) - 2 AS INTEGER) + 1) = 'x'`,
			param:  `SUBSTRING(name, CAST(LENGTH(name) - $1 AS INTEGER) + 1) = $2`,
			mysql:  `SUBSTRING(name, CHAR_LENGTH(name) - 2 + 1) = 'x'`,
		},
		{
			cel:    `name.charAt(n) == "x"`,
			inline: `SUBSTRING(name, CAST(n AS INTEGER) + 1, 1) = 'x'`,
			param:  `SUBSTRING(name, CAST(n AS INTEGER) + 1, 1) = $1`,
			mysql:  `SUBSTRING(name, n + 1, 1) = 'x'`,
		},
		{
			cel:    `name.indexOf("o", n) == 1`,
			inline: `CASE WHEN POSITION('o' IN SUBSTRING(name, CAST(n AS INTEGER) + 1)) > 0 THEN POSITION('o' IN SUBSTRING(name, CAST(n AS INTEGER) + 1)) + n - 1 ELSE -1 END = 1`,
			param:  `CASE WHEN POSITION($1 IN SUBSTRING(name, CAST(n AS INTEGER) + 1)) > 0 THEN POSITION($2 IN SUBSTRING(name, CAST(n AS INTEGER) + 1)) + n - 1 ELSE -1 END = $3`,
			mysql:  `CASE WHEN POSITION('o' IN SUBSTRING(name, n + 1)) > 0 THEN POSITION('o' IN SUBSTRING(name, n + 1)) + n - 1 ELSE -1 END = 1`,
		},
		{
			cel:    `name.lastIndexOf("o", n) == 1`,
			inline: `CASE WHEN LENGTH(name) > n AND POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, CAST(n AS INTEGER) + LENGTH('o')))) > 0 THEN LENGTH(SUBSTRING(name, 1, CAST(n AS INTEGER) + LENGTH('o'))) - POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, CAST(n AS INTEGER) + LENGTH('o')))) - LENGTH('o') + 1 ELSE -1 END = 1`,
			param:  `CASE WHEN LENGTH(name) > n AND POSITION(REVERSE($1) IN REVERSE(SUBSTRING(name, 1, CAST(n AS INTEGER) + LENGTH($2)))) > 0 THEN LENGTH(SUBSTRING(name, 1, CAST(n AS INTEGER) + LENGTH($3))) - POSITION(REVERSE($4) IN REVERSE(SUBSTRING(name, 1, CAST(n AS INTEGER) + LENGTH($5)))) - LENGTH($6) + 1 ELSE -1 END = $7`,
			mysql:  `CASE WHEN CHAR_LENGTH(name) > n AND POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, n + CHAR_LENGTH('o')))) > 0 THEN CHAR_LENGTH(SUBSTRING(name, 1, n + CHAR_LENGTH('o'))) - POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, n + CHAR_LENGTH('o')))) - CHAR_LENGTH('o') + 1 ELSE -1 END = 1`,
		},
		{
			// An offset of several terms is compared whole.
			cel:    `name.lastIndexOf("o", n + 1) == 1`,
			inline: `CASE WHEN LENGTH(name) > (n + 1) AND POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, CAST(n + 1 AS INTEGER) + LENGTH('o')))) > 0 THEN LENGTH(SUBSTRING(name, 1, CAST(n + 1 AS INTEGER) + LENGTH('o'))) - POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, CAST(n + 1 AS INTEGER) + LENGTH('o')))) - LENGTH('o') + 1 ELSE -1 END = 1`,
			param:  `CASE WHEN LENGTH(name) > (n + $1) AND POSITION(REVERSE($2) IN REVERSE(SUBSTRING(name, 1, CAST(n + $3 AS INTEGER) + LENGTH($4)))) > 0 THEN LENGTH(SUBSTRING(name, 1, CAST(n + $5 AS INTEGER) + LENGTH($6))) - POSITION(REVERSE($7) IN REVERSE(SUBSTRING(name, 1, CAST(n + $8 AS INTEGER) + LENGTH($9)))) - LENGTH($10) + 1 ELSE -1 END = $11`,
			mysql:  `CASE WHEN CHAR_LENGTH(name) > (n + 1) AND POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, n + 1 + CHAR_LENGTH('o')))) > 0 THEN CHAR_LENGTH(SUBSTRING(name, 1, n + 1 + CHAR_LENGTH('o'))) - POSITION(REVERSE('o') IN REVERSE(SUBSTRING(name, 1, n + 1 + CHAR_LENGTH('o')))) - CHAR_LENGTH('o') + 1 ELSE -1 END = 1`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.cel, func(t *testing.T) {
			inline, param := convertWith(t, env, postgres.New(), tc.cel)
			assert.Equal(t, tc.inline, inline)
			assert.Equal(t, tc.param, param.SQL)
			got, _ := convertWith(t, env, mysql.New(), tc.cel)
			assert.Equal(t, tc.mysql, got)
		})
	}
}

// A literal offset is written as a number in both forms, as a literal start of
// substring() is, so that the prefix's length stays an integer on PostgreSQL.
func TestLastIndexOfLiteralOffsetIsNotBound(t *testing.T) {
	_, param := convertWith(t, stringBoundsEnv(t), postgres.New(), `name.lastIndexOf("o", 3) == 3`)
	assert.Equal(t, `CASE WHEN LENGTH(name) > 3 AND POSITION(REVERSE($1) IN REVERSE(SUBSTRING(name, 1, 3 + LENGTH($2)))) > 0 `+
		`THEN LENGTH(SUBSTRING(name, 1, 3 + LENGTH($3))) - POSITION(REVERSE($4) IN REVERSE(SUBSTRING(name, 1, 3 + LENGTH($5)))) `+
		`- LENGTH($6) + 1 ELSE -1 END = $7`, param.SQL)
}

// A negative offset is an error in CEL, so a literal one fails conversion
// with ErrInvalidArguments on every dialect, in both APIs. Before, the offset
// was ignored. SQLite has no REVERSE either; the offset is checked first.
func TestLastIndexOfNegativeOffsetFails(t *testing.T) {
	env := stringBoundsEnv(t)
	ast, issues := env.Compile(`name.lastIndexOf("o", -1) == -1`)
	require.NoError(t, issues.Err())
	for _, d := range []dialect.Dialect{postgres.New(), mysql.New(), sqlite.New()} {
		_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
		require.ErrorIs(t, err, cel2sql.ErrInvalidArguments, string(d.Name()))
		_, err = cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
		require.ErrorIs(t, err, cel2sql.ErrInvalidArguments, string(d.Name()))
	}
	// A zero offset is valid.
	_, err := cel2sql.Convert(compileBounds(t, env, `name.lastIndexOf("o", 0) == 0`))
	require.NoError(t, err)
}

// indexOf, as lastIndexOf: a literal negative offset fails conversion with
// ErrInvalidArguments on every dialect, in both APIs (conformance suite
// v0.7.0, strings/index_of_negative_offset). Before, it converted to
// SUBSTRING(name, 0) and selected rows. A zero offset is valid, and a literal
// offset is folded into the SUBSTRING position, which is never bound.
func TestIndexOfNegativeOffsetFails(t *testing.T) {
	env := stringBoundsEnv(t)
	ast, issues := env.Compile(`name.indexOf("o", -1) == -1`)
	require.NoError(t, issues.Err())
	for _, d := range []dialect.Dialect{postgres.New(), mysql.New(), sqlite.New()} {
		_, err := cel2sql.Convert(ast, cel2sql.WithDialect(d))
		require.ErrorIs(t, err, cel2sql.ErrInvalidArguments, string(d.Name()))
		_, err = cel2sql.ConvertParameterized(ast, cel2sql.WithDialect(d))
		require.ErrorIs(t, err, cel2sql.ErrInvalidArguments, string(d.Name()))
	}
	inline, param := convertWith(t, env, postgres.New(), `name.indexOf("o", 0) == 1`)
	assert.Equal(t, `CASE WHEN POSITION('o' IN SUBSTRING(name, 1)) > 0 THEN POSITION('o' IN SUBSTRING(name, 1)) + 0 - 1 ELSE -1 END = 1`, inline)
	assert.Equal(t, `CASE WHEN POSITION($1 IN SUBSTRING(name, 1)) > 0 THEN POSITION($2 IN SUBSTRING(name, 1)) + $3 - 1 ELSE -1 END = $4`, param.SQL)
}

// has() on a path of two or more keys below a variable declared through
// WithJSONVariables tests the whole path in the document, as on a JSON column.
// Before, the first key was read as text: doc->>'a'->'b' on PostgreSQL, which
// fails ("operator does not exist: text -> unknown").
func TestHasNestedPathOfJSONVariable(t *testing.T) {
	env := stringBoundsEnv(t)
	for d, want := range map[dialect.Dialect]string{
		postgres.New(): `jsonb_extract_path(doc, 'a', 'b') IS NOT NULL`,
		mysql.New():    `JSON_CONTAINS_PATH(doc, 'one', '$.a.b')`,
		sqlite.New():   `json_type(doc, '$.a.b') IS NOT NULL`,
	} {
		got, _ := convertWith(t, env, d, `has(doc.a.b)`)
		assert.Equal(t, want, got, string(d.Name()))
	}
}

func compileBounds(t *testing.T, env *cel.Env, expr string) *cel.Ast {
	t.Helper()
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err())
	return ast
}
