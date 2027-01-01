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
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/opensearch"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/pg"
)

// sevenDialects are the seven dialects, by name.
func sevenDialects() map[string]dialect.Dialect {
	d := sqlDialects()
	d["opensearch"] = opensearch.New()
	return d
}

// keyChainEnv declares tree (dyn), page (a map) and a table t with a jsonb
// column doc and a json column raw.
func keyChainEnv(t *testing.T, opts ...cel.EnvOption) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	provider := pg.NewTypeProvider(map[string]pg.Schema{"t": pg.NewSchema([]pg.FieldSchema{
		{Name: "id", Type: "bigint"},
		{Name: "doc", Type: "jsonb", IsJSON: true, IsJSONB: true},
		{Name: "raw", Type: "json", IsJSON: true},
	})})
	env, err := cel.NewEnv(append([]cel.EnvOption{
		cel.CustomTypeProvider(provider),
		cel.Variable("tree", cel.DynType),
		cel.Variable("page", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("t", cel.ObjectType("t")),
	}, opts...)...)
	require.NoError(t, err)
	return env, []cel2sql.ConvertOption{
		cel2sql.WithSchemas(provider.GetSchemas()),
		cel2sql.WithJSONVariables("tree", "page"),
	}
}

func convertOn(t *testing.T, env *cel.Env, expr string, d dialect.Dialect, opts ...cel2sql.ConvertOption) (string, error) {
	t.Helper()
	ast, iss := env.Compile(expr)
	require.NoError(t, iss.Err(), expr)
	return cel2sql.Convert(ast, append(opts, cel2sql.WithDialect(d))...)
}

// TestKeyChainIsFieldChain: a key read by index with a string literal is the
// field of that name, so any mix of the two forms gives exactly the SQL of
// the field chain, in every context and on every dialect, errors included
// (conformance SPEC.md, "JSON key chains").
func TestKeyChainIsFieldChain(t *testing.T) {
	env, opts := keyChainEnv(t)
	pairs := []struct{ index, field string }{
		{`tree["a"]["b"] == "x"`, `tree.a.b == "x"`},
		{`tree.a["b"] == "x"`, `tree.a.b == "x"`},
		{`tree["a"].b == "x"`, `tree.a.b == "x"`},
		{`tree["a"].c.d == "x"`, `tree.a.c.d == "x"`},
		{`tree["a"]["b"] != "x"`, `tree.a.b != "x"`},
		{`!(tree["a"]["b"] == "x")`, `!(tree.a.b == "x")`},
		{`tree["a"]["n"] > 4`, `tree.a.n > 4`},
		{`has(tree["a"].b)`, `has(tree.a.b)`},
		{`size(tree["a"]["labels"]) > 1`, `size(tree.a.labels) > 1`},
		{`"p" in tree["a"]["labels"]`, `"p" in tree.a.labels`},
		{`tree["a"]["labels"].exists(l, l == "p")`, `tree.a.labels.exists(l, l == "p")`},
		{`tree["a"]["labels"][0] == "p"`, `tree.a.labels[0] == "p"`},
		{`tree["a"]["b"].startsWith("x")`, `tree.a.b.startsWith("x")`},
		{`page["a"]["b"] == "x"`, `page.a.b == "x"`},
		{`t.doc["specs"].color == "red"`, `t.doc.specs.color == "red"`},
		{`t.doc["a"]["b"] != "x"`, `t.doc.a.b != "x"`},
		{`has(t.doc["a"].b)`, `has(t.doc.a.b)`},
		{`t.raw["a"]["b"] != "x"`, `t.raw.a.b != "x"`},
		{`has(t.raw["a"]["b"].c)`, `has(t.raw.a.b.c)`},
		{`size(t.raw["a"]["labels"]) > 1`, `size(t.raw.a.labels) > 1`},
	}
	for _, p := range pairs {
		for name, d := range sevenDialects() {
			want, wantErr := convertOn(t, env, p.field, d, opts...)
			got, err := convertOn(t, env, p.index, d, opts...)
			if wantErr != nil {
				require.Error(t, err, "%s on %s", p.index, name)
				assert.Equal(t, wantErr.Error(), err.Error(), "%s on %s", p.index, name)
				continue
			}
			require.NoError(t, err, "%s on %s", p.index, name)
			assert.Equal(t, want, got, "%s on %s", p.index, name)
		}
	}

	// The PostgreSQL function family follows the root column.
	sql, err := convertOn(t, env, `t.raw["a"]["b"] != "x"`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `CASE WHEN json_typeof(t.raw->'a'->'b') = 'null' THEN TRUE ELSE t.raw->'a'->>'b' != 'x' END`, sql)
}

// TestKeyChainKeysArePlainNames: a key that is not a plain name fails with
// ErrInvalidFieldName on every dialect, at any step of a chain; a reserved
// word is data inside the path and is not refused where the key is quoted.
func TestKeyChainKeysArePlainNames(t *testing.T) {
	env, opts := keyChainEnv(t)
	for _, expr := range []string{
		`page["a b"] == "x"`, `page["a-b"] == "x"`, `page[""] == "x"`, `page["1a"] == "x"`,
		`tree.a["b c"] == "x"`, `tree["a"]["b"]["c-d"] == "x"`, `t.doc.a["b c"] == "x"`,
		`has(tree["a b"].c)`,
	} {
		for name, d := range sevenDialects() {
			_, err := convertOn(t, env, expr, d, opts...)
			require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName, "%s on %s", expr, name)
		}
	}
	for name, d := range sqlDialects() {
		_, err := convertOn(t, env, `tree["a"]["select"] == "x"`, d, opts...)
		require.NoError(t, err, name)
	}
}

// chainOf writes tree followed by n steps reading key a, as fields or by
// index, compared with "x".
func chainOf(n int, index bool) string {
	step := ".a"
	if index {
		step = `["a"]`
	}
	return "tree" + strings.Repeat(step, n) + ` == "x"`
}

// TestKeyChainDepth: each field or index step counts one level of depth, so
// tree.a…a == "x" with 98 keys is 100 deep and converts, and with 99 keys
// fails with ErrMaxDepthExceeded, in both forms (conformance SPEC.md,
// "Limits", Steps of a chain). Long chains fail fast.
func TestKeyChainDepth(t *testing.T) {
	env, opts := keyChainEnv(t, cel.ParserRecursionLimit(30000), cel.ParserExpressionSizeLimit(200000))
	for _, index := range []bool{false, true} {
		for name, d := range sevenDialects() {
			_, err := convertOn(t, env, chainOf(98, index), d, opts...)
			require.NoError(t, err, "98 keys (index %v) on %s", index, name)
			_, err = convertOn(t, env, chainOf(99, index), d, opts...)
			require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "99 keys (index %v) on %s", index, name)
		}
		for _, n := range []int{200, 399, 10000} {
			// cel-go's checker takes seconds over 10,000 keys: that chain is
			// only parsed.
			ast, iss := env.Parse(chainOf(n, index))
			require.NoError(t, iss.Err())
			if n < 10000 {
				ast, iss = env.Check(ast)
				require.NoError(t, iss.Err())
			}
			start := time.Now()
			_, err := cel2sql.Convert(ast, append(opts, cel2sql.WithDialect(postgres.New()))...)
			require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "%d keys (index %v)", n, index)
			assert.Less(t, time.Since(start), time.Second, "%d keys (index %v)", n, index)
		}
	}
	ast, iss := env.Compile("has(" + strings.TrimSuffix(chainOf(200, false), ` == "x"`) + ")")
	require.NoError(t, iss.Err())
	_, err := cel2sql.Convert(ast, opts...)
	require.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded)
}

// TestKeyChainAfterListIndex: a list index that more keys follow is a step of
// the one JSON path, and a string-literal index after it is a field (SPEC.md,
// "JSON key chains", A chain after a list index).
func TestKeyChainAfterListIndex(t *testing.T) {
	env, opts := keyChainEnv(t)
	sql, err := convertOn(t, env, `tree.rows[0]["a"]["b"] == "x"`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `tree->'rows'->0->'a'->>'b' = 'x'`, sql)
}

// TestKeyChainColumnChecks: the JSON column or variable at the root of a
// chain is still checked as a column name, and column aliases still apply;
// only the keys inside the path are relaxed.
func TestKeyChainColumnChecks(t *testing.T) {
	long := "j" + strings.Repeat("x", 63)
	env, err := cel.NewEnv(cel.Variable(long, cel.DynType))
	require.NoError(t, err)
	_, err = convertOn(t, env, long+`["a"]["b"] == "x"`, postgres.New(), cel2sql.WithJSONVariables(long))
	require.ErrorIs(t, err, cel2sql.ErrInvalidFieldName)

	env, opts := keyChainEnv(t)
	sql, err := convertOn(t, env, `tree["a"]["b"] == "x"`, postgres.New(),
		append(opts, cel2sql.WithColumnAliases(map[string]string{"tree": "doc_tree"}))...)
	require.NoError(t, err)
	assert.Equal(t, `doc_tree->'a'->>'b' = 'x'`, sql)
}

// TestKeyChainNeedsARowOfTheSchema: an index below a schema JSON column is a
// field only where the root is a row of that schema. A CEL map that shares
// its name with a table keeps the output it had before key chains.
func TestKeyChainNeedsARowOfTheSchema(t *testing.T) {
	provider := pg.NewTypeProvider(map[string]pg.Schema{"t": pg.NewSchema([]pg.FieldSchema{
		{Name: "doc", Type: "jsonb", IsJSON: true, IsJSONB: true},
	})})
	env, err := cel.NewEnv(cel.Variable("t", cel.MapType(cel.StringType, cel.DynType)))
	require.NoError(t, err)
	opts := []cel2sql.ConvertOption{cel2sql.WithSchemas(provider.GetSchemas())}
	for expr, want := range map[string]string{
		`t.doc["a"] == "x"`: `t.doc[1] = 'x'`,
		`has(t.doc["a"].b)`: `t.doc[1].b IS NOT NULL`,
	} {
		sql, err := convertOn(t, env, expr, postgres.New(), opts...)
		require.NoError(t, err, expr)
		assert.Equal(t, want, sql, expr)
	}
}

// TestKeyChainHonoursCancelledContext: the key-chain pass runs before the
// visitor, and a cancelled context stops it with the context's error, even
// where the expression would otherwise fail for another reason.
func TestKeyChainHonoursCancelledContext(t *testing.T) {
	env, opts := keyChainEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, expr := range []string{`tree.a["b c"] == "x"`, `tree["a"]["b"] == "x"`} {
		_, err := convertOn(t, env, expr, postgres.New(), append(opts, cel2sql.WithContext(ctx))...)
		require.ErrorIs(t, err, cel2sql.ErrContextCanceled, expr)
		require.ErrorIs(t, err, context.Canceled, expr)
		require.NotErrorIs(t, err, cel2sql.ErrInvalidFieldName, expr)
		ast, iss := env.Compile(expr)
		require.NoError(t, iss.Err())
		_, err = cel2sql.ConvertParameterized(ast, append(opts, cel2sql.WithContext(ctx))...)
		require.ErrorIs(t, err, cel2sql.ErrContextCanceled, expr)
	}
}

// TestKeyChainMeetsDialectRulesAsFieldDoes: the key-chain pass refuses only
// keys that are not plain names; a dialect's own rules for a key (OpenSearch's
// reserved words) are the field visitor's, so the index form gives the same
// SQL or the same error as the field form on every dialect.
func TestKeyChainMeetsDialectRulesAsFieldDoes(t *testing.T) {
	env, opts := keyChainEnv(t)
	for index, field := range map[string]string{
		`[].exists(i, tree["score"] == "x")`: `[].exists(i, tree.score == "x")`,
		`tree["select"] != "x"`:              `tree.select != "x"`,
		`tree["select"] == "x"`:              `tree.select == "x"`,
	} {
		for name, d := range sevenDialects() {
			want, wantErr := convertOn(t, env, field, d, opts...)
			got, err := convertOn(t, env, index, d, opts...)
			if wantErr != nil {
				require.Error(t, err, "%s on %s", index, name)
				assert.Equal(t, wantErr.Error(), err.Error(), "%s on %s", index, name)
				continue
			}
			require.NoError(t, err, "%s on %s", index, name)
			assert.Equal(t, want, got, "%s on %s", index, name)
		}
	}
}

// TestKeyChainSchemaByVariableName: the schema of a row is found as the field
// form finds it, by the variable's name, whatever its object type is named.
func TestKeyChainSchemaByVariableName(t *testing.T) {
	provider := pg.NewTypeProvider(map[string]pg.Schema{"TestTable": pg.NewSchema([]pg.FieldSchema{
		{Name: "metadata", Type: "jsonb", IsJSON: true, IsJSONB: true},
	})})
	env, err := cel.NewEnv(cel.CustomTypeProvider(provider), cel.Variable("obj", cel.ObjectType("TestTable")))
	require.NoError(t, err)
	schemas := map[string]pg.Schema{"obj": provider.GetSchemas()["TestTable"]}
	for name, d := range sevenDialects() {
		want, err := convertOn(t, env, `obj.metadata.settings.theme == "dark"`, d, cel2sql.WithSchemas(schemas))
		require.NoError(t, err, name)
		got, err := convertOn(t, env, `obj.metadata["settings"].theme == "dark"`, d, cel2sql.WithSchemas(schemas))
		require.NoError(t, err, name)
		assert.Equal(t, want, got, name)
	}
}
