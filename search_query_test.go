package cel2sql_test

import (
	"testing"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
)

// searchEnv declares the variables of the OpenSearch tests: scalar columns, a
// multi-valued field and a JSON variable.
func searchEnv(t *testing.T) *cel.Env {
	t.Helper()
	env, err := cel.NewEnv(
		ext.Strings(),
		cel.Variable("name", cel.StringType),
		cel.Variable("adult", cel.BoolType),
		cel.Variable("age", cel.IntType),
		cel.Variable("height", cel.DoubleType),
		cel.Variable("scores", cel.ListType(cel.IntType)),
		cel.Variable("tags", cel.ListType(cel.StringType)),
		cel.Variable("page", cel.MapType(cel.StringType, cel.StringType)),
	)
	require.NoError(t, err)
	return env
}

func convertSearch(t *testing.T, expr string) (string, error) {
	t.Helper()
	ast, issues := searchEnv(t).Compile(expr)
	require.NoError(t, issues.Err(), expr)
	return cel2sql.Convert(ast, cel2sql.WithDialect(opensearch.New()), cel2sql.WithJSONVariables("page"))
}

// On OpenSearch NOT is a must_not query, which also selects a document whose
// field is missing, so negation is pushed down to the leaves (conformance
// SPEC.md, "OpenSearch", "Negation"). The suite covers one case of each leaf;
// these cover the combinations.
func TestSearchQueryNegationPushdown(t *testing.T) {
	tests := map[string]string{
		`!(age > 30)`:                              "age <= 30",
		`!(age >= 30)`:                             "age < 30",
		`!(age < 30)`:                              "age >= 30",
		`!(age <= 30)`:                             "age > 30",
		`!(name != "a")`:                           "name = 'a'",
		`!!(age > 30)`:                             "age > 30",
		`!(age > 30 && name == "a")`:               "age <= 30 OR name != 'a'",
		`!(age > 30 || name == "a")`:               "age <= 30 AND name != 'a'",
		`!(age > 30 || (name == "a" && adult))`:    "age <= 30 AND (name != 'a' OR adult = false)",
		`height > 1.0 && !(age > 30 && adult)`:     "height > 1.0 AND (age <= 30 OR adult = false)",
		`height > 1.0 || !(age > 30 && adult)`:     "height > 1.0 OR age <= 30 OR adult = false",
		`!(name in ["a", "b", "c"])`:               "name != 'a' AND name != 'b' AND name != 'c'",
		`!adult`:                                   "adult = false",
		`!!adult`:                                  "adult = true",
		`!(adult == true)`:                         "NOT adult = true",
		`!(adult != true)`:                         "adult = true",
		`!(adult == false)`:                        "NOT adult = false",
		`adult != false`:                           "NOT adult = false",
		`!name.startsWith("a")`:                    "LOCATE('a', name) != 1",
		`!name.endsWith("z")`:                      "LOCATE(REVERSE('z'), REVERSE(name)) != 1",
		`!name.contains("b")`:                      "LOCATE('b', name) <= 0",
		`!name.matches("^a")`:                      `(name REGEXP '[\\s\\S]*(?:^a)[\\s\\S]*') != 1`,
		`!tags.exists(t, t == "x")`:                "NOT tags = 'x'",
		`!(age > 30) && !tags.exists(t, t == "x")`: "age <= 30 AND NOT tags = 'x'",
	}
	for expr, want := range tests {
		t.Run(expr, func(t *testing.T) {
			got, err := convertSearch(t, expr)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

// Any other operand of ! fails: its must_not form would select a document
// that CEL's negation does not.
func TestSearchQueryUnsupportedNegation(t *testing.T) {
	for _, expr := range []string{
		`!(age > 30 ? adult : false)`,
		`!(name in tags)`,
		`![1, 2].exists(x, x == age)`,
		`!scores.exists(s, s > age)`,
	} {
		t.Run(expr, func(t *testing.T) {
			_, err := convertSearch(t, expr)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		})
	}
}

// The shapes of exists() that have a form on the plugin's current engine,
// and those that do not (SPEC.md, "Comprehensions").
func TestSearchQueryExists(t *testing.T) {
	tests := map[string]string{
		`scores.exists(s, s > 86)`:             "scores > 86",
		`scores.exists(s, 86 < s)`:             "scores > 86",
		`scores.exists(s, 86 <= s)`:            "scores >= 86",
		`scores.exists(s, s == 90) && age > 1`: "scores = 90 AND age > 1",
		`["a", "b"].exists(n, name == n)`:      "(name = 'a' OR name = 'b')",
		`[1, 2].exists(x, x == age || x == 3)`: "((1 = age OR 1 = 3) OR (2 = age OR 2 = 3))",
		`[1, 2].exists(x, x < age) || adult`:   "(1 < age OR 2 < age) OR adult = true",
	}
	for expr, want := range tests {
		t.Run(expr, func(t *testing.T) {
			got, err := convertSearch(t, expr)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}

	for _, expr := range []string{
		`scores.exists(s, s != 90)`,
		`scores.exists(s, s > 80 && s < 89)`,
		`scores.exists(s, s > age)`,
		`tags.exists(t, t.startsWith("a"))`,
		`scores.all(s, s > 1)`,
		`scores.exists_one(s, s > 1)`,
		`scores.map(s, s * 2).exists(d, d > 1)`,
		`scores.filter(s, s > 1).exists(d, d > 1)`,
		`tags.exists(a, tags.exists(b, a == b))`,
		`[1, age].exists(x, x == 2)`,
	} {
		t.Run("rejected "+expr, func(t *testing.T) {
			_, err := convertSearch(t, expr)
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		})
	}
}

// Unary minus of anything but a number literal does not parse on OpenSearch,
// and is written 0 - x; as an operand of arithmetic it is parenthesized, so
// that it is not read as part of a longer difference.
func TestSearchQueryUnaryMinus(t *testing.T) {
	tests := map[string]string{
		`-age < -5`:      "0 - age < -5",
		`-age * 2 < -5`:  "(0 - age) * 2 < -5",
		`10 - -age > 5`:  "10 - (0 - age) > 5",
		`-(-age) > 5`:    "0 - (0 - age) > 5",
		`-(age + 1) < 0`: "0 - (age + 1) < 0",
		`-height < -1.5`: "0 - height < -1.5",
	}
	for expr, want := range tests {
		t.Run(expr, func(t *testing.T) {
			got, err := convertSearch(t, expr)
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

// has() on a JSON or map value is rejected on OpenSearch, which does not
// index a JSON null, and negated as well.
func TestSearchQueryJSONHas(t *testing.T) {
	for _, expr := range []string{`has(page.title)`, `!has(page.title)`} {
		_, err := convertSearch(t, expr)
		require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, expr)
	}
}

// The other dialects are unaffected: NOT and IS TRUE stay as they were.
func TestSearchQueryRulesAreOpenSearchOnly(t *testing.T) {
	ast, issues := searchEnv(t).Compile(`!(age > 30 && adult != true) && -age < 0`)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, cel2sql.WithDialect(postgres.New()))
	require.NoError(t, err)
	assert.Equal(t, "NOT (age > 30 AND adult IS NOT TRUE) AND -age < 0", got)
}
