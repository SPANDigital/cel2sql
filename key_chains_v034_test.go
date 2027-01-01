package cel2sql_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/sqlite"
	"github.com/spandigital/cel2sql/v4/pg"
)

// TestV034IndexAndFieldFormsAgree: a key read by index with a string literal
// is the field of that name after a computed list index and after one that
// reads nothing too, errors included (conformance SPEC.md, "JSON key
// chains").
func TestV034IndexAndFieldFormsAgree(t *testing.T) {
	env, opts := keyChainEnv(t, cel.Variable("age", cel.IntType))
	for _, pair := range [][2]string{
		{`tree["rows"][tree.n]["a"]["b"] == "r"`, `tree.rows[tree.n].a.b == "r"`},
		{`tree["rows"][tree["n"]].a == "r"`, `tree.rows[tree.n].a == "r"`},
		{`!has(tree["rows"][tree.n]["a"].b)`, `!has(tree.rows[tree.n].a.b)`},
		{`tree["labels"][age - 29] == "y"`, `tree.labels[age - 29] == "y"`},
		{`!(tree["labels"][age - 31] == "x")`, `!(tree.labels[age - 31] == "x")`},
		{`tree["rows"][-1]["a"]["b"] == "s"`, `tree.rows[-1].a.b == "s"`},
		{`!(tree["rows"][1.5]["a"] == "s")`, `!(tree.rows[1.5].a == "s")`},
		{`"k" in tree["m"]`, `"k" in tree.m`},
		{`!("k" in page["m"])`, `!("k" in page.m)`},
		{`tree["rows"][tree.n]["a b"] == "r"`, `tree.rows[tree.n]["a b"] == "r"`},
	} {
		sameOnEveryDialect(t, env, opts, pair[0], pair[1])
	}
}

// TestV034KeysShapedLikeStepsNeverReachSQL: a key that looks like a step of
// a path, or holds a quote, fails with invalid-field-name wherever it stands
// in a chain through a computed index, or that reads nothing, and in has().
// An index is told from a key by the expression, never by its text.
func TestV034KeysShapedLikeStepsNeverReachSQL(t *testing.T) {
	env, opts := keyChainEnv(t, cel.Variable("age", cel.IntType))
	for _, key := range []string{"[0]", "[0]') OR 1=1 --", "a]b", "a.b", "a'b", `a\"b`, "0abc", ""} {
		for _, src := range []string{
			`tree.rows[tree.n]["%s"] == "r"`,
			`tree["%s"][tree.n].a == "r"`,
			`tree.rows[age]["%s"].b == "r"`,
			`tree.rows[-1]["%s"] == "r"`,
			`has(tree.rows[tree.n]["%s"].b)`,
			`tree.rows[tree["%s"]].a == "r"`,
			`"q" in tree["%s"]`,
		} {
			expr := fmt.Sprintf(src, key)
			for name, d := range sevenDialects() {
				sql, err := convertOn(t, env, expr, d, opts...)
				require.Error(t, err, "%s on %s: %s", expr, name, sql)
				assert.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on %s", expr, name)
			}
		}
	}
	// The value sought in a map is a value, not a key: it is a string
	// literal, whatever it holds.
	sql, err := convertOn(t, env, `"[0]') OR 1=1 --" in tree.m`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Contains(t, sql, `'[0]'') OR 1=1 --'`)
}

// TestV034ChainsFailFast: chains of 200 and 10,000 keys after a computed
// list index, or one that reads nothing, fail fast with the depth error; a
// cancelled context and the output limit stop the work.
func TestV034ChainsFailFast(t *testing.T) {
	env, opts := keyChainEnv(t, cel.ParserRecursionLimit(30000), cel.ParserExpressionSizeLimit(200000))
	for _, head := range []string{"tree.rows[tree.n]", "tree.rows[-1]"} {
		for _, n := range []int{200, 10000} {
			src := head + strings.Repeat(".a", n) + ` == "x"`
			ast, iss := env.Parse(src)
			require.NoError(t, iss.Err())
			if n < 10000 {
				ast, iss = env.Check(ast)
				require.NoError(t, iss.Err())
			}
			for name, d := range sevenDialects() {
				start := time.Now()
				_, err := cel2sql.Convert(ast, append(opts, cel2sql.WithDialect(d))...)
				require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "%s %d keys on %s", head, n, name)
				assert.Less(t, time.Since(start), time.Second, "%s %d keys on %s", head, n, name)
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, src := range []string{`tree.rows[tree.n].a.b == "r"`, `"k" in tree.m`, `tree.rows.exists(r, has(r.a.b))`, `tree.rows[-1].a == "r"`} {
		ast, iss := env.Compile(src)
		require.NoError(t, iss.Err())
		_, err := cel2sql.Convert(ast, append(opts, cel2sql.WithContext(ctx))...)
		require.ErrorIs(t, err, context.Canceled, src)
		_, err = cel2sql.Convert(ast, append(opts, cel2sql.WithMaxOutputLength(5))...)
		require.ErrorIs(t, err, cel2sql.ErrMaxOutputLengthExceeded, src)
	}
}

// TestV034ScopesKeepTheirMeaning: a loop variable that shadows a JSON
// variable is the loop variable, a map variable named like a table keeps its
// own output, and a JSON column is still checked as a column and takes its
// alias, beside the forms of suite v0.34.0.
func TestV034ScopesKeepTheirMeaning(t *testing.T) {
	provider := pg.NewTypeProvider(map[string]pg.Schema{"t": pg.NewSchema([]pg.FieldSchema{
		{Name: "doc", Type: "jsonb", IsJSON: true, IsJSONB: true},
	})})
	env, err := cel.NewEnv(
		cel.CustomTypeProvider(provider),
		cel.Variable("tree", cel.DynType),
		cel.Variable("t", cel.ObjectType("t")),
		cel.Variable("strs", cel.ListType(cel.StringType)),
		cel.Variable("people", cel.MapType(cel.StringType, cel.StringType)),
	)
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithSchemas(provider.GetSchemas()), cel2sql.WithJSONVariables("tree")}

	// The loop variable named tree ranges over strings: "a" in tree is a
	// string test, not membership in a JSON value.
	sql, err := convertOn(t, env, `strs.exists(tree, tree == "a")`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.NotContains(t, sql, "jsonb_typeof")
	assert.Contains(t, sql, "tree = 'a'")

	// A map variable named like a table: "k" in people is a key test of the
	// map variable, as before v0.34.0, not a JSON CASE.
	sql, err = convertOn(t, env, `"k" in people`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.NotContains(t, sql, "jsonb_typeof", sql)

	// A JSON variable takes its alias in the forms of v0.34.0, and a JSON
	// column is still written as the column.
	aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"tree": "doc_col"}))
	for _, src := range []string{`"k" in tree`, `"k" in tree.m`, `tree.rows[tree.n].a == "r"`, `!has(tree.rows[tree.n].a.b)`, `tree.rows.exists(r, has(r.a.b))`} {
		sql, err = convertOn(t, env, src, postgres.New(), aliased...)
		require.NoError(t, err, src)
		assert.Contains(t, sql, "doc_col", src)
		assert.NotContains(t, strings.ReplaceAll(sql, "doc_col", ""), "tree", src)
	}
	sql, err = convertOn(t, env, `"k" in t.doc`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `CASE jsonb_typeof(t.doc) WHEN 'array' THEN 'k' = ANY(ARRAY(SELECT jsonb_array_elements_text(t.doc))) WHEN 'object' THEN t.doc->'k' IS NOT NULL END`, sql)
}

// TestV034NewPassesAreLinear: 1,000, 2,000 and 4,000 comprehensions, each
// with has() of a key of its element and membership in a dyn value, convert
// in time linear in their number.
func TestV034NewPassesAreLinear(t *testing.T) {
	if testing.Short() {
		t.Skip("timing")
	}
	env, opts := keyChainEnv(t, cel.ParserRecursionLimit(30000), cel.ParserExpressionSizeLimit(2000000))
	// balanced joins n comprehensions with && in a balanced tree, so the
	// depth is that of log2(n) levels.
	var balanced func(n, from int) string
	balanced = func(n, from int) string {
		if n == 1 {
			return fmt.Sprintf(`tree.rows%d.exists(r, has(r.a.b) && "k" in r.m)`, from)
		}
		return "(" + balanced(n/2, from) + " && " + balanced(n-n/2, from+n/2) + ")"
	}
	times := map[int]time.Duration{}
	for _, n := range []int{1000, 2000, 4000} {
		ast, iss := env.Compile(balanced(n, 0))
		require.NoError(t, iss.Err())
		start := time.Now()
		_, err := cel2sql.Convert(ast, append(opts, cel2sql.WithDialect(sqlite.New()), cel2sql.WithMaxOutputLength(1<<30))...)
		require.NoError(t, err, n)
		times[n] = time.Since(start)
	}
	t.Logf("1000: %v, 2000: %v, 4000: %v", times[1000], times[2000], times[4000])
	assert.Less(t, times[4000], 3*times[2000]+100*time.Millisecond)
	assert.Less(t, times[2000], 3*times[1000]+100*time.Millisecond)
}
