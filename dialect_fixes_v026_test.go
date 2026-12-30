package cel2sql_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
)

// Checks for conformance suite v0.26.0.

// An iteration variable that equals, ignoring ASCII case, a name read inside
// its comprehension and bound outside it takes the first free generated name
// (SPEC.md, "JSON lists", Two names that differ only in case, both read).
func TestV026LoopNamesFoldedTogether(t *testing.T) {
	env, opts := v023Env(t)
	aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"age": "Years"}))
	takenAlias := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"age": "age_1"}))
	for _, tc := range []struct {
		expr string
		opts []cel2sql.ConvertOption
		d    dialect.Dialect
		want string
	}{
		// A variable of the environment read inside the comprehension.
		{`labels.exists(AGE, AGE == "x" || age > 1)`, opts, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS AGE_1 WHERE AGE_1 = 'x' OR age > 1)`},
		{`labels.exists(AGE, AGE == "x" || age > 1)`, opts, spark.New(), `exists(from_json(labels, 'ARRAY<STRING>'), AGE_1 -> AGE_1 = 'x' OR age > 1)`},
		// Read outside it, the variable is not inside, and the name stays.
		{`labels.exists(AGE, AGE == "x") && age > 1`, opts, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS AGE(AGE) WHERE AGE = 'x') AND age > 1`},
		// The same name exactly is the inner variable, which hides the outer one.
		{`["a"].exists(y, labels.exists(y, y == "b"))`, opts, sqlite.New(), `EXISTS (SELECT 1 FROM json_each(json_array('a')) AS y WHERE EXISTS (SELECT 1 FROM json_each(labels) AS y WHERE y.value = 'b'))`},
		// A name bound inside the comprehension is not read from outside it.
		{`["a"].exists(y, labels.exists(Y, Y == "b"))`, opts, postgres.New(), `EXISTS (SELECT 1 FROM UNNEST(ARRAY['a']) AS y WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS Y(Y) WHERE Y = 'b'))`},
		// y_1 is an iteration variable of the expression, and Y_2 folds to a
		// name generated earlier.
		{`["a"].exists(Y, ["q"].exists(y_1, labels.exists(y, y == Y) && labels.exists(y, y == Y)))`, opts, postgres.New(), `EXISTS (SELECT 1 FROM UNNEST(ARRAY['a']) AS Y WHERE EXISTS (SELECT 1 FROM UNNEST(ARRAY['q']) AS y_1 WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS y_2 WHERE y_2 = Y) AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS y_3 WHERE y_3 = Y)))`},
		// The SQL name of a variable read inside, its column alias, counts.
		{`labels.exists(years, years == "x" || age > 1)`, aliased, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS years_1 WHERE years_1 = 'x' OR Years > 1)`},
		// A generated name that is the SQL name of a variable is taken.
		{`labels.exists(AGE, AGE == "x" || age > 1)`, takenAlias, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS AGE_2 WHERE AGE_2 = 'x' OR age_1 > 1)`},
	} {
		ast, issues := env.Compile(tc.expr)
		require.NoError(t, issues.Err(), tc.expr)
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(tc.d)}, tc.opts...)...)
		require.NoError(t, err, tc.expr)
		require.Equal(t, tc.want, got, tc.expr)
		// The AST the caller passed is left as it was: a second conversion
		// gives the same SQL.
		again, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(tc.d)}, tc.opts...)...)
		require.NoError(t, err)
		require.Equal(t, got, again, tc.expr)
	}
}
