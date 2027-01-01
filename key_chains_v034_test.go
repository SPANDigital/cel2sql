package cel2sql_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/ext"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/spandigital/cel2sql/v4"
	"github.com/spandigital/cel2sql/v4/dialect"
	"github.com/spandigital/cel2sql/v4/dialect/bigquery"
	"github.com/spandigital/cel2sql/v4/dialect/duckdb"
	"github.com/spandigital/cel2sql/v4/dialect/mysql"
	"github.com/spandigital/cel2sql/v4/dialect/postgres"
	"github.com/spandigital/cel2sql/v4/dialect/spark"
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

// reviewEnv declares the variables of the review checks of suite v0.34.0:
// tree and page as in keyChainEnv, a map<string, int> held in JSON, and the
// columns name, key and value.
func reviewEnv(t *testing.T) (*cel.Env, []cel2sql.ConvertOption) {
	t.Helper()
	env, opts := keyChainEnv(t,
		cel.Variable("string_int_map", cel.MapType(cel.StringType, cel.IntType)),
		cel.Variable("name", cel.StringType), cel.Variable("key", cel.StringType),
		cel.Variable("value", cel.StringType), cel.Variable("k", cel.StringType),
		cel.Variable("age", cel.IntType), cel.Variable("rowid", cel.StringType), ext.Strings(),
		cel.ParserRecursionLimit(30000), cel.ParserExpressionSizeLimit(200000))
	return env, append(opts, cel2sql.WithJSONVariables("tree", "page", "string_int_map"))
}

// TestV034TypedJSONIndexIsReadAsANumber: an int read from JSON, a key of a
// map<string, int> held in JSON, is JSON text in SQL, and as a list index it
// is read as a JSON number is, never compared as text with the bounds.
func TestV034TypedJSONIndexIsReadAsANumber(t *testing.T) {
	env, opts := reviewEnv(t)
	sql, err := convertOn(t, env, `tree.labels[string_int_map.one] == "x"`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `CASE WHEN jsonb_typeof(tree->'labels') = 'array' THEN tree->'labels'->>(CASE WHEN jsonb_typeof(string_int_map->'one') = 'number' THEN CASE WHEN (string_int_map->>'one')::numeric BETWEEN 0 AND 2147483647 AND (string_int_map->>'one')::numeric = FLOOR((string_int_map->>'one')::numeric) THEN CAST((string_int_map->>'one')::numeric AS INTEGER) END END) END = 'x'`, sql)
	sql, err = convertOn(t, env, `tree.labels[string_int_map.one] == "x"`, bigquery.New(), opts...)
	require.NoError(t, err)
	assert.NotContains(t, sql, `WHEN JSON_VALUE(string_int_map, '$.one') BETWEEN`)
	assert.Contains(t, sql, `CAST(JSON_VALUE(string_int_map, '$.one') AS FLOAT64) BETWEEN 0 AND 2147483647`)
}

// TestV034MembershipValueIsNotCaptured: a value sought that names a column of
// json_each, key or value, directly or through its column alias, is
// evaluated outside the subquery over json_each on SQLite and DuckDB, false
// for a NULL value; any other value keeps the subquery form.
func TestV034MembershipValueIsNotCaptured(t *testing.T) {
	env, opts := reviewEnv(t)
	aliased := append(append([]cel2sql.ConvertOption{}, opts...), cel2sql.WithColumnAliases(map[string]string{"k": "value"}))
	for _, tc := range []struct {
		src  string
		d    dialect.Dialect
		opts []cel2sql.ConvertOption
		want string
	}{
		{`key in page`, sqlite.New(), opts, `CASE WHEN json_type(page) = 'object' THEN COALESCE(key IN (SELECT key FROM json_each(page)), FALSE) END`},
		{`value in tree.labels`, sqlite.New(), opts, `CASE json_type(tree, '$.labels') WHEN 'array' THEN COALESCE(value IN (SELECT value FROM json_each(json_extract(tree, '$.labels'))), FALSE) WHEN 'object' THEN COALESCE(value IN (SELECT key FROM json_each(json_extract(tree, '$.labels'))), FALSE) END`},
		{`k in tree.labels`, duckdb.New(), aliased, `CASE json_type(tree->'labels') WHEN 'ARRAY' THEN COALESCE(value IN (SELECT json_extract_string(value, '$') FROM json_each(tree->'labels')), FALSE) WHEN 'OBJECT' THEN list_contains(json_keys(tree->'labels'), value) END`},
		{`key.lowerAscii() in page`, sqlite.New(), opts, `CASE WHEN json_type(page) = 'object' THEN COALESCE(LOWER(key) IN (SELECT key FROM json_each(page)), FALSE) END`},
		{`name in tree.labels`, sqlite.New(), opts, `CASE json_type(tree, '$.labels') WHEN 'array' THEN EXISTS (SELECT 1 FROM json_each(json_extract(tree, '$.labels')) WHERE value = name) WHEN 'object' THEN EXISTS (SELECT 1 FROM json_each(json_extract(tree, '$.labels')) WHERE key = name) END`},
	} {
		sql, err := convertOn(t, env, tc.src, tc.d, tc.opts...)
		require.NoError(t, err, tc.src)
		assert.Equal(t, tc.want, sql, tc.src)
	}
}

// TestV034LoopElementUsedAsACollectionStaysJSON: v in r, r the element of a
// comprehension over a JSON list, reads the element as JSON; SQLite takes its
// type from json_each's type column, and Spark, whose elements are text,
// refuses.
func TestV034LoopElementUsedAsACollectionStaysJSON(t *testing.T) {
	env, opts := reviewEnv(t)
	src := `tree.rows.exists(r, "q" in r)`
	sql, err := convertOn(t, env, src, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `EXISTS (SELECT 1 FROM jsonb_array_elements(tree->'rows') AS r WHERE CASE jsonb_typeof(r) WHEN 'array' THEN 'q' = ANY(ARRAY(SELECT jsonb_array_elements_text(r))) WHEN 'object' THEN r->'q' IS NOT NULL END)`, sql)
	sql, err = convertOn(t, env, src, sqlite.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `EXISTS (SELECT 1 FROM json_each(json_extract(tree, '$.rows')) AS r WHERE CASE r.type WHEN 'array' THEN EXISTS (SELECT 1 FROM json_each(r.value) WHERE value = 'q') WHEN 'object' THEN EXISTS (SELECT 1 FROM json_each(r.value) WHERE key = 'q') END)`, sql)
	sql, err = convertOn(t, env, src, mysql.New(), opts...)
	require.NoError(t, err)
	assert.Contains(t, sql, `COLUMNS(value JSON PATH '$')`)
	_, err = convertOn(t, env, src, spark.New(), opts...)
	assert.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
}

// TestV034CompoundMembershipKeyIsOneOperand: a compound value sought in a map
// is parenthesized: PostgreSQL's -> binds more tightly than ||.
func TestV034CompoundMembershipKeyIsOneOperand(t *testing.T) {
	env, opts := reviewEnv(t)
	sql, err := convertOn(t, env, `(name + "x") in page`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `CASE WHEN jsonb_typeof(page) = 'object' THEN page->(name || 'x') IS NOT NULL END`, sql)
	sql, err = convertOn(t, env, `"x" in page`, postgres.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `CASE WHEN jsonb_typeof(page) = 'object' THEN page->'x' IS NOT NULL END`, sql)
}

// TestV034ComputedIndexHasOnLoopElement: has() through a computed index on a
// loop element takes the test of the element, as any has() there does.
func TestV034ComputedIndexHasOnLoopElement(t *testing.T) {
	env, opts := reviewEnv(t)
	src := `tree.rows.exists(r, has(r.children[age].a.b))`
	sql, err := convertOn(t, env, src, sqlite.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `EXISTS (SELECT 1 FROM json_each(json_extract(tree, '$.rows')) AS r WHERE CASE WHEN r.type = 'object' THEN json_type(r.value, '$.children[' || (CASE WHEN age BETWEEN 0 AND 2147483647 THEN age END) || '].a.b') IS NOT NULL END)`, sql)
	_, err = convertOn(t, env, src, spark.New(), opts...)
	assert.ErrorIs(t, err, cel2sql.ErrUnsupportedDialectFeature)
}

// TestV034HasThroughIndexesKeepsDepth: has(), membership and size() through a
// computed, uint, double or out-of-range index count every step.
func TestV034HasThroughIndexesKeepsDepth(t *testing.T) {
	env, opts := reviewEnv(t)
	for _, head := range []string{"tree.rows[0]", "tree.rows[age]", "tree.rows[1u]", "tree.rows[1.0]", "tree.rows[-1]", "tree.rows[tree.n]"} {
		for _, n := range []int{98, 200} {
			for _, form := range []string{"has(%s)", "!has(%s)", `"q" in %s`, "size(%s) == 1"} {
				src := fmt.Sprintf(form, head+strings.Repeat(".a", n))
				for name, d := range sevenDialects() {
					_, err := convertOn(t, env, src, d, opts...)
					if name == "opensearch" {
						assert.Error(t, err, src)
						continue
					}
					assert.ErrorIs(t, err, cel2sql.ErrMaxDepthExceeded, "%s on %s", src, name)
				}
			}
		}
	}
}

// TestV034JSONReadMembershipKey: a value sought read from JSON is one operand
// of PostgreSQL's ->, which would otherwise continue its chain, and the
// membership still follows the type of the value searched.
func TestV034JSONReadMembershipKey(t *testing.T) {
	env, opts := reviewEnv(t)
	for src, want := range map[string]string{
		`tree.a in page`:          `CASE WHEN tree->>'a' IS NOT NULL THEN CASE WHEN jsonb_typeof(page) = 'object' THEN page->(tree->>'a') IS NOT NULL END END`,
		`tree.a.b in tree.labels`: `CASE WHEN tree->'a'->>'b' IS NOT NULL THEN CASE jsonb_typeof(tree->'labels') WHEN 'array' THEN (tree->'a'->>'b') = ANY(ARRAY(SELECT jsonb_array_elements_text(tree->'labels'))) WHEN 'object' THEN tree->'labels'->(tree->'a'->>'b') IS NOT NULL END END`,
	} {
		sql, err := convertOn(t, env, src, postgres.New(), opts...)
		require.NoError(t, err, src)
		assert.Equal(t, want, sql, src)
	}
}

// TestV034ComputedIndexOnTheRoot: a computed index right on a JSON column or
// a JSON variable, with no key before it, is a step of the path.
func TestV034ComputedIndexOnTheRoot(t *testing.T) {
	env, opts := reviewEnv(t)
	for _, tc := range []struct {
		src  string
		d    dialect.Dialect
		want string
	}{
		{`t.doc[age].a == "x"`, postgres.New(), `t.doc->(CASE WHEN age BETWEEN 0 AND 2147483647 THEN CAST(age AS INTEGER) END)->>'a' = 'x'`},
		{`tree[age] == "x"`, mysql.New(), `CASE WHEN JSON_TYPE(tree) = 'ARRAY' THEN JSON_UNQUOTE(JSON_EXTRACT(tree, CONCAT('$[', CASE WHEN age BETWEEN 0 AND 2147483647 THEN age END, ']'))) END = 'x'`},
		{`t.raw[age] == "x"`, sqlite.New(), `json_extract(t.raw, '$[' || (CASE WHEN age BETWEEN 0 AND 2147483647 THEN age END) || ']') = 'x'`},
	} {
		sql, err := convertOn(t, env, tc.src, tc.d, opts...)
		require.NoError(t, err, tc.src)
		assert.Equal(t, tc.want, sql, tc.src)
	}
}

// TestV034MissingSoughtValueInDyn: a value sought read from a missing JSON
// key is where CEL fails, so the test is NULL and its negation selects no
// row, not the FALSE of an EXISTS, of COALESCE(..., FALSE) or of
// JSON_ARRAY(NULL), which would also find a JSON null on MySQL.
func TestV034MissingSoughtValueInDyn(t *testing.T) {
	env, opts := reviewEnv(t)
	for _, tc := range []struct {
		d    dialect.Dialect
		want string
	}{
		{postgres.New(), `NOT (CASE WHEN jsonb_typeof(tree->'k') = 'null' THEN FALSE ELSE CASE WHEN tree->>'k' IS NOT NULL THEN CASE jsonb_typeof(tree->'o') WHEN 'array' THEN COALESCE((tree->>'k') = ANY(ARRAY(SELECT jsonb_array_elements_text(tree->'o'))), FALSE) WHEN 'object' THEN tree->'o'->(tree->>'k') IS NOT NULL END END END)`},
		{mysql.New(), `NOT (CASE WHEN JSON_TYPE(tree->'$.k') = 'NULL' THEN FALSE ELSE CASE WHEN tree->>'$.k' IS NOT NULL THEN CASE JSON_TYPE(tree->'$.o') WHEN 'ARRAY' THEN JSON_OVERLAPS(JSON_ARRAY(tree->>'$.k'), tree->'$.o') WHEN 'OBJECT' THEN tree->>'$.k' MEMBER OF(JSON_KEYS(tree->'$.o')) END END END)`},
		{sqlite.New(), `NOT (CASE WHEN json_type(tree, '$.k') = 'null' THEN FALSE ELSE CASE WHEN json_extract(tree, '$.k') IS NOT NULL THEN CASE json_type(tree, '$.o') WHEN 'array' THEN EXISTS (SELECT 1 FROM json_each(json_extract(tree, '$.o')) WHERE value = json_extract(tree, '$.k')) WHEN 'object' THEN EXISTS (SELECT 1 FROM json_each(json_extract(tree, '$.o')) WHERE key = json_extract(tree, '$.k')) END END END)`},
		{duckdb.New(), `NOT (CASE WHEN json_type(tree->'k') = 'NULL' THEN FALSE ELSE CASE WHEN (tree->>'k') IS NOT NULL THEN CASE json_type(tree->'o') WHEN 'ARRAY' THEN EXISTS (SELECT 1 FROM json_each(tree->'o') WHERE json_extract_string(value, '$') = (tree->>'k')) WHEN 'OBJECT' THEN list_contains(json_keys(tree->'o'), (tree->>'k')) END END END)`},
	} {
		sql, err := convertOn(t, env, `!(tree.k in tree.o)`, tc.d, opts...)
		require.NoError(t, err)
		assert.Equal(t, tc.want, sql)
	}
}

// TestV034JSONLoopElementAsScalar: a loop element kept as JSON, as membership
// in it keeps it, is read as the text of its scalar where it is compared or
// in arithmetic: PostgreSQL has no = between jsonb and text.
func TestV034JSONLoopElementAsScalar(t *testing.T) {
	env, opts := reviewEnv(t)
	for _, tc := range []struct {
		src  string
		d    dialect.Dialect
		want string
	}{
		{`tree.rows.exists(r, r == "x" || "q" in r)`, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements(tree->'rows') AS r WHERE (r #>> '{}') = 'x' OR CASE jsonb_typeof(r) WHEN 'array' THEN 'q' = ANY(ARRAY(SELECT jsonb_array_elements_text(r))) WHEN 'object' THEN r->'q' IS NOT NULL END)`},
		{`tree.rows.exists(r, r == 1 || has(r.a))`, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements(tree->'rows') AS r WHERE (r #>> '{}')::numeric = 1 OR r->'a' IS NOT NULL)`},
		{`tree.rows.exists(r, r == "x" || "q" in r)`, mysql.New(), `(SELECT COUNT(*) FROM JSON_TABLE(tree->>'$.rows', '$[*]' COLUMNS(value JSON PATH '$')) AS r WHERE JSON_UNQUOTE(r.value) = 'x' OR CASE JSON_TYPE(r.value) WHEN 'ARRAY' THEN JSON_OVERLAPS(JSON_ARRAY('q'), r.value) WHEN 'OBJECT' THEN 'q' MEMBER OF(JSON_KEYS(r.value)) END) > 0`},
		{`tree.rows.exists(r, r == "x" || "q" in r)`, duckdb.New(), `EXISTS (SELECT 1 FROM UNNEST(CAST(tree->'rows' AS JSON[])) AS _t(r) WHERE (r ->> '$') = 'x' OR CASE json_type(r) WHEN 'ARRAY' THEN EXISTS (SELECT 1 FROM json_each(r) WHERE json_extract_string(value, '$') = 'q') WHEN 'OBJECT' THEN list_contains(json_keys(r), 'q') END)`},
		{`tree.rows.exists(r, r == "x" || "q" in r)`, bigquery.New(), `EXISTS (SELECT 1 FROM UNNEST(JSON_QUERY_ARRAY(JSON_QUERY(tree, '$.rows'))) AS r WHERE JSON_VALUE(r) = 'x' OR CASE JSON_TYPE(r) WHEN 'array' THEN 'q' IN UNNEST(JSON_VALUE_ARRAY(r)) WHEN 'object' THEN r['q'] IS NOT NULL END)`},
		// An element read as text is left as it is.
		{`tree.rows.exists(r, r == "x")`, postgres.New(), `EXISTS (SELECT 1 FROM jsonb_array_elements_text(tree->'rows') AS r WHERE r = 'x')`},
	} {
		sql, err := convertOn(t, env, tc.src, tc.d, opts...)
		require.NoError(t, err, tc.src)
		assert.Equal(t, tc.want, sql, tc.src)
	}
}

// TestV034SQLiteRowidIsAJSONEachColumn: SQLite's json_each also has a rowid,
// by the names rowid, _rowid_ and oid, which a column of the same name
// sought inside the subquery would read.
func TestV034SQLiteRowidIsAJSONEachColumn(t *testing.T) {
	env, opts := reviewEnv(t)
	sql, err := convertOn(t, env, `rowid in page`, sqlite.New(), opts...)
	require.NoError(t, err)
	assert.Equal(t, `CASE WHEN json_type(page) = 'object' THEN COALESCE(rowid IN (SELECT key FROM json_each(page)), FALSE) END`, sql)
}

// TestV034NullColumnSoughtInAJSONObject: a NULL column is CEL's null, in no
// object, so the key test is FALSE below the top where MySQL's MEMBER OF,
// DuckDB's list_contains and Spark's map_contains_key give NULL; a value
// that is not an object still gives NULL.
func TestV034NullColumnSoughtInAJSONObject(t *testing.T) {
	env, opts := reviewEnv(t)
	for _, tc := range []struct {
		src  string
		d    dialect.Dialect
		want string
	}{
		{`!(name in page)`, mysql.New(), `NOT (CASE WHEN JSON_TYPE(page) = 'OBJECT' THEN COALESCE(name MEMBER OF(JSON_KEYS(page)), FALSE) END)`},
		{`!(name in tree.o)`, mysql.New(), `NOT (CASE JSON_TYPE(tree->'$.o') WHEN 'ARRAY' THEN JSON_OVERLAPS(JSON_ARRAY(name), tree->'$.o') WHEN 'OBJECT' THEN COALESCE(name MEMBER OF(JSON_KEYS(tree->'$.o')), FALSE) END)`},
		{`!(name in page)`, duckdb.New(), `NOT (CASE WHEN json_type(page) = 'OBJECT' THEN COALESCE(list_contains(json_keys(page), name), FALSE) END)`},
		{`!(name in page)`, spark.New(), `NOT COALESCE(map_contains_key(from_json(page, 'MAP<STRING, STRING>'), name), CASE WHEN from_json(page, 'MAP<STRING, STRING>') IS NOT NULL THEN FALSE END)`},
		// At the top NULL and FALSE select the same rows.
		{`name in page`, mysql.New(), `CASE WHEN JSON_TYPE(page) = 'OBJECT' THEN name MEMBER OF(JSON_KEYS(page)) END`},
	} {
		sql, err := convertOn(t, env, tc.src, tc.d, opts...)
		require.NoError(t, err, tc.src)
		assert.Equal(t, tc.want, sql, tc.src)
	}
}
