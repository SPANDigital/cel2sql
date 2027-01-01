package cel2sql_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
)

// sameOnEveryDialect asserts that the two expressions give the same SQL, or
// fail with the same error, on every dialect, inline and parameterized.
func sameOnEveryDialect(t *testing.T, env *cel.Env, opts []cel2sql.ConvertOption, a, b string) {
	t.Helper()
	astA, iss := env.Compile(a)
	require.NoError(t, iss.Err(), a)
	astB, iss := env.Compile(b)
	require.NoError(t, iss.Err(), b)
	for name, d := range sevenDialects() {
		o := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithDialect(d))
		sqlA, errA := cel2sql.Convert(astA, o...)
		sqlB, errB := cel2sql.Convert(astB, o...)
		if errB != nil {
			require.Error(t, errA, "%s on %s", a, name)
			assert.Equal(t, errB.Error(), errA.Error(), "%s on %s", a, name)
		} else {
			require.NoError(t, errA, "%s on %s", a, name)
			assert.Equal(t, sqlB, sqlA, "%s on %s", a, name)
		}
		pA, errA := cel2sql.ConvertParameterized(astA, o...)
		pB, errB := cel2sql.ConvertParameterized(astB, o...)
		if errB != nil {
			require.Error(t, errA, "%s on %s (parameterized)", a, name)
		} else {
			require.NoError(t, errA, "%s on %s (parameterized)", a, name)
			assert.Equal(t, pB.SQL, pA.SQL, "%s on %s (parameterized)", a, name)
		}
	}
}

// TestKeyChainOnLoopElement: the iteration variable of a comprehension over
// a JSON list of objects is a JSON value, and a chain of keys from it gives
// exactly the SQL of the field chain, in every context (conformance SPEC.md,
// "JSON key chains", Chains on loop elements).
func TestKeyChainOnLoopElement(t *testing.T) {
	env, opts := keyChainEnv(t)
	for _, pair := range [][2]string{
		{`tree.rows.exists(r, r["a"]["b"] == "x")`, `tree.rows.exists(r, r.a.b == "x")`},
		{`tree.rows.exists(r, r["a"].b != "x")`, `tree.rows.exists(r, r.a.b != "x")`},
		{`!tree.rows.exists(r, r.a["b"] == "x")`, `!tree.rows.exists(r, r.a.b == "x")`},
		{`tree.rows.all(r, r["a"]["n"] > 1)`, `tree.rows.all(r, r.a.n > 1)`},
		{`tree.rows.exists_one(r, r["a"]["n"] > 1)`, `tree.rows.exists_one(r, r.a.n > 1)`},
		{`size(tree.rows.filter(r, r["a"]["n"] > 1)) == 1`, `size(tree.rows.filter(r, r.a.n > 1)) == 1`},
		{`tree.rows.exists(r, has(r["a"].b))`, `tree.rows.exists(r, has(r.a.b))`},
		{`tree.rows.exists(r, !has(r["a"].b))`, `tree.rows.exists(r, !has(r.a.b))`},
		{`tree.rows.exists(r, "q" in r["a"]["labels"])`, `tree.rows.exists(r, "q" in r.a.labels)`},
		{`tree.rows.exists(r, size(r["a"]["labels"]) == 1)`, `tree.rows.exists(r, size(r.a.labels) == 1)`},
		{`tree.rows.exists(r, r["a"]["b"].startsWith("x"))`, `tree.rows.exists(r, r.a.b.startsWith("x"))`},
		{`t.doc.items.exists(i, i["sku"]["code"] == "x")`, `t.doc.items.exists(i, i.sku.code == "x")`},
		{`t.raw.items.exists(i, i["sku"].code == "x")`, `t.raw.items.exists(i, i.sku.code == "x")`},
	} {
		sameOnEveryDialect(t, env, opts, pair[0], pair[1])
	}
}

// TestLoopOverStringsNamedLikeJSON: an iteration variable over a list of
// strings is not JSON, even with the name of a JSON variable.
func TestLoopOverStringsNamedLikeJSON(t *testing.T) {
	env, opts := keyChainEnv(t)
	sql, err := convertOn(t, env, `tree["a"]["labels"].exists(tree, tree == "p")`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(tree->'a'->'labels') AS tree(tree) WHERE tree = 'p')`, sql)
}

// TestKeyChainAfterListIndexForms: a list index that more keys follow is a
// step of the one path, index and field forms alike; OpenSearch, which has
// no list index, fails with ErrUnsupportedDialectFeature (conformance
// SPEC.md, "JSON key chains", A chain after a list index).
func TestKeyChainAfterListIndexForms(t *testing.T) {
	env, opts := keyChainEnv(t)
	for _, pair := range [][2]string{
		{`tree["rows"][0]["a"]["b"] == "r"`, `tree.rows[0].a.b == "r"`},
		{`tree["rows"][0].a["b"] != "r"`, `tree.rows[0].a.b != "r"`},
		{`has(tree["rows"][0]["a"].b)`, `has(tree.rows[0].a.b)`},
		{`!has(tree["rows"][0]["a"].b)`, `!has(tree.rows[0].a.b)`},
		{`"q" in tree["rows"][0]["a"]["labels"]`, `"q" in tree.rows[0].a.labels`},
		{`size(tree["rows"][0]["a"]["labels"]) == 0`, `size(tree.rows[0].a.labels) == 0`},
		{`tree["rows"][0]["a"]["labels"][0] == "q"`, `tree.rows[0].a.labels[0] == "q"`},
		{`t.raw["rows"][0]["a"]["b"] == "r"`, `t.raw.rows[0].a.b == "r"`},
		{`t.doc["rows"][0].a.n > 4`, `t.doc.rows[0].a.n > 4`},
	} {
		sameOnEveryDialect(t, env, opts, pair[0], pair[1])
	}
	want := map[string]string{
		"postgres": `tree->'rows'->0->'a'->>'b' = 'r'`,
		"mysql":    `CASE WHEN JSON_TYPE(tree->'$.rows') = 'ARRAY' THEN tree->>'$.rows[0].a.b' END = 'r'`,
		"sqlite":   `json_extract(tree, '$.rows[0].a.b') = 'r'`,
		"duckdb":   `(tree->'rows'->0->'a'->>'b') = 'r'`,
		"bigquery": `JSON_VALUE(tree, '$.rows[0].a.b') = 'r'`,
		"spark":    `get_json_object(tree, '$.rows[0].a.b') = 'r'`,
	}
	for name, d := range sqlDialects() {
		sql, err := convertOn(t, env, `tree.rows[0].a.b == "r"`, d, opts...)
		require.NoError(t, err, name)
		assert.Equal(t, want[name], sql, name)
	}
	_, err := convertOn(t, env, `tree.rows[0].a.b == "r"`, opensearch.New(), opts...)
	require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
	// A key after an index is still a key: it must be a plain name.
	for name, d := range sevenDialects() {
		_, err := convertOn(t, env, `tree.rows[0]["a b"] == "r"`, d, opts...)
		require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, name)
	}
}

// TestKeyChainAfterListIndexDepth: the list index is one level of depth, and
// long chains after an index fail fast with ErrMaxDepthExceeded.
func TestKeyChainAfterListIndexDepth(t *testing.T) {
	env, opts := keyChainEnv(t, cel.ParserRecursionLimit(30000), cel.ParserExpressionSizeLimit(200000))
	chain := func(n int) string { return "tree.rows[0]" + strings.Repeat(".a", n) + ` == "x"` }
	for name, d := range sevenDialects() {
		_, err := convertOn(t, env, chain(96), d, opts...)
		if name == "opensearch" {
			require.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
		} else {
			require.NoError(t, err, name)
		}
		_, err = convertOn(t, env, chain(97), d, opts...)
		require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, name)
	}
	for _, n := range []int{200, 10000} {
		// cel-go's checker takes seconds over 10,000 keys: that chain is
		// only parsed.
		ast, iss := env.Parse(chain(n))
		require.NoError(t, iss.Err())
		if n < 10000 {
			ast, iss = env.Check(ast)
			require.NoError(t, iss.Err())
		}
		start := time.Now()
		_, err := cel2sql.Convert(ast, append(opts, cel2sql.WithDialect(postgres.New()))...)
		require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "%d keys", n)
		assert.Less(t, time.Since(start), time.Second, "%d keys", n)
	}
	// A cancelled context stops the work before the chain is written.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ast, iss := env.Compile(`tree.rows.exists(r, r["a"]["b"] == "x")`)
	require.NoError(t, iss.Err())
	_, err := cel2sql.Convert(ast, append(opts, cel2sql.WithContext(ctx))...)
	require.ErrorIs(t, err, context.Canceled)
}

// TestHasWhereCELFails: away from the top, has() of a JSON key is guarded by
// the test that its parent is an object, so that neither has() nor !has()
// selects a row where CEL fails; at the top it keeps its form (conformance
// SPEC.md, "JSON key chains", has() where CEL fails).
func TestHasWhereCELFails(t *testing.T) {
	env, opts := keyChainEnv(t)
	for _, c := range []struct{ expr, want string }{
		{`has(tree.a.b)`, `jsonb_extract_path(tree, 'a', 'b') IS NOT NULL`},
		{`!has(tree.a.b)`, `NOT (CASE WHEN jsonb_typeof(tree->'a') = 'object' THEN jsonb_extract_path(tree, 'a', 'b') IS NOT NULL END)`},
		{`!has(tree.a)`, `NOT (CASE WHEN jsonb_typeof(tree) = 'object' THEN tree->'a' IS NOT NULL END)`},
		{`!has(t.raw.a.b)`, `NOT (CASE WHEN json_typeof(t.raw->'a') = 'object' THEN t.raw->'a'->'b' IS NOT NULL END)`},
		{`has(tree.a.b) == false`, `CASE WHEN jsonb_typeof(tree->'a') = 'object' THEN jsonb_extract_path(tree, 'a', 'b') IS NOT NULL END IS FALSE`},
	} {
		sql, err := convertOn(t, env, c.expr, postgres.New(), opts...)
		require.NoError(t, err, c.expr)
		assert.Equal(t, c.want, sql, c.expr)
	}
}

// TestHasOfKeyOfListElement: has() of a key read directly off a list element
// of a JSON value is a JSON presence test on the one path, with the object
// guard away from the top; Spark has no exact form for it and refuses it.
func TestHasOfKeyOfListElement(t *testing.T) {
	env, opts := keyChainEnv(t)
	for expr, want := range map[string]string{
		`has(tree.rows[0].a)`:      `tree->'rows'->0->'a' IS NOT NULL`,
		`!has(tree.rows[0].a)`:     `NOT (CASE WHEN jsonb_typeof(tree->'rows'->0) = 'object' THEN tree->'rows'->0->'a' IS NOT NULL END)`,
		`has(t.raw.rows[0].a)`:     `t.raw->'rows'->0->'a' IS NOT NULL`,
		`has(tree.rows[0][0].a)`:   `tree->'rows'->0->0->'a' IS NOT NULL`,
		`tree.rows[0][0].a == "x"`: `CASE WHEN jsonb_typeof(tree->'rows') = 'array' THEN tree->'rows'->0->0->>'a' END = 'x'`,
	} {
		sql, err := convertOn(t, env, expr, postgres.New(), opts...)
		require.NoError(t, err, expr)
		assert.Equal(t, want, sql, expr)
	}
	sql, err := convertOn(t, env, `!has(tree.rows[0].a)`, mysql.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `NOT (CASE WHEN JSON_TYPE(tree->'$.rows') = 'ARRAY' AND JSON_TYPE(tree->'$.rows[0]') = 'OBJECT' THEN JSON_CONTAINS_PATH(tree, 'one', '$.rows[0].a') END)`, sql)
	for _, expr := range []string{`has(tree.rows[0].a)`, `!has(tree.rows[0].a)`, `has(t.raw.rows[0].a)`} {
		_, err := convertOn(t, env, expr, spark.New(), opts...)
		assert.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature, expr)
	}
	for _, pair := range [][2]string{
		{`!has(tree["rows"][0].a)`, `!has(tree.rows[0].a)`},
		{`tree["rows"][0][0]["a"] == "x"`, `tree.rows[0][0].a == "x"`},
		{`tree.rows[1.0].a == "x"`, `tree.rows[1].a == "x"`},
		{`has(tree.rows[1.0].a.b)`, `has(tree.rows[1].a.b)`},
		{`tree.rows[0u].a == "x"`, `tree.rows[0].a == "x"`},
	} {
		sameOnEveryDialect(t, env, opts, pair[0], pair[1])
	}
}

// TestIndexOnJSONVariableIsJSONB: a list index step right on a variable
// declared through WithJSONVariables keeps it jsonb.
func TestIndexOnJSONVariableIsJSONB(t *testing.T) {
	env, err := cel.NewEnv(cel.Variable("tree", cel.DynType))
	require.NoError(t, err)
	sql, err := convertOn(t, env, `tree[0].labels.exists(x, x == "q")`, postgres.New(), cel2sql.WithJSONVariables("tree"))
	require.NoError(t, err)
	assert.Equal(t, `EXISTS (SELECT 1 FROM jsonb_array_elements_text(tree->0->'labels') AS x WHERE x = 'q')`, sql)
}
