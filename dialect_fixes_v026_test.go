package cel2sql_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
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
		{`["a"].exists(Y, ["q"].exists(y_1, labels.exists(y, y == Y) && labels.exists(y, y == Y)))`, opts, postgres.New(), `EXISTS (SELECT 1 FROM UNNEST(ARRAY['a']) AS Y WHERE EXISTS (SELECT 1 FROM UNNEST(ARRAY['q']) AS y_1 WHERE EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS y_2 WHERE y_2 IS NOT DISTINCT FROM Y) AND EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS y_3 WHERE y_3 IS NOT DISTINCT FROM Y)))`},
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

// Over a list of scalars whose predicate compares the element with a dyn
// value, exists() below the top is TRUE IN (SELECT p ...), all() is
// FALSE NOT IN (SELECT p ...) and exists_one() the NULL-preserving scalar
// subquery, wherever they are (SPEC.md, "Missing keys and
// JSON null", Elements that lack a field).
func TestV026ElementBesideDynValue(t *testing.T) {
	env, opts := v024Env(t)
	runFixes(t, env, opts, map[string]map[dialect.Dialect]fixWant{
		// At the top exists() keeps EXISTS, which selects the same rows.
		`labels.exists(x, x == doc.brand)`: {
			postgres.New(): {sql: `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS x WHERE CASE WHEN x IS NULL OR jsonb_typeof(doc->'brand') = 'null' THEN x IS NULL AND jsonb_typeof(doc->'brand') = 'null' ELSE x = doc->>'brand' END)`},
		},
		`!labels.exists(x, x == doc.brand)`: {
			postgres.New(): {sql: `NOT (CASE WHEN labels IS NOT NULL THEN TRUE IN (SELECT CASE WHEN x IS NULL OR jsonb_typeof(doc->'brand') = 'null' THEN x IS NULL AND jsonb_typeof(doc->'brand') = 'null' ELSE x = doc->>'brand' END FROM jsonb_array_elements_text(labels) AS x) END)`},
			mysql.New():    {sql: `NOT (CASE WHEN labels IS NOT NULL THEN TRUE IN (SELECT CASE WHEN x.value IS NULL OR JSON_TYPE(doc->'$.brand') = 'NULL' THEN x.value IS NULL AND JSON_TYPE(doc->'$.brand') = 'NULL' ELSE x.value = doc->>'$.brand' END FROM JSON_TABLE(labels, '$[*]' COLUMNS(value TEXT PATH '$')) AS x) END)`},
			// Spark's exists() is three-valued already.
			spark.New(): {sql: `NOT exists(from_json(labels, 'ARRAY<STRING>'), x -> CASE WHEN x IS NULL OR schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' THEN x IS NULL AND schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' ELSE x = get_json_object(doc, '$.brand') END)`},
		},
		// all() at the top; on MySQL the any-of is bare at the top.
		`labels.all(x, x != doc.brand)`: {
			postgres.New(): {sql: `CASE WHEN labels IS NOT NULL THEN FALSE NOT IN (SELECT CASE WHEN x IS NULL OR jsonb_typeof(doc->'brand') = 'null' THEN NOT (x IS NULL AND jsonb_typeof(doc->'brand') = 'null') ELSE x != doc->>'brand' END FROM jsonb_array_elements_text(labels) AS x) END`},
			mysql.New():    {sql: `CASE WHEN labels IS NOT NULL THEN FALSE NOT IN (SELECT CASE WHEN x.value IS NULL OR JSON_TYPE(doc->'$.brand') = 'NULL' THEN NOT (x.value IS NULL AND JSON_TYPE(doc->'$.brand') = 'NULL') ELSE x.value != doc->>'$.brand' END FROM JSON_TABLE(labels, '$[*]' COLUMNS(value TEXT PATH '$')) AS x) END`},
		},
		// Below the top without a guard: MySQL compares the any-of with TRUE.
		`(["a", "b"].exists(x, x == doc.brand) ? 1 : 0) == 1`: {
			postgres.New(): {sql: `(CASE TRUE IN (SELECT CASE WHEN x IS NULL OR jsonb_typeof(doc->'brand') = 'null' THEN x IS NULL AND jsonb_typeof(doc->'brand') = 'null' ELSE x = doc->>'brand' END FROM UNNEST(ARRAY['a', 'b']) AS x) WHEN TRUE THEN 1 WHEN FALSE THEN 0 END) = 1`},
			mysql.New():    {sql: `(CASE (TRUE IN (SELECT CASE WHEN x.value IS NULL OR JSON_TYPE(doc->'$.brand') = 'NULL' THEN x.value IS NULL AND JSON_TYPE(doc->'$.brand') = 'NULL' ELSE x.value = doc->>'$.brand' END FROM JSON_TABLE(JSON_ARRAY('a', 'b'), '$[*]' COLUMNS(value TEXT PATH '$')) AS x)) = TRUE WHEN TRUE THEN 1 WHEN FALSE THEN 0 END) = 1`},
		},
		// A literal or a column beside the element keeps the forms from before.
		`!labels.exists(x, x == "a")`: {
			postgres.New(): {sql: `NOT (CASE WHEN labels IS NOT NULL THEN EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS x WHERE x = 'a') END)`},
		},
		// exists_one() takes the scalar subquery that keeps the NULL of a
		// missing value, wherever it is; on Spark with the forall() guard.
		`!labels.exists_one(x, x == doc.brand)`: {
			postgres.New(): {sql: `NOT (CASE WHEN labels IS NOT NULL THEN (SELECT CASE WHEN COUNT(*) = COUNT(CASE WHEN x IS NULL OR jsonb_typeof(doc->'brand') = 'null' THEN x IS NULL AND jsonb_typeof(doc->'brand') = 'null' ELSE x = doc->>'brand' END) THEN COUNT(CASE WHEN CASE WHEN x IS NULL OR jsonb_typeof(doc->'brand') = 'null' THEN x IS NULL AND jsonb_typeof(doc->'brand') = 'null' ELSE x = doc->>'brand' END THEN 1 END) = 1 END FROM jsonb_array_elements_text(labels) AS x) END)`},
			spark.New():    {sql: `NOT (CASE WHEN forall(from_json(labels, 'ARRAY<STRING>'), x -> (CASE WHEN x IS NULL OR schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' THEN x IS NULL AND schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' ELSE x = get_json_object(doc, '$.brand') END) IS NOT NULL) THEN array_size(filter(from_json(labels, 'ARRAY<STRING>'), x -> CASE WHEN x IS NULL OR schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' THEN x IS NULL AND schema_of_variant(variant_get(parse_json(doc), '$.brand')) = 'VOID' ELSE x = get_json_object(doc, '$.brand') END)) = 1 END)`},
		},
	})
}

// falseForMissing embeds PostgreSQL and overrides only WriteJSONNullTest,
// with a test that is FALSE for a missing key. It must not inherit
// PostgreSQL's dialect.JSONNullTestNullForMissing answer.
type falseForMissing struct{ *postgres.Dialect }

func (falseForMissing) WriteJSONNullTest(w *strings.Builder, _ bool, writeBase func() error, path []string) error {
	w.WriteString("COALESCE(jsonb_typeof(")
	if err := writeBase(); err != nil {
		return err
	}
	for _, p := range path {
		w.WriteString("->'" + p + "'")
	}
	w.WriteString(") = 'null', FALSE)")
	return nil
}

// optedIn embeds PostgreSQL, keeps its JSON-null test, and says so.
type optedIn struct{ *postgres.Dialect }

func (optedIn) JSONNullTestIsNullForMissingOf(dialect.Dialect) bool { return true }

// A wrapper of a built-in dialect does not inherit its opt-in to the form for
// two values that can be null; one that implements
// dialect.JSONNullTestNullForMissingOf itself gets the form. The built-in
// dialect keeps it.
func TestV026JSONNullTestOptInIsNotInherited(t *testing.T) {
	env, opts := v024Env(t)
	twoValues := `CASE WHEN jsonb_typeof(doc->'brand') = 'null' OR name IS NULL THEN NOT (jsonb_typeof(doc->'brand') = 'null' AND name IS NULL) ELSE doc->>'brand' != name END`
	for _, tc := range []struct {
		d    dialect.Dialect
		want string
	}{
		{postgres.New(), twoValues},
		{optedIn{postgres.New()}, twoValues},
		{falseForMissing{postgres.New()}, `CASE WHEN COALESCE(jsonb_typeof(doc->'brand') = 'null', FALSE) THEN TRUE ELSE doc->>'brand' != name END`},
	} {
		ast, issues := env.Compile(`doc.brand != name`)
		require.NoError(t, issues.Err())
		got, err := cel2sql.Convert(ast, append([]cel2sql.ConvertOption{cel2sql.WithDialect(tc.d)}, opts...)...)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%T", tc.d)
	}
	// The built-in still answers the old marker, for callers that ask it.
	_, ok := any(falseForMissing{postgres.New()}).(dialect.JSONNullTestNullForMissing)
	require.True(t, ok)
}

// A column alias that equals an iteration variable exactly is a name read
// inside the comprehension and bound outside it.
func TestV026LoopNameExactColumnAlias(t *testing.T) {
	env, opts := v023Env(t)
	aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"age": "years"}))
	ast, issues := env.Compile(`labels.exists(years, years == "x" || age > 1)`)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, aliased...)
	require.NoError(t, err)
	require.Equal(t, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(labels) AS years_1 WHERE years_1 = 'x' OR years > 1)`, got)
}

// A generated name fits the dialect's identifier limit: the base is
// shortened to leave room for the suffix, and the shortened name is checked
// for collisions as any other.
func TestV026LoopNameFitsIdentifierLimit(t *testing.T) {
	env, opts := v023Env(t)
	limit := postgres.New().MaxIdentifierLength()
	inner := strings.Repeat("a", limit-1)
	outer := strings.ToUpper(inner)
	taken := strings.Repeat("a", limit-2) + "_1"
	expr := `["x"].exists(` + outer + `, ["q"].exists(` + taken + `, labels.exists(` + inner + `, ` + inner + ` == ` + outer + `)))`
	ast, issues := env.Compile(expr)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, opts...)
	require.NoError(t, err)
	want := strings.Repeat("a", limit-2) + "_2"
	require.Len(t, want, limit)
	require.Contains(t, got, " AS "+want+" WHERE "+want+" IS NOT DISTINCT FROM "+outer)
}

// Many siblings renamed alike take successive suffixes, each found once.
func TestV026LoopNameManySiblings(t *testing.T) {
	env, opts := v023Env(t)
	const n = 200
	parts := make([]string, n)
	for i := range parts {
		parts[i] = `labels.exists(y, y == Y)`
	}
	ast, issues := env.Compile(`["x"].exists(Y, [` + strings.Join(parts, ", ") + `].exists(b, b))`)
	require.NoError(t, issues.Err())
	got, err := cel2sql.Convert(ast, append(opts, cel2sql.WithMaxOutputLength(1<<20))...)
	require.NoError(t, err)
	for i := 1; i <= n; i++ {
		require.Contains(t, got, fmt.Sprintf(" AS y_%d WHERE y_%d IS NOT DISTINCT FROM Y", i, i))
	}
	require.NotContains(t, got, fmt.Sprintf("y_%d ", n+1))
}
